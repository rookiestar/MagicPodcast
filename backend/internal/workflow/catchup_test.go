package workflow

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	stdsync "sync"
	"sync/atomic"
	"testing"
	"time"

	"magicpodcast/internal/models"
	syncsvc "magicpodcast/internal/sync"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func stoppedDaily(t *testing.T, db *gorm.DB, name string, now time.Time) models.Workflow {
	t.Helper()
	wf := patrolWorkflow(t, db, name, true)
	first := time.Date(now.Year(), now.Month(), now.Day()-3, 7, 30, 0, 0, time.Local).UTC()
	require.NoError(t, db.Model(&wf).Updates(map[string]any{"created_at": first.AddDate(0, 0, -5), "next_run_at": first}).Error)
	require.NoError(t, db.First(&wf, wf.ID).Error)
	return wf
}

func TestRecoveryClaimSurvivesRestart(t *testing.T) {
	db := newPatrolDB(t)
	now := time.Now()
	a, b := stoppedDaily(t, db, "甲", now), stoppedDaily(t, db, "乙", now)
	old, ok, err := FreezeRecovery(db, a.ID, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, old.First.Equal(*a.NextRunAt))
	again, ok, err := FreezeRecovery(db, a.ID, now.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, old, again)
	other, ok, err := FreezeRecovery(db, b.ID, now)
	require.NoError(t, err)
	require.True(t, ok)
	manual, err := ClaimActiveJob(db, a.ID, "manual")
	require.NoError(t, err)
	_, err = claimScheduledJob(db, a.ID, "cron-catchup", &old.First)
	require.ErrorIs(t, err, ErrWorkflowJobActive)
	require.NoError(t, db.Model(manual).Update("status", models.JobStatusCompleted).Error)
	started, err := claimScheduledJob(db, a.ID, "cron-catchup", &old.First)
	require.NoError(t, err)
	_, err = claimScheduledJob(db, b.ID, "cron-catchup", &other.First)
	require.ErrorIs(t, err, ErrWorkflowJobActive)
	_, err = claimScheduledJob(db, a.ID, "cron-catchup", &old.First)
	require.ErrorIs(t, err, ErrCatchupConsumed)
	require.NoError(t, db.Model(started).Update("status", models.JobStatusFailed).Error)
	resumed, ok, err := FreezeRecovery(db, a.ID, now)
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, started.ID, resumed.JobID)
	pending, err := PendingRecovery(db, a.ID)
	require.NoError(t, err)
	require.Nil(t, pending)
	_, err = claimScheduledJob(db, b.ID, "cron-catchup", &other.First)
	require.NoError(t, err)
	var count int64
	require.NoError(t, db.Model(&models.Job{}).Where("workflow_id=? AND triggered_by='cron-catchup'", a.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	second, ok, err := FreezeRecovery(db, a.ID, now.AddDate(0, 0, 2))
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, second.First.After(old.Through))
}

func TestRecoveryGuardRollbackAndNormalPriority(t *testing.T) {
	db := newPatrolDB(t)
	now := time.Now()
	wf := stoppedDaily(t, db, "等待", now)
	first, ok, err := FreezeRecovery(db, wf.ID, now)
	require.NoError(t, err)
	require.True(t, ok)
	next := now.Add(time.Second)
	require.NoError(t, db.Model(&wf).Update("next_run_at", next).Error)
	_, err = claimScheduledJob(db, wf.ID, "cron-catchup", &first.First)
	require.ErrorIs(t, err, ErrWorkflowJobActive)
	regular, err := claimScheduledJob(db, wf.ID, "cron", &next)
	require.NoError(t, err)
	require.NoError(t, db.Model(regular).Update("status", models.JobStatusCompleted).Error)
	require.NoError(t, db.Model(&wf).Update("next_run_at", now.Add(time.Hour)).Error)
	require.NoError(t, db.Exec("CREATE TEMP TRIGGER stop_claim BEFORE UPDATE ON sync_configs BEGIN SELECT RAISE(ABORT, 'stop'); END").Error)
	_, err = claimScheduledJob(db, wf.ID, "cron-catchup", &first.First)
	require.ErrorContains(t, err, "stop")
	var count int64
	require.NoError(t, db.Model(&models.Job{}).Where("triggered_by='cron-catchup'").Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Exec("DROP TRIGGER stop_claim").Error)
	require.NoError(t, db.Model(&wf).Update("is_enabled", false).Error)
	_, err = claimScheduledJob(db, wf.ID, "cron-catchup", &first.First)
	require.ErrorIs(t, err, ErrCatchupConsumed)
}

