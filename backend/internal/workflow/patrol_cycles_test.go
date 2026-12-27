package workflow

import (
	"context"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPatrolContinuousPeriods(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "连续日报", true)
	now := patrolNow
	from := now.AddDate(0, 0, -3)
	require.NoError(t, (patrolState{LastCheck: from, LastSuccess: from.Add(3 * time.Minute)}).save(db))
	slot := from.Add(-15*time.Minute).AddDate(0, 0, 1)
	j := patrolJob(t, db, wf.ID, "cron-catchup", now, models.JobStatusCompleted, time.Minute)
	require.NoError(t, db.Model(&j).Update("planned_at", slot.UTC()).Error)
	patrolJob(t, db, wf.ID, "manual", now, models.JobStatusCompleted, time.Minute)
	r, err := RunScheduledPatrol(t.Context(), db, now)
	require.NoError(t, err)
	require.Equal(t, 2, r.ByKind[models.PatrolKindMissedRun])
	hist, err := ReadCycleHistory(db, wf.ID, time.Time{}, time.Time{}, now.Add(time.Minute), false)
	require.NoError(t, err)
	require.Len(t, hist.Items, 3)
	require.Equal(t, "caught_up", hist.Items[0].Status)
	require.Equal(t, j.ID, hist.Items[0].JobID)
	require.True(t, hist.Items[0].Missed)
	require.Equal(t, "missing", hist.Items[1].Status)
	require.Equal(t, "missing", hist.Items[2].Status)
}

func TestPatrolGraceAndIndependentWake(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "零点", true)
	slot := patrolNow.Add(-15 * time.Minute)
	first, err := RunScheduledPatrol(t.Context(), db, slot)
	require.NoError(t, err)
	require.Zero(t, first.ByKind[models.PatrolKindMissedRun])
	require.Equal(t, slotGrace, NextPatrolCheck(db, slot))
	skipped, err := RunScheduledPatrol(t.Context(), db, slot.Add(time.Minute))
	require.NoError(t, err)
	require.Zero(t, skipped.CheckedAt)
	due, err := RunScheduledPatrol(t.Context(), db, slot.Add(slotGrace))
	require.NoError(t, err)
	require.Equal(t, 1, due.ByKind[models.PatrolKindMissedRun])
	job := patrolJob(t, db, wf.ID, "cron-catchup", slot.Add(time.Hour), models.JobStatusFailed, time.Second)
	require.NoError(t, db.Model(&job).Update("planned_at", slot.UTC()).Error)
	_, err = RunDailyPatrol(t.Context(), db, slot.Add(2*time.Hour))
	require.NoError(t, err)
	var missed models.WorkflowPatrolFinding
	require.NoError(t, db.Where("kind=?", models.PatrolKindMissedRun).First(&missed).Error)
	require.Equal(t, models.PatrolStatusOpen, missed.Status)
}

func TestPatrolScheduleIntervals(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "变更", true)
	require.NoError(t, db.First(&wf, wf.ID).Error)
	start := patrolNow.AddDate(0, 0, -3)
	for i := 1; i <= 2; i++ {
		old := wf
		at := start.AddDate(0, 0, i)
		wf.ScheduleSince = &at
		wf.IsEnabled = i == 2
		wf.Schedule = "0 0 6 * * *"
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Save(&wf).Error; err != nil {
				return err
			}
			return RecordScheduleChange(tx, &old, &wf)
		}))
	}
	require.NoError(t, (patrolState{LastCheck: start, LastSuccess: start}).save(db))
	r, err := RunScheduledPatrol(t.Context(), db, patrolNow)
	require.NoError(t, err)
	require.Equal(t, 2, r.ByKind[models.PatrolKindMissedRun])
	page, err := ReadCycleHistory(db, wf.ID, start, patrolNow, patrolNow.Add(time.Second), false)
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	require.Equal(t, 7, page.Items[0].At.Local().Hour())
	require.Equal(t, 6, page.Items[1].At.Local().Hour())
}

func TestPatrolResumeAfterMidnightAndRejectFuture(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "断点", true)
	start := patrolNow.AddDate(0, 0, -3)
	state := patrolState{Pending: patrolNow, LastCheck: start, LastSuccess: start, From: start, Cursor: patrolCursor{wf.ID, start.AddDate(0, 0, 1)}}
	require.NoError(t, state.save(db))
	tomorrow := patrolNow.AddDate(0, 0, 1)
	r, err := RunScheduledPatrol(t.Context(), db, tomorrow)
	require.NoError(t, err)
	require.True(t, r.CheckedAt.Equal(patrolNow))
	require.Equal(t, 2, r.ByKind[models.PatrolKindMissedRun])
	r, err = RunScheduledPatrol(t.Context(), db, tomorrow.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, 1, r.ByKind[models.PatrolKindMissedRun])
	_, err = RunDailyPatrol(t.Context(), db, start)
	require.Error(t, err)
	saved, err := readPatrolState(db)
	require.NoError(t, err)
	require.True(t, saved.LastCheck.Equal(tomorrow.Add(time.Minute)))
}

