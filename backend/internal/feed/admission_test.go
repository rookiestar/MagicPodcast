package feed

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPublicQueueAndNetworkSeparated(t *testing.T) {
	c := NewCoordinator(DefaultCoordinatorConfig())
	f := NewFetcherWithCoordinator(0, c)
	f.robotsGate = nil
	var hits atomic.Int32
	f.httpClient.Transport = feedTestTransport(func(req *http.Request) (*http.Response, error) {
		hits.Add(1)
		return &http.Response{Request: req, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), StatusCode: 500}, nil
	})
	release, err := c.AcquireDomainSlot(t.Context(), xiaoyuzhouPublicOrigin)
	require.NoError(t, err)
	recorder := &AttemptCollector{}
	ctx, cancel := context.WithTimeout(WithAttemptRecorder(t.Context(), recorder.Record), 50*time.Millisecond)
	defer cancel()
	_, err = f.FetchXiaoyuzhouPublicList(ctx, publicListTestID)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Zero(t, hits.Load())
	release()
	require.Eventually(t, func() bool { c.sharedQueue.mu.Lock(); defer c.sharedQueue.mu.Unlock(); return !c.sharedQueue.busy }, time.Second, time.Millisecond)
	outcome := recorder.Outcomes()[0]
	require.Equal(t, ErrorCategoryUnattempted, outcome.ErrorCategory)
	require.Zero(t, outcome.ResponseTimeMs)
	_, err = f.FetchXiaoyuzhouPublicList(t.Context(), publicListTestID)
	require.ErrorContains(t, err, "500")
	require.EqualValues(t, 1, hits.Load())
}

func TestWorkflowAdmissionDoesNotSpendActiveTime(t *testing.T) {
	c := NewCoordinator(DefaultCoordinatorConfig())
	f := NewFetcherWithCoordinator(0, c)
	f.robotsGate = nil
	c.softRate = nil
	hold, err := c.AcquireDomainSlot(t.Context(), xiaoyuzhouPublicOrigin)
	require.NoError(t, err)
	f.httpClient.Transport = feedTestTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{Request: req, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), StatusCode: 500}, nil
	})
	waiting := make(chan struct{})
	ctx, stop := WithActiveBudget(t.Context(), 100*time.Millisecond, func() func() { close(waiting); return func() {} })
	defer stop()
	ch := make(chan error, 1)
	go func() { _, err := f.FetchXiaoyuzhouPublicList(ctx, publicListTestID); ch <- err }()
	select {
	case <-waiting:
	case <-time.After(time.Second):
		t.Fatal("admission did not yield")
	}
	time.Sleep(150 * time.Millisecond)
	hold()
	require.ErrorContains(t, <-ch, "500")
	require.NoError(t, ctx.Err())
}

func TestSharedPageSurvivesFirstCancellation(t *testing.T) {
	var group publicRequestGroup
	var count atomic.Int32
	start, finish := make(chan struct{}), make(chan struct{})
	fetch := func(ctx context.Context) *publicResponse {
		if count.Add(1) == 1 {
			close(start)
		}
		select {
		case <-ctx.Done():
			return &publicResponse{err: ctx.Err()}
		case <-finish:
			return &publicResponse{result: &FetchResult{}}
		}
	}
	first, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, b := make(chan error, 1), make(chan error, 1)
	go func() { _, err := group.read(first, "one", fetch); a <- err }()
	<-start
	go func() { _, err := group.read(t.Context(), "one", fetch); b <- err }()
	require.Eventually(t, func() bool { group.mu.Lock(); defer group.mu.Unlock(); return group.calls["one"].waiting == 2 }, time.Second, time.Millisecond)
	cancel()
	require.ErrorIs(t, <-a, context.Canceled)
	close(finish)
	require.NoError(t, <-b)
	require.EqualValues(t, 1, count.Load())
}

