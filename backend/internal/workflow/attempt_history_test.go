package workflow

import (
	"context"
	"testing"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	syncsvc "magicpodcast/internal/sync"
	"magicpodcast/internal/testdb"

	"github.com/stretchr/testify/require"
)

func TestBuildRootCauseSummaryDoesNotDoubleCountCircuitOpen(t *testing.T) {
	pid := uint(1)
	attempts := []models.JobFeedAttempt{
		{PodcastID: &pid, AttemptNo: 1, SourceType: "primary", ErrorCategory: string(feed.ErrorCategoryAccessDenied), IsFinalResult: false},
		{PodcastID: &pid, AttemptNo: 2, SourceType: "primary", ErrorCategory: string(feed.ErrorCategoryCircuitOpen), DerivedPolicy: true, IsFinalResult: true},
	}
	summary := BuildRootCauseSummary(attempts)
	require.Equal(t, 1, summary.UpstreamRootCauses[string(feed.ErrorCategoryAccessDenied)])
	require.Equal(t, 1, summary.DerivedPolicyActions[string(feed.ErrorCategoryCircuitOpen)])
	// circuit_open must not appear in upstream map.
	_, has := summary.UpstreamRootCauses[string(feed.ErrorCategoryCircuitOpen)]
	require.False(t, has)
	require.Equal(t, "访问被拒绝", summary.UserLabels[string(feed.ErrorCategoryAccessDenied)])
}

func TestUserAgentCategoriesSeparateDirectAndDerivedPolicyActions(t *testing.T) {
	first, second := uint(1), uint(2)
	summary := BuildRootCauseSummary([]models.JobFeedAttempt{
		{PodcastID: &first, AttemptNo: 1, SourceType: string(feed.AccessSourcePrimary), ErrorCategory: string(feed.ErrorCategoryUserAgentDenied), IsFinalResult: true},
		{PodcastID: &second, AttemptNo: 1, SourceType: string(feed.AccessSourcePrimary), ErrorCategory: string(feed.ErrorCategoryUserAgentBlocked), DerivedPolicy: true, IsFinalResult: true},
	})
	require.Equal(t, 1, summary.UpstreamRootCauses[string(feed.ErrorCategoryUserAgentDenied)])
	require.Equal(t, 1, summary.DerivedPolicyActions[string(feed.ErrorCategoryUserAgentBlocked)])
	_, hasDerivedAsUpstream := summary.UpstreamRootCauses[string(feed.ErrorCategoryUserAgentBlocked)]
	require.False(t, hasDerivedAsUpstream)
	require.Equal(t, "User-Agent 被上游 ACL 拒绝", summary.UserLabels[string(feed.ErrorCategoryUserAgentDenied)])
	require.Equal(t, "User-Agent 已被同域策略阻断", summary.UserLabels[string(feed.ErrorCategoryUserAgentBlocked)])
}

func TestPersistAndListFeedAttemptsSafeFields(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.JobFeedAttempt{}))

	pid := uint(7)
	status := 403
	require.NoError(t, PersistFeedAttempt(db, &models.JobFeedAttempt{
		JobID:         9,
		PodcastID:     &pid,
		AttemptNo:     1,
		SourceType:    "primary",
		AttemptedAt:   time.Now(),
		HTTPStatus:    &status,
		ErrorCategory: string(feed.ErrorCategoryAccessDenied),
		RetryDecision: "access_denied_scheduled",
		SourceURL:     "https://user:secret@feed.example.com/x?token=abc",
		IsFinalResult: true,
	}))

	rows, err := ListFeedAttempts(db, 9)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	safe := SanitizeAttemptForAPI(rows[0])
	require.NotContains(t, safe.SourceURL, "secret")
	require.NotContains(t, safe.SourceURL, "token=abc")
	require.True(t, safe.DerivedPolicy == false)
	require.Equal(t, "访问被拒绝", ErrorCategoryUserLabel(safe.ErrorCategory))
}

func TestHistoricalNotObservedStaysUnknown(t *testing.T) {
	require.Equal(t, "未观测", ErrorCategoryUserLabel(string(feed.ErrorCategoryNotObserved)))
	require.Equal(t, "未观测", ErrorCategoryUserLabel(""))
}

