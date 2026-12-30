package workflow

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A stalled primary holds the same origin policy permit as its siblings.
// A sixth unrelated podcast must progress before we release that primary.
func TestScheduledOriginWaitAllowsOtherDomains(t *testing.T) {
	for _, trigger := range []string{"cron", "cron-catchup"} {
		for _, size := range []int{5, 6, 28} {
			t.Run(fmt.Sprintf("%s/%d", trigger, size), func(t *testing.T) {
				db := originTestDB(t)
				waiting := make(chan struct{})
				independent := make(chan struct{}, 1)
				unblock := make(chan struct{})
				release := sync.OnceFunc(func() { close(unblock) })
				var hits atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if serveRobotsNotFoundWorkflow(w, r) {
						return
					}
					if strings.HasPrefix(r.Host, "localhost:") {
						independent <- struct{}{}
					} else if hits.Add(1) == 1 {
						close(waiting)
						select {
						case <-unblock:
						case <-r.Context().Done():
							return
						}
					}
					w.Header().Set("Content-Type", "application/rss+xml")
					fmt.Fprint(w, batchRSS("来源", r.URL.Path))
				}))
				t.Cleanup(server.Close)
				defer release()
				for i := 0; i <= size; i++ {
					host := server.URL
					if i == size {
						host = strings.Replace(host, "127.0.0.1", "localhost", 1)
					}
					name := fmt.Sprintf("origin-%d", i)
					p := models.Podcast{XYZID: name, Title: name, IsSubscribed: true, FeedURL: host + "/" + name}
					require.NoError(t, db.Create(&p).Error)
				}
				wf := stoppedDaily(t, db, "排队验证", time.Now())
				if trigger == "cron-catchup" {
					_, due, err := FreezeRecovery(db, wf.ID, time.Now())
					require.NoError(t, err)
					require.True(t, due)
					pending, err := PendingRecovery(db, wf.ID)
					require.NoError(t, err)
					require.NotNil(t, pending)
					wf = *pending
				}
				c := feed.NewCoordinator(feed.CoordinatorConfig{DomainPolicies: map[string]feed.DomainPolicy{feed.TargetDomain(server.URL): {MaxConcurrency: 1}}})
				exec := newBatchExecutor(t, db, c)
				exec.workerConcurrency = 5
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				result := make(chan error, 1)
				start := time.Now()
				go func() {
					job, err := exec.Execute(ctx, &wf, trigger)
					if err == nil && (job.Status != models.JobStatusCompleted || job.PodcastsProcessed != size+1) {
						err = fmt.Errorf("status=%s processed=%d failures=%d", job.Status, job.PodcastsProcessed, job.ErrorCount)
					}
					result <- err
				}()
				select {
				case <-waiting:
				case err := <-result:
					t.Fatalf("early exit: %v", err)
				case <-ctx.Done():
					t.Fatal("first request did not start")
				}
				first := time.Since(start)
				select {
				case <-independent:
				case <-time.After(3 * time.Second):
					t.Error("independent domain blocked by same-domain waiters")
				}
				other := time.Since(start)
				release()
				require.NoError(t, <-result)
				t.Logf("first=%v other=%v total=%v same-domain requests=%d", first, other, time.Since(start), hits.Load())
				require.EqualValues(t, size, hits.Load())
				var attempts []models.JobFeedAttempt
				require.NoError(t, db.Find(&attempts).Error)
				require.Len(t, attempts, size+1)
				for _, a := range attempts {
					require.NotNil(t, a.HTTPStatus)
					require.Equal(t, 200, *a.HTTPStatus)
				}
			})
		}
	}
}

func originTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := newPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.JobFeedAttempt{}, &models.FeedGap{}))
	for _, stmt := range []string{feed.FeedUserAgentGatesCreateTableSQL, feed.FeedUserAgentGatesCreateIndexSQL, feed.FeedUserAgentGateRecoveryFeedsCreateTableSQL, feed.FeedUserAgentGateRecoveryFeedsCreateIndexSQL} {
		require.NoError(t, db.Exec(stmt).Error)
	}
	return db
}

// The first request holds the process-wide policy gate. Interrupt the second
// while queued and check the evidence visible in workflow execution history.
func TestScheduledGateCancellationHistory(t *testing.T) {
	db := originTestDB(t)
	arrived := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var sent atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFoundWorkflow(w, r) {
			return
		}
		if sent.Add(1) == 1 {
			close(arrived)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, batchRSS("排队", r.URL.Path))
	}))
	t.Cleanup(server.Close)
	defer unblock()
	c := feed.NewCoordinator(feed.CoordinatorConfig{})
	exec := newBatchExecutor(t, db, c)
	wf := patrolWorkflow(t, db, "退出验证", true)
	job := patrolJob(t, db, wf.ID, "cron", time.Now(), models.JobStatusRunning, time.Second)
	p := models.Podcast{XYZID: "gate", Title: "队列验证", IsSubscribed: true, FeedURL: server.URL + "/waiting"}
	require.NoError(t, db.Create(&p).Error)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	store, err := feed.NewSQLiteUserAgentGateStore(sqlDB, feed.SharedUserAgentGateRecoveryConfig())
	require.NoError(t, err)
	f := feed.NewFetcherWithCoordinator(10*time.Second, c)
	f.SetUserAgentGateStore(store)
	defer f.CloseIdleConnections()
	done := make(chan error, 1)
	go func() {
		_, err := f.FetchFeedWithContext(t.Context(), server.URL+"/block")
		done <- err
	}()
	select {
	case <-arrived:
	case <-time.After(3 * time.Second):
		t.Fatal("policy permit was not taken")
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		parent, cancel := context.WithCancelCause(t.Context())
		queued := make(chan struct{})
		ctx := context.WithValue(parent, workerYieldKey{}, func() func() {
			close(queued)
			return func() {}
		})
		go func() {
			select {
			case <-queued:
				cancel(cause)
			case <-parent.Done():
			}
		}()
		result, observations := exec.syncPodcastWithAttempts(ctx, &wf, job.ID, p)
		cancel(context.Canceled)
		require.Equal(t, models.ExecutionStatusFailed, result.Status)
		exec.recordObservedFeedAttempts(job.ID, &p, result, observations, "")
		var attempt models.JobFeedAttempt
		require.NoError(t, db.Where("job_id=? AND is_final_result", job.ID).First(&attempt).Error)
		category := feed.ErrorCategoryCancelled
		if cause == context.DeadlineExceeded {
			category = feed.ErrorCategoryUnattempted
		}
		require.Equal(t, string(category), attempt.ErrorCategory)
		require.Equal(t, attempt.ErrorCategory, result.FeedErrorCategory)
		require.Equal(t, string(feed.FailurePhaseAccessGate), attempt.FailurePhase)
		require.Equal(t, attempt.FailurePhase, result.FeedFailurePhase)
		require.NotNil(t, attempt.QueueMs)
		require.Nil(t, attempt.RequestMs)
		require.Nil(t, attempt.HTTPStatus)
		require.EqualValues(t, 1, sent.Load())
		now := time.Now()
		decision := exec.decideRetry(&batchFeedState{execution: result, attempt: 1}, now, now.Add(time.Minute), now)
		require.False(t, decision.Retry)
		job = patrolJob(t, db, wf.ID, "cron", now, models.JobStatusRunning, time.Second)
	}
	unblock()
	require.NoError(t, <-done)
	result, _ := exec.syncPodcastWithAttempts(t.Context(), &wf, job.ID, p)
	require.Equal(t, models.ExecutionStatusSuccess, result.Status)
	require.EqualValues(t, 2, sent.Load())
}
