package workflow

import (
	"errors"
	"fmt"
	"time"

	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

// Recovery is owned by the scheduler. Reading patrol history never reserves work.
// Through is the inclusive recovery boundary, even if the process exits before
// the first attempt. Only the creation of a real job spends the allowance.
type Recovery struct {
	First   time.Time
	Through time.Time
	Zone    string
	Rule    string
	JobID   uint
	Paused  bool
}

func recoveryKey(id uint) string { return fmt.Sprintf("workflow.recovery.v1.%d", id) }

var ErrCatchupConsumed = errors.New("该恢复区间已有执行证据或排期已变更")

func (r Recovery) validFor(w *models.Workflow) bool {
	epoch := currentEpoch(w)
	if !w.IsEnabled || r.Rule != epoch.Rule || r.Zone != epoch.Zone || r.First.IsZero() || r.First.After(r.Through) || !r.First.After(epoch.From) {
		return false
	}
	sched, err := parseWorkflowSchedule(r.Rule)
	return err == nil && sched.Next(r.First.Add(-time.Second).In(time.Local)).Equal(r.First)
}

// FreezeRecovery never invents a missed slot from the current rule. NextRunAt
// is advanced only in the same transaction as a durable recovery decision.
func FreezeRecovery(db *gorm.DB, id uint, now time.Time) (Recovery, bool, error) {
	var group Recovery
	var pending bool
	err := db.Transaction(func(tx *gorm.DB) error {
		var wf models.Workflow
		if err := tx.First(&wf, id).Error; err != nil {
			return err
		}
		if !wf.IsEnabled || wf.Schedule == "" {
			return nil
		}
		state, err := readPatrolState(tx)
		if err != nil {
			return err
		}
		if state.LastCheck.After(now) {
			state.LastCheck = now
		}
		list, err := scheduleHistory(tx, &wf, state.LastCheck, now)
		if err != nil {
			return err
		}
		epoch := list[len(list)-1]
		_, err = readConfig(tx, recoveryKey(id), &group)
		if err != nil {
			return err
		}
		if group.JobID == 0 && group.validFor(&wf) && group.First.After(epoch.From) {
			group.JobID, err = recoveryEvidence(tx, &wf, group.First)
			if err != nil {
				return err
			}
			if group.JobID != 0 {
				if err = saveConfig(tx, recoveryKey(id), group); err != nil {
					return err
				}
			} else {
				if group.Paused {
					group.Paused = false
					if err = saveConfig(tx, recoveryKey(id), group); err != nil {
						return err
					}
				}
				pending = true
			}
		}
		if wf.NextRunAt != nil && !wf.NextRunAt.Before(now) {
			return nil
		}
		sched, err := parseWorkflowSchedule(wf.Schedule)
		if err != nil {
			return err
		}
		next := sched.Next(now.In(time.Local)).UTC()
		if next.IsZero() {
			return errors.New("无法确定后续执行时间")
		}
		if !pending && wf.NextRunAt != nil {
			first := wf.NextRunAt.UTC()
			if first.After(group.Through) && first.After(epoch.From) && sched.Next(first.Add(-time.Second).In(time.Local)).Equal(first) {
				// Search for the final due instant without enumerating a long outage.
				last, high := first, now.UTC()
				for high.Sub(last) >= time.Second {
					middle := last.Add(high.Sub(last) / 2)
					slot := sched.Next(middle.In(time.Local)).UTC()
					if slot.IsZero() || slot.After(now) {
						high = middle
					} else {
						last = slot
					}
				}
				group = Recovery{First: first, Through: last, Rule: wf.Schedule, Zone: epoch.Zone}
				group.JobID, err = recoveryEvidence(tx, &wf, first)
				if err != nil {
					return err
				}
				if err = saveConfig(tx, recoveryKey(id), group); err != nil {
					return err
				}
				pending = group.JobID == 0
			}
		}
		return tx.Model(&wf).Update("next_run_at", next).Error
	})
	return group, pending, err
}

// Pause an unclaimed slot when this startup exhausts its retry budget.
// Only a later stable restart may reactivate the same unspent allowance.
func PauseRecovery(db *gorm.DB, id uint, first time.Time) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var group Recovery
		found, err := readConfig(tx, recoveryKey(id), &group)
		if err != nil || !found || group.JobID != 0 || !first.Equal(group.First) {
			return err
		}
		group.Paused = true
		return saveConfig(tx, recoveryKey(id), group)
	})
}

func PendingRecovery(db *gorm.DB, id uint) (*models.Workflow, error) {
	var wf models.Workflow
	if err := db.First(&wf, id).Error; err != nil {
		return nil, err
	}
	var group Recovery
	if _, err := readConfig(db, recoveryKey(id), &group); err != nil {
		return nil, err
	}
	if group.Paused || group.JobID != 0 || !group.validFor(&wf) {
		return nil, nil
	}
	wf.NextRunAt = &group.First
	return &wf, nil
}