func TestBuildRootCauseSummarySeparatesUnattemptedFeeds(t *testing.T) {
	first := uint(1)
	second := uint(2)
	summary := BuildRootCauseSummary([]models.JobFeedAttempt{
		{PodcastID: &first, AttemptNo: 1, SourceType: "primary", ErrorCategory: string(feed.ErrorCategoryAccessDenied), IsFinalResult: true},
		{PodcastID: &second, AttemptNo: 0, SourceType: string(feed.AccessSourceUnknown), ErrorCategory: string(feed.ErrorCategoryUnattempted), RetryDecision: "batch_deadline", IsFinalResult: true},
	})
	require.Equal(t, 2, summary.TotalFeeds)
	require.Equal(t, 1, summary.AttemptedFeeds)
	require.Equal(t, 1, summary.UnattemptedFeeds)
	require.Equal(t, 1, summary.FinalFailures)
	require.Equal(t, "未尝试（批次截止）", summary.UserLabels[string(feed.ErrorCategoryUnattempted)])
}

func TestRecordObservedFeedAttemptsPreservesObservationTime(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.JobFeedAttempt{}))

	executor := &Executor{db: db}
	podcast := &models.Podcast{BaseModel: models.BaseModel{ID: 11}, Title: "节目", FeedURL: "https://example.com/feed.xml"}
	approvedAt := time.Date(2026, 7, 25, 15, 0, 0, 0, time.UTC)
	lastProbeAt := approvedAt.Add(time.Hour)
	execution := &models.JobExecution{
		JobID:                    9,
		PodcastID:                &podcast.ID,
		Status:                   models.ExecutionStatusFailed,
		FeedErrorCategory:        string(feed.ErrorCategoryAccessDenied),
		FeedSourceType:           string(feed.AccessSourcePrimary),
		FeedSourceURL:            podcast.FeedURL,
		FeedUserAgentGateState:   feed.UserAgentGateStateRecovering,
		FeedUserAgentProbeResult: "200",
		FeedUserAgentApprovedBy:  "owner",
		FeedUserAgentApprovedAt:  &approvedAt,
		FeedUserAgentLastProbeAt: &lastProbeAt,
	}
	observedAt := time.Date(2026, 7, 25, 16, 0, 0, 0, time.UTC)
	executor.recordObservedFeedAttempts(9, podcast, execution, []feed.AttemptObservation{{
		Outcome: feed.AccessOutcome{
			SourceType:           feed.AccessSourcePrimary,
			SourceURL:            podcast.FeedURL,
			ErrorCategory:        feed.ErrorCategoryAccessDenied,
			UserAgentGateState:   feed.UserAgentGateStateRecovering,
			UserAgentProbeResult: "200",
			UserAgentApprovedBy:  "owner",
			UserAgentApprovedAt:  &approvedAt,
			UserAgentLastProbeAt: &lastProbeAt,
		},
		ObservedAt: observedAt,
	}}, "batch_deadline")

	var attempt models.JobFeedAttempt
	require.NoError(t, db.Where("job_id = ?", 9).First(&attempt).Error)
	require.Equal(t, observedAt, attempt.AttemptedAt)
	require.Equal(t, feed.UserAgentGateStateRecovering, attempt.UserAgentGateState)
	require.Equal(t, "200", attempt.UserAgentProbeResult)
	require.Equal(t, "owner", attempt.UserAgentApprovedBy)
	require.Equal(t, approvedAt, *attempt.UserAgentApprovedAt)
	require.Equal(t, lastProbeAt, *attempt.UserAgentLastProbeAt)
}

func TestCancelledBatchRecordsUnattemptedFeeds(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(
		&models.Podcast{}, &models.Episode{}, &models.Workflow{}, &models.Job{}, &models.JobExecution{}, &models.JobFeedAttempt{}, &models.Report{},
	))
	service, err := syncsvc.NewServiceWithFeedCoordinator(db, "", feed.NewCoordinator(feed.CoordinatorConfig{}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = service.Close() })
	podcast := models.Podcast{XYZID: "unattempted", Title: "未尝试", FeedURL: "https://example.com/feed.xml"}
	require.NoError(t, db.Create(&podcast).Error)
	wf := &models.Workflow{Name: "unattempted", ScopeType: models.ScopeTypeSpecificPodcasts, ScopeConfig: models.ScopeConfig{PodcastIDs: []int{int(podcast.ID)}}}
	require.NoError(t, db.Create(wf).Error)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	executor := NewExecutor(db, service, nil, nil)
	job, err := executor.Execute(ctx, wf, "manual")
	require.NoError(t, err)
	require.NotNil(t, job)

	var execution models.JobExecution
	require.NoError(t, db.Where("job_id = ?", job.ID).First(&execution).Error)
	require.Equal(t, string(feed.ErrorCategoryUnattempted), execution.FeedErrorCategory)
	var attempt models.JobFeedAttempt
	require.NoError(t, db.Where("job_id = ?", job.ID).First(&attempt).Error)
	require.Equal(t, "caller_cancelled", attempt.RetryDecision)
	require.Equal(t, -1, attempt.AttemptNo)
	require.Equal(t, string(feed.ErrorCategoryUnattempted), attempt.ErrorCategory)
}