func TestRecoveryRespectsOldEvidenceAndSchedule(t *testing.T) {
	db := newPatrolDB(t)
	now := time.Now()
	wf := stoppedDaily(t, db, "旧版", now)
	j := patrolJob(t, db, wf.ID, "cron-catchup", now, models.JobStatusFailed, time.Minute)
	require.NoError(t, db.Model(&j).Update("planned_at", wf.NextRunAt).Error)
	group, pending, err := FreezeRecovery(db, wf.ID, now)
	require.NoError(t, err)
	require.False(t, pending)
	require.Equal(t, j.ID, group.JobID)
	altered := stoppedDaily(t, db, "排期不符", now)
	require.NoError(t, db.Model(&altered).Update("schedule", "0 0 6 * * *").Error)
	_, pending, err = FreezeRecovery(db, altered.ID, now)
	require.NoError(t, err)
	require.False(t, pending)
}

func TestRecoveryLegacyEvidenceAndConsumption(t *testing.T) {
	db := newPatrolDB(t)
	now := time.Now()
	wf := stoppedDaily(t, db, "历史任务", now)
	j := patrolJob(t, db, wf.ID, "cron-catchup", wf.NextRunAt.Add(5*time.Minute), models.JobStatusFailed, time.Minute)
	r, due, err := FreezeRecovery(db, wf.ID, now)
	require.NoError(t, err)
	require.False(t, due)
	require.Equal(t, j.ID, r.JobID)
	other := stoppedDaily(t, db, "执行证据迟到", now)
	group, due, err := FreezeRecovery(db, other.ID, now)
	require.NoError(t, err)
	require.True(t, due)
	regular := patrolJob(t, db, other.ID, "cron", now, models.JobStatusCompleted, time.Second)
	require.NoError(t, db.Model(&regular).Update("planned_at", group.First).Error)
	_, err = claimScheduledJob(db, other.ID, "cron-catchup", &group.First)
	require.ErrorIs(t, err, ErrCatchupConsumed)
	var jobs int64
	require.NoError(t, db.Model(&models.Job{}).Where("workflow_id=? AND triggered_by=?", other.ID, "cron-catchup").Count(&jobs).Error)
	require.Zero(t, jobs)
}

func TestRecoveryLateEvidenceReleasesNextOutage(t *testing.T) {
	db := newPatrolDB(t)
	now := time.Now()
	wf := stoppedDaily(t, db, "迟到证据后的独立停机", now)
	group, due, err := FreezeRecovery(db, wf.ID, now)
	require.NoError(t, err)
	require.True(t, due)
	j := patrolJob(t, db, wf.ID, "cron", now, models.JobStatusCompleted, time.Second)
	require.NoError(t, db.Model(&j).Update("planned_at", group.First).Error)
	_, err = claimScheduledJob(db, wf.ID, "cron-catchup", &group.First)
	require.ErrorIs(t, err, ErrCatchupConsumed)
	next, due, err := FreezeRecovery(db, wf.ID, now.AddDate(0, 0, 2))
	require.NoError(t, err)
	require.True(t, due)
	require.True(t, next.First.After(group.Through))
}