// Recheck the schedule, normal trigger and cross-workflow capacity inside the
// job claim. Interruption after commit is recoverable from JobID alone.
func claimCatchup(tx *gorm.DB, job *models.Job) error {
	if !PatrolReady() {
		return ErrCatchupConsumed
	}
	var group Recovery
	if _, err := readConfig(tx, recoveryKey(job.WorkflowID), &group); err != nil {
		return err
	}
	var wf models.Workflow
	if err := tx.First(&wf, job.WorkflowID).Error; err != nil {
		return err
	}
	if group.Paused || job.PlannedAt == nil || !group.First.Equal(*job.PlannedAt) || group.JobID != 0 || !group.validFor(&wf) {
		return ErrCatchupConsumed
	}
	existing, err := recoveryEvidence(tx, &wf, group.First)
	if err != nil {
		return err
	}
	if existing != 0 {
		// Return success to persist the veto. The caller translates an absent
		// newly created job into ErrCatchupConsumed after the transaction.
		group.JobID = existing
		return saveConfig(tx, recoveryKey(wf.ID), group)
	}
	// Defer near normal execution, including before its job row appears.
	if wf.NextRunAt != nil && !wf.NextRunAt.After(time.Now().Add(2*time.Second)) {
		return ErrWorkflowJobActive
	}
	var active int64
	if err := tx.Model(&models.Job{}).Where("status IN ? AND (workflow_id=? OR triggered_by=?)", models.ActiveJobStatuses, wf.ID, "cron-catchup").Count(&active).Error; err != nil {
		return err
	}
	if active > 0 {
		return ErrWorkflowJobActive
	}
	if err := tx.Create(job).Error; err != nil {
		return err
	}
	group.JobID = job.ID
	return saveConfig(tx, recoveryKey(wf.ID), group)
}

// Match by the immutable slot first. Legacy records without a planned time
// can veto recovery only when they belong to this rule and cannot be the
// following scheduled run. The evidence check never dispatches work.
func recoveryEvidence(tx *gorm.DB, w *models.Workflow, first time.Time) (uint, error) {
	sched, err := parseWorkflowSchedule(w.Schedule)
	if err != nil {
		return 0, err
	}
	end := minTime(first.Add(patrolSlotTolerance), sched.Next(first.In(time.Local)))
	var jobs []models.Job
	err = tx.Select("id,planned_at,start_time").Where("workflow_id=? AND triggered_by IN ?", w.ID, []string{"cron", "cron-catchup"}).
		Where("julianday(planned_at)=julianday(?) OR (planned_at IS NULL AND julianday(start_time) BETWEEN julianday(?) AND julianday(?))", first, first, end).Find(&jobs).Error
	if err != nil {
		return 0, err
	}
	for _, j := range jobs {
		if matchPlannedSlot(j, []time.Time{first}) == 0 && (j.PlannedAt != nil || j.StartTime.Before(sched.Next(first.In(time.Local)))) {
			return j.ID, nil
		}
	}
	return 0, nil
}

// A patrol and its catch-up can finish in either order. Apply terminal
// evidence only to the original slot and leave prior operator actions intact.
func reconcileRecovery(tx *gorm.DB, job *models.Job) error {
	if job.TriggeredBy != "cron-catchup" || job.PlannedAt == nil || models.IsActiveJobStatus(job.Status) {
		return nil
	}
	slot := job.PlannedAt.UTC()
	var row models.WorkflowPatrolFinding
	q := tx.Where("workflow_id=? AND cycle_key=? AND kind=? AND object_key=''", job.WorkflowID, slot.Format(time.RFC3339), models.PatrolKindMissedRun).Limit(1).Find(&row)
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 0 && row.Status != models.PatrolStatusOpen {
		return nil
	}
	if job.Status == models.JobStatusCompleted {
		if row.ID == 0 {
			return nil
		}
		_, err := archiveFinding(tx, row, time.Now().UTC(), fmt.Sprintf("补跑任务 #%d 已完成，自动归档", job.ID))
		return err
	}
	f := failedRecoveryFinding(*job, slot)
	if row.ID != 0 {
		return tx.Model(&row).Where("status=?", models.PatrolStatusOpen).Updates(map[string]any{"reason": f.Reason, "impact": f.Impact}).Error
	}
	// Never register a pre-upgrade period or a period not yet patrolled.
	state, err := readPatrolState(tx)
	if err != nil {
		return err
	}
	if state.Baseline.IsZero() || !slot.After(state.Baseline) {
		return nil
	}
	through := state.LastCheck
	if state.Cursor.Workflow > job.WorkflowID {
		through = state.Pending
	} else if state.Cursor.Workflow == job.WorkflowID {
		through = maxTime(through, state.Cursor.Through)
	}
	if slot.After(through) {
		return nil
	}
	return writeCycleFindings(tx, job.WorkflowID, []patrolFinding{f}, through, time.Time{})
}