func TestSharedDomainThirtyPrograms(t *testing.T) {
	for _, tier := range []SoftRateTier{SoftRateNormal, SoftRateCautious, SoftRateSlow} {
		t.Run(string(tier), func(t *testing.T) {
			c := NewCoordinator(DefaultCoordinatorConfig())
			f := NewFetcherWithCoordinator(0, c)
			f.robotsGate = nil
			var hits, active, peak atomic.Int32
			simTime := time.Now()
			c.softRate.now = func() time.Time { return simTime }
			var previous time.Time
			c.softRate.waitFor = func(ctx context.Context, d time.Duration) error {
				simTime = simTime.Add(d)
				return ctx.Err()
			}
			c.softRate.ensureLocked(XiaoyuzhouFeedDomain).tier = tier
			f.httpClient.Transport = feedTestTransport(func(req *http.Request) (*http.Response, error) {
				if !previous.IsZero() && simTime.Sub(previous) < softRateSpacingFor(tier) {
					return nil, fmt.Errorf("requests too close")
				}
				previous = simTime
				n := active.Add(1)
				defer active.Add(-1)
				defer func() {
					c.softRate.mu.Lock()
					defer c.softRate.mu.Unlock()
					c.softRate.ensureLocked(XiaoyuzhouFeedDomain).consecutiveOK = 0
				}()
				peak.CompareAndSwap(0, n)
				hits.Add(1)
				id := strings.TrimPrefix(req.URL.Path, "/podcast/")
				body := fmt.Sprintf(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"podcast":{"pid":"%s","status":"NORMAL","title":"Sample","episodes":[{"eid":"6b02d28377e5b18a33310446","pid":"%s","title":"Sample","status":"NORMAL","payType":"FREE","pubDate":"2026-11-27T00:00:00.000Z","enclosure":{"url":"https://media.xyzcdn.net/public.m4a"}}]}}}}</script>`, id, id)
				return &http.Response{Request: req, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), StatusCode: 200}, nil
			})
			var wg sync.WaitGroup
			failures := make(chan error, 30)
			for i := 0; i < 30; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					_, err := f.FetchXiaoyuzhouPublicList(t.Context(), fmt.Sprintf("%024x", i+1))
					if err != nil {
						failures <- err
					}
				}(i)
			}
			wg.Wait()
			close(failures)
			for err := range failures {
				require.NoError(t, err)
			}
			require.EqualValues(t, 30, hits.Load())
			require.EqualValues(t, 1, peak.Load())
		})
	}
}

func TestDomainLineOrderAndCancellation(t *testing.T) {
	var q domainLine
	hold, err := q.enter(t.Context())
	require.NoError(t, err)
	order := make(chan RequestPriority, 4)
	for i, p := range []RequestPriority{RecoveryAccess, RetryAccess, InitialAccess} {
		go func() {
			release, err := q.enter(WithRequestPriority(t.Context(), p))
			if err == nil {
				order <- p
				release()
			}
		}()
		require.Eventually(t, func() bool { q.mu.Lock(); defer q.mu.Unlock(); return len(q.queue) == i+1 }, time.Second, time.Millisecond)
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	_, err = q.enter(cancelled)
	require.ErrorIs(t, err, context.Canceled)
	hold()
	for _, want := range []RequestPriority{InitialAccess, RetryAccess, RecoveryAccess} {
		select {
		case got := <-order:
			require.Equal(t, want, got)
		case <-time.After(time.Second):
			t.Fatal("lost permit")
		}
	}
}

func TestTransientWindowsAndUpstreamDelay(t *testing.T) {
	for i, bounds := range [][2]time.Duration{{3, 8}, {15, 30}, {45, 90}} {
		for _, reason := range []ErrorCategory{ErrorCategoryTimeout, ErrorCategoryNetwork, ErrorCategoryRateLimited, ErrorCategoryServiceUnavailable} {
			input := BatchRetryInput{Category: reason, TransientRetries: i, BatchRemaining: DefaultBatchDuration}
			d := DecideBatchRetry(input)
			require.True(t, d.Retry)
			require.GreaterOrEqual(t, d.Wait, bounds[0]*time.Second)
			require.LessOrEqual(t, d.Wait, bounds[1]*time.Second)
		}
	}
	d := DecideBatchRetry(BatchRetryInput{Category: ErrorCategoryRateLimited, RetryAfter: "130", BatchRemaining: 3 * time.Minute})
	require.Equal(t, 130*time.Second, d.Wait)
	for _, delay := range []string{"130", "9223372036854775807"} {
		d = DecideBatchRetry(BatchRetryInput{Category: ErrorCategoryRateLimited, RetryAfter: delay, BatchRemaining: time.Minute})
		require.False(t, d.Retry)
	}
}

func TestAdmissionAbortsWithoutConsumingRetry(t *testing.T) {
	c := NewCoordinator(DefaultCoordinatorConfig())
	hold, err := c.AcquireDomainSlot(t.Context(), xiaoyuzhouPublicOrigin)
	require.NoError(t, err)
	defer hold()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	var timing AdmissionTiming
	_, err = c.waitForAdmission(ctx, XiaoyuzhouFeedDomain, &timing)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, FailurePhaseQueue, timing.Phase)
	require.Positive(t, timing.Queue)
	require.False(t, DecideBatchRetry(BatchRetryInput{Category: ErrorCategoryAdmission, BatchRemaining: time.Minute}).Retry)
}

func TestPublicHttp500AndRequestHang(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusTooManyRequests, 0} {
		c := NewCoordinator(DefaultCoordinatorConfig())
		f := NewFetcherWithCoordinator(0, c)
		f.robotsGate = nil
		rec := &AttemptCollector{}
		f.httpClient.Transport = feedTestTransport(func(r *http.Request) (*http.Response, error) {
			if status == 0 {
				return nil, context.DeadlineExceeded
			}
			h := make(http.Header)
			h.Set("Retry-After", "112")
			return &http.Response{Request: r, StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
		})
		_, err := f.FetchXiaoyuzhouPublicList(WithAttemptRecorder(t.Context(), rec.Record), publicListTestID)
		require.Error(t, err)
		require.Len(t, rec.Outcomes(), 1)
		a := rec.Outcomes()[0]
		if status == 0 {
			require.Equal(t, ErrorCategoryTimeout, a.ErrorCategory)
			require.Equal(t, FailurePhaseRequest, a.FailurePhase)
		} else {
			require.Equal(t, "112", a.RetryAfter)
			require.Equal(t, status, *a.HTTPStatus)
			require.Equal(t, FailurePhaseResponseHeader, a.FailurePhase)
		}
	}
}

func TestPrimaryProbeBudgetStartsAfterAdmission(t *testing.T) {
	c := NewCoordinator(CoordinatorConfig{DomainPolicies: map[string]DomainPolicy{XiaoyuzhouFeedDomain: {MaxConcurrency: 1}}})
	hold, err := c.AcquireDomainSlot(t.Context(), xiaoyuzhouPublicOrigin)
	require.NoError(t, err)
	ctx, stop := WithActiveBudget(t.Context(), 100*time.Millisecond, nil)
	defer stop()
	timeout := 40 * time.Millisecond
	ctx = WithOriginLimit(ctx, timeout)
	done := make(chan error, 1)
	go func() {
		_, err := c.Do(ctx, "https://"+XiaoyuzhouFeedDomain+"/isolated.xml", func(run context.Context, _ RequestValidators) (*FetchResult, error) {
			end, ok := run.Deadline()
			if !ok || time.Until(end) > timeout || time.Until(end) <= 0 {
				return nil, fmt.Errorf("invalid probe deadline")
			}
			return &FetchResult{}, nil
		})
		done <- err
	}()
	require.Eventually(t, func() bool {
		c.sharedQueue.mu.Lock()
		defer c.sharedQueue.mu.Unlock()
		return len(c.sharedQueue.queue) > 0
	}, time.Second, time.Millisecond)
	time.Sleep(150 * time.Millisecond)
	hold()
	require.NoError(t, <-done)
}

func TestSharedPageOwnActiveDeadlineAndFinalDeparture(t *testing.T) {
	var pool publicRequestGroup
	began, stopped := make(chan struct{}), make(chan struct{})
	short, stop := WithActiveBudget(t.Context(), 90*time.Millisecond, nil)
	defer stop()
	resume := pauseAdmission(short)
	defer resume(AdmissionTiming{})
	read := func(ctx context.Context) *publicResponse {
		publicNetworkReady(ctx)
		close(began)
		<-ctx.Done()
		close(stopped)
		return &publicResponse{err: ctx.Err()}
	}
	out := make(chan error, 1)
	go func() { _, err := pool.read(short, "program", read); out <- err }()
	<-began
	other, leave := context.WithCancel(t.Context())
	ok := make(chan error, 1)
	go func() { _, err := pool.read(other, "program", read); ok <- err }()
	require.Eventually(t, func() bool {
		pool.mu.Lock()
		defer pool.mu.Unlock()
		return pool.calls["program"] != nil && pool.calls["program"].waiting == 2
	}, time.Second, time.Millisecond)
	require.ErrorIs(t, <-out, context.DeadlineExceeded)
	select {
	case <-stopped:
		t.Fatal("second waiter lost access")
	default:
	}
	leave()
	require.ErrorIs(t, <-ok, context.Canceled)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("abandoned request still running")
	}
	pool.mu.Lock()
	defer pool.mu.Unlock()
	require.Empty(t, pool.calls)
}