func TestRecoveryFailedBeforePatrolLeavesGap(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "失败补跑", true)
	slot := patrolNow.Add(-15 * time.Minute)
	j := patrolJob(t, db, wf.ID, "cron-catchup", patrolNow.Add(-time.Minute), models.JobStatusFailed, time.Second)
	require.NoError(t, db.Model(&j).Updates(map[string]any{"planned_at": slot.UTC(), "error_count": 3}).Error)
	_, err := RunScheduledPatrol(t.Context(), db, patrolNow)
	require.NoError(t, err)
	var gap models.WorkflowPatrolFinding
	require.NoError(t, db.Where("kind=? AND status=?", models.PatrolKindMissedRun, models.PatrolStatusOpen).First(&gap).Error)
	require.Contains(t, gap.Reason, "补跑")
	require.Contains(t, gap.Reason, "3")
}

func TestRecoveryRefusesInvalidPendingSlot(t *testing.T) {
	db := newPatrolDB(t)
	now := time.Now()
	wf := stoppedDaily(t, db, "旧计划不可信", now)
	bad := Recovery{First: wf.NextRunAt.Add(time.Minute), Through: now, Rule: wf.Schedule}
	require.NoError(t, saveConfig(db, recoveryKey(wf.ID), bad))
	task, err := PendingRecovery(db, wf.ID)
	require.NoError(t, err)
	require.Nil(t, task)
}

// Run through the real executor, holding the only feed on loopback to force
// overlap. Neither the read-only history nor retries may schedule more work.
func TestRecoveryPatrolOrdering(t *testing.T) {
	for _, order := range []string{"patrol-first", "recovery-first", "overlap"} {
		t.Run(order, func(t *testing.T) {
			db := newPatrolDB(t)
			now := time.Now().Truncate(time.Second)
			first := now.AddDate(0, 0, -2).Add(-time.Hour)
			wf := patrolWorkflow(t, db, order, true)
			require.NoError(t, db.Model(&wf).Updates(map[string]any{"created_at": first.AddDate(0, 0, -5), "schedule": fmt.Sprintf("%d %d %d * * *", first.Second(), first.Minute(), first.Hour()), "next_run_at": first.UTC()}).Error)
			start := first.Add(-time.Hour)
			require.NoError(t, (patrolState{LastCheck: start, LastSuccess: start}).save(db))
			var requests atomic.Int32
			arrived, release := make(chan struct{}, 1), make(chan struct{})
			unblock := stdsync.OnceFunc(func() { close(release) })
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveRobotsNotFoundWorkflow(w, r) {
					return
				}
				if requests.Add(1) == 1 {
					arrived <- struct{}{}
				}
				<-release
				w.Header().Set("Content-Type", "application/rss+xml")
				_, _ = w.Write([]byte(rssFeedWithEpisodes("恢复样本", first.Add(-time.Hour))))
			}))
			t.Cleanup(server.Close)
			defer unblock()
			podcast := models.Podcast{XYZID: "recovery", Title: "恢复样本", FeedURL: server.URL + "/feed.xml", IsSubscribed: true}
			require.NoError(t, db.Create(&podcast).Error)
			require.NoError(t, db.Model(&podcast).Update("created_at", first.AddDate(0, 0, -3)).Error)
			service, err := syncsvc.NewService(db, "")
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, service.Close()) })
			summary := &stubSummarizer{}
			exec := NewExecutor(db, service, nil, summary)
			exec.UseInstantBatchClock()
			group, due, err := FreezeRecovery(db, wf.ID, now)
			require.NoError(t, err)
			require.True(t, due)
			require.True(t, group.Through.Equal(first.AddDate(0, 0, 2)))
			pending, err := PendingRecovery(db, wf.ID)
			require.NoError(t, err)
			require.NotNil(t, pending)
			patrol := func() {
				_, err := RunScheduledPatrol(t.Context(), db, now)
				require.NoError(t, err)
			}
			if order == "patrol-first" {
				patrol()
			}
			type result struct {
				job *models.Job
				err error
			}
			done := make(chan result, 1)
			go func() { j, e := exec.Execute(t.Context(), pending, "cron-catchup"); done <- result{j, e} }()
			select {
			case <-arrived:
			case <-time.After(5 * time.Second):
				t.Fatal("未进入抓取")
			}
			if order == "overlap" {
				patrol()
			}
			unblock()
			res := <-done
			require.NoError(t, res.err)
			require.Equal(t, models.JobStatusCompleted, res.job.Status)
			var refreshed models.Workflow
			require.NoError(t, db.First(&refreshed, wf.ID).Error)
			require.NotNil(t, refreshed.LastExecutionAt)
			require.True(t, refreshed.LastExecutionAt.Equal(*res.job.EndTime))
			require.True(t, refreshed.NextRunAt.After(now))
			if order == "recovery-first" {
				patrol()
			}
			var open int64
			require.NoError(t, db.Model(&models.WorkflowPatrolFinding{}).Where("kind=? AND status=?", models.PatrolKindMissedRun, models.PatrolStatusOpen).Count(&open).Error)
			require.EqualValues(t, 2, open)
			_, err = RunDailyPatrol(t.Context(), db, now.Add(time.Minute))
			require.NoError(t, err)
			_, due, err = FreezeRecovery(db, wf.ID, now.Add(2*time.Minute))
			require.NoError(t, err)
			require.False(t, due)
			page, err := ReadCycleHistory(db, wf.ID, time.Time{}, time.Time{}, now.Add(3*time.Minute), false)
			require.NoError(t, err)
			require.Len(t, page.Items, 3)
			require.Equal(t, "caught_up", page.Items[0].Status)
			require.NotZero(t, page.Items[0].ReportID)
			require.NotNil(t, page.Items[0].From)
			require.NotNil(t, page.Items[0].Until)
			require.Equal(t, "missing", page.Items[1].Status)
			require.Equal(t, "missing", page.Items[2].Status)
			var reports int64
			require.NoError(t, db.Model(&models.Report{}).Count(&reports).Error)
			require.EqualValues(t, 1, reports)
			require.EqualValues(t, 1, requests.Load())
			require.Equal(t, 1, summary.calls)
		})
	}
}

