package feed

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Reproduce a worker trying to return from domain admission while every
// other worker is waiting for the primary access gate it still holds.
func TestWorkflowSameOriginGate(t *testing.T) {
	for _, count := range []int{5, 6, 28} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			store, _ := openUserAgentGateTestStore(t, "")
			c := NewCoordinator(CoordinatorConfig{DomainPolicies: map[string]DomainPolicy{XiaoyuzhouFeedDomain: {MaxConcurrency: 1}}})
			f := NewFetcherWithCoordinator(time.Second, c)
			f.SetUserAgentGateStore(store)
			f.robotsGate = nil
			var hits atomic.Int32
			f.httpClient.Transport = feedTestTransport(func(req *http.Request) (*http.Response, error) {
				hits.Add(1)
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/rss+xml"}}, Body: io.NopCloser(strings.NewReader("<rss version='2.0'><channel><title>test</title></channel></rss>")), Request: req}, nil
			})
			parent, stop := context.WithTimeout(t.Context(), 3*time.Second)
			defer stop()
			const origin = "https://" + XiaoyuzhouFeedDomain + "/"
			unlock, err := c.AcquireDomainSlot(parent, origin)
			require.NoError(t, err)
			workers := make(chan struct{}, 5)
			unlock = sync.OnceFunc(unlock)
			defer unlock()
			var wg sync.WaitGroup
			firstQueued := make(chan struct{})
			var once sync.Once
			for i := 0; i < count; i++ {
				workers <- struct{}{}
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					defer func() { <-workers }()
					ctx, cancel := WithActiveBudget(parent, 240*time.Millisecond, func() func() {
						<-workers
						once.Do(func() { close(firstQueued) })
						return func() { workers <- struct{}{} }
					})
					defer cancel()
					_, err := f.FetchFeedWithContextDetailed(ctx, fmt.Sprintf("%s%d", origin, i))
					if err != nil {
						t.Errorf("%d: %v", i, err)
					}
				}(i)
				if i == 0 {
					select {
					case <-firstQueued:
					case <-parent.Done():
						t.Fatal("no yield")
					}
				}
			}
			unlock()
			wg.Wait()
			require.EqualValues(t, count, hits.Load())
		})
	}
}

// The batch and the active/request clocks stop work for different reasons.
// Keep the exit stage and actual upstream activity visible in both cases.
func TestWorkflowAdmissionThenRequestTimeout(t *testing.T) {
	const url = "https://" + XiaoyuzhouFeedDomain + "/slow"
	c := NewCoordinator(CoordinatorConfig{DomainPolicies: map[string]DomainPolicy{XiaoyuzhouFeedDomain: {MaxConcurrency: 1}}})
	f := NewFetcherWithHTTPConfig(DefaultFeedHTTPConfig(50*time.Millisecond), c)
	f.robotsGate = nil
	hits := atomic.Int32{}
	f.httpClient.Transport = feedTestTransport(func(req *http.Request) (*http.Response, error) {
		hits.Add(1)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	release, err := c.AcquireDomainSlot(t.Context(), url)
	require.NoError(t, err)
	release = sync.OnceFunc(release)
	defer release()
	ctx, stop := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer stop()
	run, cancel := WithActiveBudget(ctx, 20*time.Millisecond, nil)
	defer cancel()
	result, err := f.FetchFeedWithContextDetailed(run, url)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, ErrorCategoryUnattempted, result.Access.ErrorCategory)
	require.Equal(t, FailurePhaseQueue, result.Access.FailurePhase)
	require.Positive(t, result.Access.Admission.Queue)
	require.Zero(t, hits.Load())
	release()
	result, err = f.FetchFeedWithContextDetailed(t.Context(), url)
	require.Error(t, err)
	require.Equal(t, ErrorCategoryTimeout, result.Access.ErrorCategory)
	require.Equal(t, FailurePhaseRequest, result.Access.FailurePhase)
	require.Positive(t, result.Access.ResponseTimeMs)
	require.EqualValues(t, 1, hits.Load())
}

func TestWorkflowGateWaitReturnsWorkerAndPreservesActiveBudget(t *testing.T) {
	policyKey := UserAgentFingerprint("test-workflow-923")
	unlock, err := acquirePersistentUserAgentGate(t.Context(), "example.com", policyKey, &AdmissionTiming{})
	require.NoError(t, err)
	unlock = sync.OnceFunc(unlock)
	defer unlock()
	parent, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	queued := make(chan struct{})
	ctx, stop := WithActiveBudget(parent, 100*time.Millisecond, func() func() { close(queued); return func() {} })
	defer stop()
	var timing AdmissionTiming
	done := make(chan error, 1)
	go func() {
		release, err := acquirePersistentUserAgentGate(ctx, "example.com", policyKey, &timing)
		if err == nil {
			release()
		}
		done <- err
	}()
	select {
	case <-queued:
	case <-parent.Done():
		t.Fatal("gate waiter did not release worker")
	}
	time.Sleep(150 * time.Millisecond)
	unlock()
	require.NoError(t, <-done)
	require.GreaterOrEqual(t, timing.Queue, 150*time.Millisecond)
	require.NoError(t, ctx.Err())
}

func TestPublicSubscriberCancellationAfterNetworkBegins(t *testing.T) {
	f := NewFetcherWithCoordinator(time.Second, NewCoordinator(CoordinatorConfig{}))
	f.robotsGate = nil
	var count atomic.Int32
	started := make(chan struct{})
	f.httpClient.Transport = feedTestTransport(func(req *http.Request) (*http.Response, error) {
		if count.Add(1) == 1 {
			close(started)
		}
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	collector := &AttemptCollector{}
	parent, cancel := context.WithCancel(WithAttemptRecorder(t.Context(), collector.Record))
	defer cancel()
	ctx, stop := WithActiveBudget(parent, 2*time.Second, nil)
	defer stop()
	done := make(chan error, 1)
	go func() { _, err := f.FetchXiaoyuzhouPublicList(ctx, publicListTestID); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("never admitted")
	}
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	require.Len(t, collector.Outcomes(), 1)
	a := collector.Outcomes()[0]
	require.Equal(t, FailurePhaseRequest, a.FailurePhase)
	require.Equal(t, ErrorCategoryCancelled, a.ErrorCategory)
	require.Empty(t, a.Admission.Phase)
	require.EqualValues(t, 1, count.Load())
}

func TestRequestWrittenBeforeCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	defer server.Close()
	f := NewFetcherWithCoordinator(time.Second, NewCoordinator(CoordinatorConfig{}))
	defer f.CloseIdleConnections()
	f.robotsGate = nil
	result, err := f.FetchFeedWithContextDetailed(ctx, server.URL+"/written")
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, ErrorCategoryCancelled, result.Access.ErrorCategory)
	require.Equal(t, FailurePhaseSent, result.Access.FailurePhase)
	require.Nil(t, result.Access.HTTPStatus)
}