func TestRecordedPublicFallbackRepairsOldFinalWithoutErasingRefusal(t *testing.T) {
	id, httpOK := uint(7), 200
	retrievedAt := time.Now()
	address := "https://www.xiaoyuzhoufm.com/podcast/5e285856418a84a04627b7be"
	execution := models.JobExecution{
		JobID: 1, PodcastID: &id, Status: models.ExecutionStatusSuccess,
		FeedSourceType: string(feed.AccessSourceAlternative), FeedSourceURL: address,
		FeedErrorCategory: string(feed.ErrorCategoryNone), FeedTargetDomain: feed.XiaoyuzhouWebDomain,
		FeedIdentityVerification: feed.IdentityVerificationVerifiedMetadata,
		FeedHTTPStatus:           &httpOK, FeedSnapshotRetrievedAt: &retrievedAt,
	}
	attempts := []models.JobFeedAttempt{{
		JobID: 1, PodcastID: &id, AttemptNo: 1, SourceType: string(feed.AccessSourcePrimary),
		ErrorCategory: string(feed.ErrorCategoryAccessDenied), IsFinalResult: true, RetryDecision: "not_needed",
	}}
	attempts = IncludeRecordedPublicFallbacks(attempts, []models.JobExecution{execution})
	require.Len(t, attempts, 2)
	require.False(t, attempts[0].IsFinalResult)
	require.True(t, attempts[1].IsFinalResult)
	require.Equal(t, retrievedAt, attempts[1].AttemptedAt)
	require.Len(t, IncludeRecordedPublicFallbacks(attempts, []models.JobExecution{execution}), 2)
	summary := BuildRootCauseSummary(attempts)
	require.Equal(t, 1, summary.UpstreamRootCauses[string(feed.ErrorCategoryAccessDenied)])
	require.Equal(t, 1, summary.AlternativeSuccesses)
	require.Equal(t, 1, summary.FinalSuccesses)
	require.Zero(t, summary.FinalFailures)
}

func TestPublicFailureDrivesBatchRetry(t *testing.T) {
	for _, cat := range []feed.ErrorCategory{feed.ErrorCategoryTimeout, feed.ErrorCategoryServiceUnavailable, feed.ErrorCategoryNetwork, feed.ErrorCategoryRateLimited} {
		primary := feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryAccessDenied}
		alternative := feed.AccessOutcome{ErrorCategory: cat, SourceType: feed.AccessSourceAlternative, TargetDomain: feed.XiaoyuzhouWebDomain}
		for _, first := range []*feed.AccessOutcome{nil, &primary} {
			chosen := actionableFailure(first, []feed.AttemptObservation{{Outcome: primary}, {Outcome: alternative}, {Outcome: feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryNotObserved}}})
			var exec models.JobExecution
			applyFeedAccessOutcome(&exec, chosen)
			state := &batchFeedState{execution: &exec, attempt: 1}
			now := time.Now()
			decision := (&Executor{}).decideRetry(state, now, now.Add(time.Minute), now)
			require.True(t, decision.Retry)
			require.GreaterOrEqual(t, decision.Wait, 3*time.Second)
			require.LessOrEqual(t, decision.Wait, 8*time.Second)
			state.accessDeniedRetries = 2
			state.transientRetries = 1
			require.False(t, (&Executor{}).decideRetry(state, now, now.Add(time.Minute), now).Retry)
		}
	}
}

