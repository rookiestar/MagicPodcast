package scheduler

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"magicpodcast/internal/models"
	"magicpodcast/internal/workflow"
)

func TestRecoveryYieldsBeforeRegularSlot(t *testing.T) {
	db := setupPatrolDB(t)
	wf := createTestWorkflow(t, db, 1, true, time.Now().Add(3*time.Minute).Format("05 04 15 * * *"))
	s := NewScheduler(db, nil)
	require.NoError(t, s.registerWorkflow(wf))
	s.cron.Start()
	defer s.Stop()
	// A full-length catch-up must not start before a regular daily run.
	_, err := s.runCatchup(t.Context(), wf)
	require.ErrorIs(t, err, workflow.ErrWorkflowJobActive)
	var jobs int64
	require.NoError(t, db.Model(&models.Job{}).Count(&jobs).Error)
	require.Zero(t, jobs)
}

func TestRecoveryRegularWaitsForActiveHandoff(t *testing.T) {
	db := setupPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}, &models.ReportEpisodeInclusion{}))
	wf := createTestWorkflow(t, db, 2, true, "0 30 7 * * *")
	slot := time.Now().Add(-time.Second).UTC()
	require.NoError(t, db.Model(wf).Update("next_run_at", slot).Error)
	s := NewScheduler(db, workflow.NewExecutor(db, nil, nil, nil))
	job := models.Job{WorkflowID: wf.ID, TriggeredBy: "cron-catchup", Status: models.JobStatusRunning}
	require.NoError(t, db.Create(&job).Error)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	s.activeRecovery = &runningRecovery{wf.ID, cancel, release}
	done := make(chan struct{})
	go func() { defer close(done); s.executeWorkflow(wf.ID) }()
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("补跑未让出执行权")
	}
	err := db.Model(&job).Update("status", models.JobStatusCancelled).Error
	close(release)
	require.NoError(t, err)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("正常执行未完成")
	}
	var regular models.Job
	require.NoError(t, db.Where("triggered_by=?", "cron").First(&regular).Error)
	require.NotNil(t, regular.PlannedAt)
	require.True(t, regular.PlannedAt.Equal(slot))
	var updated models.Workflow
	require.NoError(t, db.First(&updated, wf.ID).Error)
	require.True(t, updated.NextRunAt.After(slot))
}

func TestPatrolManualWakesSleepingWorker(t *testing.T) {
	db := setupPatrolDB(t)
	now := time.Now()
	_, err := workflow.RunDailyPatrol(t.Context(), db, now)
	require.NoError(t, err)
	ready := make(chan struct{}, 2)
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:patrol_sleep", func(tx *gorm.DB) {
		if tx.Statement.Table == "sync_configs" {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	}))
	s := NewScheduler(db, nil)
	s.startDailyPatrol()
	defer s.Stop()
	for range 2 {
		select {
		case <-ready:
		case <-time.After(time.Second):
			t.Fatal("后台尚未读取巡检进度")
		}
	}
	// Simulate elapsed grace using the durable state written by the manual path.
	due := now.Add(-6 * time.Minute)
	require.NoError(t, db.Exec("UPDATE sync_configs SET config_value=json_set(config_value,'$.Recheck',?) WHERE config_key=?", due.UTC().Format(time.RFC3339), "workflow.patrol.daily.v1").Error)
	s.RefreshPatrolTimer()
	require.Eventually(t, func() bool {
		var recheck string
		err := db.Raw("SELECT json_extract(config_value,'$.Recheck') FROM sync_configs WHERE config_key='workflow.patrol.continuous.v1'").Scan(&recheck).Error
		var daily string
		err2 := db.Raw("SELECT json_extract(config_value,'$.Recheck') FROM sync_configs WHERE config_key='workflow.patrol.daily.v1'").Scan(&daily).Error
		return err == nil && err2 == nil && daily == recheck && daily == "0001-01-01T00:00:00Z"
	}, 2*time.Second, 10*time.Millisecond, fmt.Sprintf("未从 %v 唤醒", now))
}