func TestRecoveryExhaustedQueueIsNotShownAsRunning(t *testing.T) {
	db := newPatrolDB(t)
	now := time.Now()
	wf := stoppedDaily(t, db, "等待超限", now)
	group, due, err := FreezeRecovery(db, wf.ID, now)
	require.NoError(t, err)
	require.True(t, due)
	require.NoError(t, PauseRecovery(db, wf.ID, group.First))
	pending, err := PendingRecovery(db, wf.ID)
	require.NoError(t, err)
	require.Nil(t, pending)
	require.NoError(t, (patrolState{Baseline: group.First.Add(-time.Hour), LastCheck: now, LastSuccess: now}).save(db))
	page, err := ReadCycleHistory(db, wf.ID, time.Time{}, time.Time{}, now, false)
	require.NoError(t, err)
	require.NotEmpty(t, page.Items)
	require.False(t, page.Items[0].PendingRecovery)
	require.Contains(t, page.Items[0].Reason, "已暂停")
	again, due, err := FreezeRecovery(db, wf.ID, now.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, due)
	require.Equal(t, group, again)
}

func TestRecoveryCancelledBeforeClaimRetainsAllowance(t *testing.T) {
	db := newPatrolDB(t)
	now := time.Now()
	wf := stoppedDaily(t, db, "交接取消", now)
	_, due, err := FreezeRecovery(db, wf.ID, now)
	require.NoError(t, err)
	require.True(t, due)
	pending, err := PendingRecovery(db, wf.ID)
	require.NoError(t, err)
	require.NotNil(t, pending)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	job, err := NewExecutor(db, nil, nil, nil).Execute(ctx, pending, "cron-catchup")
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, job)
	next, err := PendingRecovery(db, wf.ID)
	require.NoError(t, err)
	require.NotNil(t, next)
	require.True(t, next.NextRunAt.Equal(*pending.NextRunAt))
	var count int64
	require.NoError(t, db.Model(&models.Job{}).Count(&count).Error)
	require.Zero(t, count)
}
