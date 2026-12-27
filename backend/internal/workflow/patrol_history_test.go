package workflow

import (
	"fmt"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestHistoricalPreviewHasNoSideEffects(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "升级前日报", true)
	now := patrolNow
	first := now.AddDate(0, 0, -1)
	require.NoError(t, db.Model(&wf).Update("created_at", now.AddDate(0, 0, -60)).Error)
	require.NoError(t, (patrolState{LastCheck: now, LastSuccess: now, Baseline: first}).save(db))
	slot := first.Add(-15 * time.Minute)
	j := patrolJob(t, db, wf.ID, "cron-catchup", now, models.JobStatusCompleted, time.Minute)
	require.NoError(t, db.Model(&j).Update("planned_at", slot.UTC()).Error)
	rep := models.Report{JobID: j.ID, GeneratedAt: now, TimeRangeStart: first.AddDate(0, 0, -4), TimeRangeEnd: now}
	require.NoError(t, db.Create(&rep).Error)
	var before, after int
	require.NoError(t, db.Raw("SELECT total_changes()").Scan(&before).Error)
	history, err := ReadCycleHistory(db, wf.ID, time.Time{}, time.Time{}, now.Add(time.Second), true)
	require.NoError(t, err)
	require.Len(t, history.Items, 30)
	require.True(t, history.End.Equal(first))
	require.Equal(t, "caught_up", history.Items[29].Status)
	require.Equal(t, rep.ID, history.Items[29].ReportID)
	require.True(t, history.Items[29].From.Equal(rep.TimeRangeStart))
	require.Equal(t, "missing", history.Items[28].Status)
	require.NoError(t, db.Raw("SELECT total_changes()").Scan(&after).Error)
	require.Equal(t, before, after)
	var state patrolState
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		old, err := readPatrolState(tx)
		if err != nil {
			return err
		}
		legacy := patrolState{LastSuccess: old.LastSuccess, LastCheck: old.LastCheck, Day: old.Day}
		return legacy.save(tx)
	}))
	_, err = RunScheduledPatrol(t.Context(), db, now.AddDate(0, 0, 1))
	require.NoError(t, err)
	state, err = readPatrolState(db)
	require.NoError(t, err)
	require.True(t, state.Baseline.Equal(now))
	require.True(t, state.LastCheck.Equal(now.AddDate(0, 0, 1)))
}

func TestPatrolThirtyAndNinetyDayBacklog(t *testing.T) {
	for _, days := range []int{30, 90} {
		t.Run(fmt.Sprint(days), func(t *testing.T) {
			db := newPatrolDB(t)
			wf := patrolWorkflow(t, db, "每小时核对", true)
			now := patrolNow
			start := now.AddDate(0, 0, -days)
			require.NoError(t, db.Model(&wf).Updates(map[string]any{"created_at": start.Add(-time.Hour), "schedule": "0 0 * * * *"}).Error)
			require.NoError(t, (patrolState{LastCheck: start, LastSuccess: start.Add(time.Minute)}).save(db))
			r, err := RunScheduledPatrol(t.Context(), db, now)
			require.NoError(t, err)
			require.Equal(t, days*24, r.ByKind[models.PatrolKindMissedRun])
			var cursor time.Time
			prev := start
			seen := 0
			for {
				page, err := ReadCycleHistory(db, wf.ID, cursor, now, now.Add(time.Minute), false)
				require.NoError(t, err)
				for _, slot := range page.Items {
					require.True(t, slot.At.After(prev))
					prev = slot.At
					seen++
				}
				if page.Next == nil {
					break
				}
				require.True(t, page.Next.After(cursor))
				cursor = *page.Next
			}
			require.Equal(t, days*24, seen)
			var open int64
			require.NoError(t, db.Model(&models.WorkflowPatrolFinding{}).Where("kind=?", models.PatrolKindMissedRun).Count(&open).Error)
			require.EqualValues(t, seen, open)
		})
	}
}