func TestAttemptImmediateAdmissionPreservesZeroAndUnknown(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.JobFeedAttempt{}))
	executor := &Executor{db: db}
	podcast := &models.Podcast{BaseModel: models.BaseModel{ID: 2}}
	exec := &models.JobExecution{}
	code := 200
	live := feed.AccessOutcome{SourceType: feed.AccessSourcePrimary, HTTPStatus: &code, ResponseTimeMs: 557,
		Admission: feed.AdmissionTiming{Observed: true}}
	applyFeedAccessOutcome(exec, &live)
	executor.recordObservedFeedAttempts(5, podcast, exec, []feed.AttemptObservation{{Outcome: live}}, "not_needed")
	executor.recordFeedAttempt(6, podcast, exec, 1, "not_needed")
	shared := feed.AccessOutcome{SourceType: feed.AccessSourceSharedCache, HTTPStatus: &code,
		Admission: feed.AdmissionTiming{Queue: 60 * time.Millisecond}}
	executor.recordObservedFeedAttempts(7, podcast, exec, []feed.AttemptObservation{{Outcome: shared}}, "not_needed")
	read := func(id uint) models.JobFeedAttempt {
		t.Helper()
		rows, err := ListFeedAttempts(db, id)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}
	first := read(5)
	require.NotNil(t, first.QueueMs)
	require.NotNil(t, first.SpacingMs)
	require.Equal(t, int64(0), *first.QueueMs)
	require.Equal(t, int64(0), *first.SpacingMs)
	require.NotNil(t, first.RequestMs)
	require.Equal(t, int64(557), *first.RequestMs)
	old := read(6)
	require.Nil(t, old.QueueMs)
	require.Nil(t, old.SpacingMs)
	other := read(7)
	require.NotNil(t, other.QueueMs)
	require.Equal(t, int64(60), *other.QueueMs)
	require.Nil(t, other.RequestMs)
}

func TestAttemptQueueEvidenceRoundTrip(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.JobFeedAttempt{}))
	executor := &Executor{db: db}
	p := &models.Podcast{BaseModel: models.BaseModel{ID: 2}}
	outcome := feed.AccessOutcome{SourceType: feed.AccessSourceAlternative, Admission: feed.AdmissionTiming{Queue: 14 * time.Second, Spacing: 2 * time.Second}, ResponseTimeMs: 153, ErrorCategory: feed.ErrorCategoryTimeout}
	x := &models.JobExecution{}
	applyFeedAccessOutcome(x, &outcome)
	executor.recordObservedFeedAttempts(5, p, x, []feed.AttemptObservation{{Outcome: outcome}}, "")
	executor.patchLastAttemptRetryDecision(5, 2, "transient_backoff", 6*time.Second)
	attempts, err := ListFeedAttempts(db, 5)
	require.NoError(t, err)
	require.Len(t, attempts, 1)
	got := attempts[0]
	require.EqualValues(t, 14000, *got.QueueMs)
	require.EqualValues(t, 2000, *got.SpacingMs)
	require.EqualValues(t, 153, *got.RequestMs)
	require.EqualValues(t, 6000, *got.RetryWaitMs)
}

func TestLocalCancellationIsNotAnUpstreamCause(t *testing.T) {
	for _, phase := range []feed.FailurePhase{feed.FailurePhaseAccessGate, feed.FailurePhaseQueue, feed.FailurePhaseSpacing, feed.FailurePhaseSent, ""} {
		a := models.JobFeedAttempt{IsFinalResult: true, ErrorCategory: string(feed.ErrorCategoryCancelled), FailurePhase: string(phase)}
		got := BuildRootCauseSummary([]models.JobFeedAttempt{a})
		require.Empty(t, got.UpstreamRootCauses)
		if phase == "" || phase == feed.FailurePhaseSent {
			require.Zero(t, got.UnattemptedFeeds)
		} else {
			require.Equal(t, 1, got.UnattemptedFeeds)
		}
	}
}

func TestActiveDeadlineDoesNotReplaceBatchOrSourceTimeout(t *testing.T) {
	require.Equal(t, 10*time.Minute, (&Executor{}).batchWindow())
	require.Equal(t, 45*time.Second, syncsvc.WorkflowFeedBudget)
	for _, tc := range []struct {
		name     string
		parent   error
		category feed.ErrorCategory
		active   bool
	}{
		{"active", nil, feed.ErrorCategoryCancelled, true},
		{"caller", context.Canceled, feed.ErrorCategoryCancelled, false},
		{"batch", context.DeadlineExceeded, feed.ErrorCategoryCancelled, false},
		{"upstream", nil, feed.ErrorCategoryTimeout, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			batch, stop := context.WithCancelCause(t.Context())
			defer stop(context.Canceled)
			ctx, cancel := feed.WithActiveBudget(batch, 10*time.Millisecond, nil)
			defer cancel()
			collector := &feed.AttemptCollector{}
			collector.Record(feed.AccessOutcome{ErrorCategory: tc.category, FailurePhase: feed.FailurePhaseSent})
			if tc.parent != nil {
				stop(tc.parent)
			}
			<-ctx.Done()
			require.Equal(t, tc.active, workflowObservations(collector, ctx, batch)[0].ActiveDeadline)
			if tc.parent == context.Canceled {
				require.Equal(t, "caller_cancelled", batchExitReason(batch))
			}
			if tc.parent == context.DeadlineExceeded {
				require.Equal(t, "batch_deadline", batchExitReason(batch))
			}
		})
	}
}