// Losing the worker between commits must leave an exact prefix, even if
// another day has begun by the time the next process takes over.
func TestPatrolInterruptedCycleTransaction(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "断电演练", true)
	start := patrolNow.AddDate(0, 0, -4)
	require.NoError(t, (patrolState{LastCheck: start, LastSuccess: start}).save(db))
	require.NoError(t, db.Exec(`CREATE TEMP TRIGGER interrupt_page BEFORE UPDATE ON sync_configs
 WHEN old.config_key='workflow.patrol.daily.v1' AND json_extract(old.config_value,'$.Cursor.Workflow')>0
 AND json_extract(new.config_value,'$.Cursor.Through')<>json_extract(old.config_value,'$.Cursor.Through')
 BEGIN SELECT RAISE(ABORT,'interrupt_page'); END`).Error)
	_, err := RunScheduledPatrol(t.Context(), db, patrolNow)
	require.ErrorContains(t, err, "interrupt_page")
	state, err := readPatrolState(db)
	require.NoError(t, err)
	require.True(t, state.LastCheck.Equal(start))
	require.True(t, state.Cursor.Through.Equal(start.Add(24*time.Hour)))
	require.Equal(t, wf.ID, state.Cursor.Workflow)
	var rows []models.WorkflowPatrolFinding
	require.NoError(t, db.Where("kind=?", models.PatrolKindMissedRun).Find(&rows).Error)
	require.Len(t, rows, 1)
	first := rows[0].ID
	require.NoError(t, db.Exec("DROP TRIGGER interrupt_page").Error)
	resume := patrolNow.AddDate(0, 0, 1)
	result, err := RunScheduledPatrol(t.Context(), db, resume)
	require.NoError(t, err)
	require.True(t, result.CheckedAt.Equal(patrolNow))
	require.NoError(t, db.Where("kind=?", models.PatrolKindMissedRun).Order("id").Find(&rows).Error)
	require.Len(t, rows, 4)
	require.Equal(t, first, rows[0].ID)
	for _, r := range rows {
		require.Equal(t, 1, r.Occurrences)
	}
	state, err = readPatrolState(db)
	require.NoError(t, err)
	require.True(t, state.LastCheck.Equal(patrolNow))
	require.True(t, state.Pending.IsZero())
	result, err = RunScheduledPatrol(t.Context(), db, resume.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, 1, result.ByKind[models.PatrolKindMissedRun])
}

func TestPatrolTwoFridaysAcrossShutdown(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "周五", true)
	start := patrolNow.AddDate(0, 0, -14)
	require.NoError(t, db.Model(&wf).Updates(map[string]any{"schedule": "0 15 6 * * 5", "created_at": start.AddDate(0, 0, -1)}).Error)
	require.NoError(t, (patrolState{LastCheck: start, LastSuccess: start}).save(db))
	result, err := RunScheduledPatrol(t.Context(), db, patrolNow)
	require.NoError(t, err)
	require.Equal(t, 2, result.ByKind[models.PatrolKindMissedRun])
	first := time.Date(2026, 12, 11, 6, 15, 0, 0, time.Local)
	job := patrolJob(t, db, wf.ID, "cron-catchup", patrolNow.Add(time.Hour), models.JobStatusCompleted, time.Minute)
	require.NoError(t, db.Model(&job).Update("planned_at", first.UTC()).Error)
	_, err = RunDailyPatrol(t.Context(), db, patrolNow.Add(2*time.Hour))
	require.NoError(t, err)
	page, err := ReadCycleHistory(db, wf.ID, start, patrolNow, patrolNow.Add(3*time.Hour), false)
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	require.Equal(t, job.ID, page.Items[0].JobID)
	require.Equal(t, "missing", page.Items[1].Status)
	require.True(t, page.Items[1].At.Equal(first.AddDate(0, 0, 7)))
}

func TestPatrolHostZoneTransition(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "跨时区", true)
	require.NoError(t, db.First(&wf, wf.ID).Error)
	checked := patrolNow.AddDate(0, 0, -2)
	known := currentEpoch(&wf)
	known.Zone = "America/New_York"
	if known.Zone == scheduleZone() {
		known.Zone = "Asia/Shanghai"
	}
	require.NoError(t, saveConfig(db, scheduleKey(wf.ID), []scheduleEpoch{known}))
	require.NoError(t, (patrolState{LastCheck: checked, LastSuccess: checked, Baseline: checked.AddDate(0, 0, -1)}).save(db))
	result, err := RunScheduledPatrol(t.Context(), db, patrolNow)
	require.NoError(t, err)
	require.Zero(t, result.ByKind[models.PatrolKindMissedRun])
	list, err := epochs(db, &wf)
	require.NoError(t, err)
	require.Len(t, list, 3)
	require.Equal(t, known.Zone, list[0].Zone)
	require.Equal(t, "", list[1].Zone)
	require.True(t, checked.Equal(list[1].From))
	require.True(t, patrolNow.Equal(list[2].From))
	require.Equal(t, scheduleZone(), list[2].Zone)
	next := patrolNow.AddDate(0, 0, 1)
	result, err = RunScheduledPatrol(t.Context(), db, next)
	require.NoError(t, err)
	require.Equal(t, 1, result.ByKind[models.PatrolKindMissedRun])
	history, err := ReadCycleHistory(db, wf.ID, checked, next, next.Add(time.Second), false)
	require.NoError(t, err)
	require.Equal(t, "unknown", history.Items[0].Status)
	require.Equal(t, "missing", history.Items[len(history.Items)-1].Status)
}