func TestPatrolEpochUnknownAndDST(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "夏令时", true)
	zone, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	for _, tc := range []struct {
		date time.Time
		want int
	}{
		{time.Date(2026, 3, 8, 0, 0, 0, 0, zone), 23},
		{time.Date(2026, 11, 1, 0, 0, 0, 0, zone), 25},
	} {
		list := []scheduleEpoch{{From: tc.date, Zone: zone.String(), Rule: "0 0 * * * *", Enabled: true}}
		page, err := cycleBatch(db, &wf, list, tc.date, tc.date.AddDate(0, 0, 1), tc.date.AddDate(0, 0, 2))
		require.NoError(t, err)
		require.Len(t, page.Items, min(tc.want, 24))
		if tc.want == 25 {
			next, err := cycleBatch(db, &wf, list, page.Until, tc.date.AddDate(0, 0, 1), tc.date.AddDate(0, 0, 2))
			require.NoError(t, err)
			require.Len(t, next.Items, 1)
			require.False(t, page.Items[0].At.Equal(page.Items[1].At))
		}
	}
	boundary := patrolNow.Add(-time.Hour)
	require.NoError(t, db.Model(&wf).Update("schedule_since", boundary).Error)
	require.NoError(t, (patrolState{LastCheck: patrolNow, LastSuccess: patrolNow, Baseline: patrolNow}).save(db))
	history, err := ReadCycleHistory(db, wf.ID, time.Time{}, time.Time{}, patrolNow.Add(time.Minute), true)
	require.NoError(t, err)
	require.NotEmpty(t, history.Items)
	require.Equal(t, "unknown", history.Items[0].Status)
	require.False(t, history.Items[0].Missed)
}

func TestPatrolEvidenceAcrossPageAndLegacyCutoff(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "密集", true)
	start := patrolNow.Truncate(time.Hour)
	rule := []scheduleEpoch{{Rule: "0 * * * * *", From: start, Zone: "UTC", Enabled: true}}
	end := start.Add(65 * time.Minute)
	patrolJob(t, db, wf.ID, "cron", end.Add(time.Second), models.JobStatusCompleted, time.Second)
	page, err := cycleBatch(db, &wf, rule, start, end, end.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, page.Items, 64)
	require.Equal(t, "missing", page.Items[63].Status)
	last, err := cycleBatch(db, &wf, rule, page.Until, end, end.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, last.Items, 1)
	require.Equal(t, "scheduled", last.Items[0].Status)
}

func TestHistoryDowngradeCannotSkipOldPeriods(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "往返升级", true)
	first := patrolNow.AddDate(0, 0, -4)
	_, err := RunScheduledPatrol(t.Context(), db, first)
	require.NoError(t, err)
	state, err := readPatrolState(db)
	require.NoError(t, err)
	// v1 can still read the familiar fields and ignores the additive checkpoint.
	legacyTime := first.AddDate(0, 0, 3)
	old := patrolState{LastCheck: legacyTime, LastSuccess: legacyTime, Day: patrolDay(legacyTime)}
	require.NoError(t, old.save(db))
	legacySlot := legacyTime.Add(-15 * time.Minute).UTC()
	oldFinding := patrolFinding{WorkflowID: wf.ID, Kind: models.PatrolKindMissedRun, CycleKey: legacySlot.Format(time.RFC3339)}
	_, err = reopenOrCreateFinding(db, oldFinding, legacyTime)
	require.NoError(t, err)
	before, err := readPatrolState(db)
	require.NoError(t, err)
	require.True(t, before.LastCheck.Equal(first))
	require.True(t, before.Baseline.Equal(state.Baseline))
	result, err := RunScheduledPatrol(t.Context(), db, legacyTime.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, 3, result.ByKind[models.PatrolKindMissedRun])
	var periods []models.WorkflowPatrolFinding
	require.NoError(t, db.Where("workflow_id=? AND kind=?", wf.ID, models.PatrolKindMissedRun).Find(&periods).Error)
	require.Len(t, periods, 4)
	for _, slot := range periods {
		require.Equal(t, 1, slot.Occurrences)
	}
}

func TestPatrolHistoryBoundedAndStableDuringResume(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "长历史", true)
	start := patrolNow.AddDate(0, 0, -6)
	require.NoError(t, db.Model(&wf).Update("schedule", "0 0 * * * *").Error)
	past := patrolNow.Add(-time.Hour)
	require.NoError(t, (patrolState{Baseline: start, LastSuccess: past, LastCheck: past, Pending: patrolNow, From: past}).save(db))
	page, err := ReadCycleHistory(db, wf.ID, start, patrolNow, patrolNow, false)
	require.NoError(t, err)
	require.True(t, page.Start.Equal(start))
	require.Len(t, page.Items, 64)
	require.NotNil(t, page.Next)
	require.False(t, page.Items[0].Provisional)
}

func TestPatrolRejectsSkippedCheckpoint(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "跳过区间", true)
	start := patrolNow.AddDate(0, 0, -3)
	require.NoError(t, (patrolState{Baseline: start, LastSuccess: start, LastCheck: start, Pending: patrolNow, From: start.AddDate(0, 0, 2), Cursor: patrolCursor{wf.ID, patrolNow}}).save(db))
	_, err := RunScheduledPatrol(t.Context(), db, patrolNow)
	require.Error(t, err)
}