func TestPatrolWakeNoLaterThanMidnight(t *testing.T) {
	db := newPatrolDB(t)
	now := time.Date(2026, 12, 21, 23, 59, 0, 0, time.Local)
	require.NoError(t, (patrolState{Day: patrolDay(now), Recheck: now, LastCheck: now, LastSuccess: now}).save(db))
	require.Equal(t, time.Minute, NextPatrolCheck(db, now))
}

func TestPatrolGraceDoesNotChainFullChecks(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "每分钟", true)
	require.NoError(t, db.Model(&wf).Update("schedule", "0 * * * * *").Error)
	now := patrolNow
	start := now.Add(-200 * time.Millisecond)
	require.NoError(t, (patrolState{LastCheck: start, LastSuccess: start}).save(db))
	_, err := RunDailyPatrol(t.Context(), db, now)
	require.NoError(t, err)
	before, err := readPatrolState(db)
	require.NoError(t, err)
	require.True(t, before.Recheck.Equal(now))
	r, err := RunScheduledPatrol(t.Context(), db, now.Add(slotGrace))
	require.NoError(t, err)
	require.Equal(t, 1, r.ByKind[models.PatrolKindMissedRun])
	saved, err := readPatrolState(db)
	require.NoError(t, err)
	require.True(t, saved.Recheck.IsZero())
	require.True(t, saved.LastCheck.Equal(now))
	require.True(t, saved.LastSuccess.Equal(before.LastSuccess))
	require.Equal(t, nextMidnight(now.Add(slotGrace)), NextPatrolCheck(db, now.Add(slotGrace)))
}

func TestPatrolBudgetYieldsWithoutAdvancingSuccess(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "限时续查", true)
	start := patrolNow.AddDate(0, 0, -3)
	require.NoError(t, (patrolState{LastCheck: start, LastSuccess: start}).save(db))
	// Compress the automatic budget, spending its first second outside
	// the page transactions. The remaining time is reserved for checkpointing.
	delayed := false
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:patrol_budget", func(tx *gorm.DB) {
		if !delayed && strings.HasPrefix(tx.Statement.SQL.String(), "CREATE TEMP TABLE IF NOT EXISTS patrol_revision") {
			delayed = true
			time.Sleep(1050 * time.Millisecond)
		}
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 3600*time.Millisecond)
	defer cancel()
	result, err := RunScheduledPatrol(ctx, db, patrolNow)
	require.NoError(t, err)
	require.True(t, delayed)
	require.Zero(t, result.CheckedAt)
	saved, err := readPatrolState(db)
	require.NoError(t, err)
	require.True(t, saved.LastCheck.Equal(start))
	require.True(t, saved.Pending.Equal(patrolNow))
	require.Zero(t, saved.Failures)
	require.WithinDuration(t, patrolNow.Add(time.Minute), saved.RetryAt, 4*time.Second)
	early, err := RunScheduledPatrol(t.Context(), db, saved.RetryAt.Add(-time.Second))
	require.NoError(t, err)
	require.Zero(t, early.CheckedAt)
	completed, err := RunScheduledPatrol(t.Context(), db, saved.RetryAt)
	require.NoError(t, err)
	require.True(t, completed.CheckedAt.Equal(patrolNow))
	var rows []models.WorkflowPatrolFinding
	require.NoError(t, db.Where("workflow_id=? AND kind=?", wf.ID, models.PatrolKindMissedRun).Find(&rows).Error)
	require.Len(t, rows, 3)
	for _, row := range rows {
		require.Equal(t, 1, row.Occurrences)
	}
}

func TestPatrolUnreadableStateNeverStartsNewBaseline(t *testing.T) {
	for _, broken := range []string{"{", "{}", "null"} {
		db := newPatrolDB(t)
		require.NoError(t, db.Create(&models.SyncConfig{ConfigKey: patrolStateKey, ConfigValue: broken}).Error)
		_, err := RunScheduledPatrol(t.Context(), db, patrolNow)
		require.Error(t, err)
		var cfg models.SyncConfig
		require.NoError(t, db.First(&cfg).Error)
		require.Equal(t, broken, cfg.ConfigValue)
	}
}
