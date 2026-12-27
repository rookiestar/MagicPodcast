package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"magicpodcast/internal/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const slotGrace = 5 * time.Minute

// An epoch starts just after From and includes its last scheduled instant.
// The schedule log and patrol cursor use additive keys in the existing sync store.
type scheduleEpoch struct {
	RuleFrom time.Time `json:",omitempty"`
	From     time.Time
	Rule     string
	Zone     string
	Enabled  bool
}

func scheduleKey(id uint) string { return fmt.Sprintf("workflow.patrol.schedule.v1.%d", id) }

func readConfig(db *gorm.DB, key string, dest any) (bool, error) {
	var row models.SyncConfig
	q := db.Where("config_key=?", key).Limit(1).Find(&row)
	if q.Error != nil || q.RowsAffected == 0 {
		return false, q.Error
	}
	return true, json.Unmarshal([]byte(row.ConfigValue), dest)
}

func saveConfig(db *gorm.DB, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	row := models.SyncConfig{ConfigKey: key, ConfigValue: string(b)}
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "config_key"}}, DoUpdates: clause.AssignmentColumns([]string{"config_value", "updated_at"})}).Create(&row).Error
}

// Local.String() can literally be "Local". Record the zone identifier
// instead, so reading an old schedule survives a host time-zone change.
func scheduleZone() string {
	zone := strings.TrimPrefix(os.Getenv("TZ"), ":")
	if zone == "" && time.Local.String() == "Local" {
		if path, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
			zone = path
		}
	}
	if _, suffix, found := strings.Cut(zone, "/zoneinfo/"); found {
		zone = suffix
	}
	if time.Local.String() == "Local" && zone != "" {
		if _, err := time.LoadLocation(zone); err == nil {
			return zone
		}
	}
	return time.Local.String()
}

func currentEpoch(w *models.Workflow) scheduleEpoch {
	from := w.CreatedAt
	if w.ScheduleSince != nil && w.ScheduleSince.After(from) {
		from = *w.ScheduleSince
	}
	return scheduleEpoch{From: from.UTC(), Rule: w.Schedule, Zone: scheduleZone(), Enabled: w.IsEnabled}
}

func epochs(db *gorm.DB, w *models.Workflow) ([]scheduleEpoch, error) {
	return scheduleHistory(db, w, time.Time{}, time.Time{})
}

// A changed host zone is observable only at startup or a check. Keep confirmed
// local dates, leave the unobserved transition uncertain, and start a new epoch.
// Pure history reads must never manufacture a durable transition.
func scheduleHistory(db *gorm.DB, w *models.Workflow, checked, observed time.Time) ([]scheduleEpoch, error) {
	var list []scheduleEpoch
	_, err := readConfig(db, scheduleKey(w.ID), &list)
	if err != nil {
		return nil, err
	}
	now := currentEpoch(w)
	if len(list) == 0 {
		list = []scheduleEpoch{now}
		if !observed.IsZero() {
			err = saveConfig(db, scheduleKey(w.ID), list)
		}
		return list, err
	}
	for i := 1; i < len(list); i++ {
		if !list[i].From.After(list[i-1].From) {
			return nil, errors.New("排期历史时间冲突")
		}
	}
	last := list[len(list)-1]
	ruleFrom := last.RuleFrom
	if ruleFrom.IsZero() {
		ruleFrom = last.From
	}
	if last.Rule != now.Rule || last.Enabled != now.Enabled || !ruleFrom.Equal(now.From) {
		// Keep the provable intervals even when a downgraded writer changed the
		// current rule. The period between edits is explicitly unknown.
		if len(list) > 1 && last.From.Before(now.From) {
			list[len(list)-1].Zone = ""
			return append(list, now), nil
		}
		// A downgraded writer may have skipped changes. Never extend an obsolete rule.
		return []scheduleEpoch{now}, nil
	}
	if last.Zone != now.Zone {
		boundary := maxTime(last.From, checked)
		if boundary.After(last.From) {
			uncertain := last
			uncertain.RuleFrom = ruleFrom
			uncertain.From = boundary
			list = append(list, uncertain)
		}
		list[len(list)-1].Zone = ""
		if !observed.IsZero() && !observed.Before(boundary) {
			now.RuleFrom = ruleFrom
			now.From = observed.UTC()
			if observed.Equal(boundary) {
				list[len(list)-1] = now
			} else {
				list = append(list, now)
			}
			err = saveConfig(db, scheduleKey(w.ID), list)
		}
	}
	return list, err
}

// RecordScheduleChange is part of the same transaction as the workflow edit.
func RecordScheduleChange(tx *gorm.DB, old, next *models.Workflow) error {
	if old != nil && old.Schedule == next.Schedule && old.IsEnabled == next.IsEnabled {
		return nil
	}

	var list []scheduleEpoch
	if old != nil {
		var err error
		list, err = epochs(tx, old)
		if err != nil {
			return err
		}
	}
	if len(list) > 0 && !currentEpoch(next).From.After(list[len(list)-1].From) {
		return errors.New("排期变更时间冲突，请重新读取工作流")
	}
	return saveConfig(tx, scheduleKey(next.ID), append(list, currentEpoch(next)))
}

type cycleRow struct {
	Related         []uint     `json:"related_jobs,omitempty"`
	PendingRecovery bool       `json:"queued,omitempty"`
	Provisional     bool       `json:"provisional,omitempty"`
	Action          string     `json:"action,omitempty"`
	Archived        bool       `json:"archived,omitempty"`
	At              time.Time  `json:"at"`
	Status          string     `json:"status"`
	JobID           uint       `json:"job_id,omitempty"`
	Started         *time.Time `json:"started,omitempty"`
	ReportID        uint       `json:"report_id,omitempty"`
	From            *time.Time `json:"from,omitempty"`
	Until           *time.Time `json:"until,omitempty"`
	Reason          string     `json:"reason,omitempty"`
	Missed          bool       `json:"missed"`
}

type cyclePage struct {
	Items    []cycleRow      `json:"items"`
	Until    time.Time       `json:"until"`
	Findings []patrolFinding `json:"-"`
}

func (e scheduleEpoch) location() (*time.Location, error) {
	if e.Zone == "" {
		return nil, errors.New("时区缺失")
	}
	if e.Zone == time.Local.String() {
		return time.Local, nil
	}
	return time.LoadLocation(e.Zone)
}

// Each query reads at most one day, 64 planned instants and a single lookahead
// for legacy jobs. PlannedAt can predate the creation of a catch-up by months.
func cycleBatch(db *gorm.DB, w *models.Workflow, list []scheduleEpoch, start, end, now time.Time) (cyclePage, error) {
	page := cyclePage{Until: minTime(start.Add(24*time.Hour), end)}
	if len(list) == 0 {
		return page, errors.New("缺少排期基线")
	}
	if start.Before(list[0].From) {
		page.Until = minTime(end, list[0].From)
		if page.Until.After(w.CreatedAt) {
			page.Items = append(page.Items, cycleRow{At: page.Until, From: &start, Status: "unknown", Reason: "此前排期缺失，无法确定期数"})
		}
		return page, nil
	}
	epoch := list[0]
	var change time.Time
	for _, next := range list[1:] {
		if next.From.After(start) {
			change = next.From
			page.Until = minTime(page.Until, change)
			break
		}
		epoch = next
	}
	if !epoch.Enabled || (epoch.Zone != "" && epoch.Rule == "") {
		page.Until = end
		if !change.IsZero() {
			page.Until = minTime(end, change)
		}
		return page, nil
	}
	zone, err := epoch.location()
	sched, parseErr := parseWorkflowSchedule(epoch.Rule)
	if err != nil || parseErr != nil {
		page.Items = append(page.Items, cycleRow{At: page.Until, From: &start, Status: "unknown", Reason: "排期或时区无法核实"})
		return page, nil
	}
	var slots []time.Time
	for t := sched.Next(start.In(zone)); !t.IsZero() && !t.After(page.Until); t = sched.Next(t) {
		slots = append(slots, t.UTC())
		if len(slots) == patrolPageSize {
			page.Until = t.UTC()
			break
		}
	}
	if len(slots) == 0 {
		return page, nil
	}
	cutoff := sched.Next(slots[len(slots)-1].In(zone))
	until := slots[len(slots)-1].Add(patrolSlotTolerance)
	if !cutoff.IsZero() {
		until = minTime(until, cutoff)
	}
	if !change.IsZero() {
		until = minTime(until, change)
	}
	jobs, err := patrolPages[models.Job](db.Select("id,workflow_id,planned_at,start_time,status,triggered_by,error_count").Where("workflow_id=? AND triggered_by IN ?", w.ID, []string{"cron", "cron-catchup", "manual"}).
		Where("(julianday(planned_at) BETWEEN julianday(?) AND julianday(?)) OR (planned_at IS NULL AND julianday(start_time) BETWEEN julianday(?) AND julianday(?))", slots[0], slots[len(slots)-1], slots[0], until), func(j models.Job) uint { return j.ID })
	if err != nil {
		return page, err
	}
	groups := make(map[int][]models.Job)
	manuals := make(map[int]int)
	for _, j := range jobs {
		if j.PlannedAt == nil && j.StartTime != nil && (!cutoff.IsZero() && !j.StartTime.Before(cutoff) || j.StartTime.After(until)) {
			continue
		}
		idx := matchPlannedSlot(j, slots)
		if idx < 0 {
			continue
		}
		if j.TriggeredBy == "manual" {
			manuals[idx]++
			continue
		}
		groups[idx] = append(groups[idx], j)
	}
	for i, slot := range slots {
		row := cycleRow{At: slot}
		set := groups[i]
		switch {
		case len(set) == 0 && now.Before(slot.Add(slotGrace)):
			row.Status = "waiting"
		case len(set) == 0:
			row.Status = "missing"
			row.Missed = true
			row.Reason = fmt.Sprintf("计划时刻 %s 未启动（手动 %d 次不抵扣）", slot.In(zone).Format("2006-01-02 15:04"), manuals[i])
			page.Findings = append(page.Findings, patrolFinding{WorkflowID: w.ID, CycleKey: slot.Format(time.RFC3339), Kind: models.PatrolKindMissedRun, Impact: "该期没有定时执行记录", Reason: row.Reason})
		case len(set) > 1:
			row.Status = "duplicate"
			onlyRecovery := true
			for _, j := range set {
				row.Related = append(row.Related, j.ID)
				onlyRecovery = onlyRecovery && j.TriggeredBy == "cron-catchup"
			}
			row.Missed = onlyRecovery
			row.Reason = fmt.Sprintf("同一期有 %d 次定时或补跑记录", len(set))
			page.Findings = append(page.Findings, patrolFinding{WorkflowID: w.ID, CycleKey: slot.Format(time.RFC3339), Kind: models.PatrolKindDuplicateRun, Impact: row.Reason, Reason: "多个任务对应同一计划时间"})
		default:
			j := set[0]
			row.JobID = j.ID
			row.Started = j.StartTime
			row.Missed = j.TriggeredBy == "cron-catchup"
			switch {
			case models.IsActiveJobStatus(j.Status):
				row.Status = "running"
			case j.Status != models.JobStatusCompleted:
				row.Status = "failed"
				row.Reason = cycleFailure(j)
				if row.Missed {
					page.Findings = append(page.Findings, failedRecoveryFinding(j, slot))
				}
			case row.Missed:
				row.Status = "caught_up"
			default:
				row.Status = "scheduled"
			}
		}
		page.Items = append(page.Items, row)
	}
	return page, nil
}

func cycleFailure(j models.Job) string {
	if j.Status == models.JobStatusCancelled {
		return "任务已取消或因重启中断，请核对执行记录"
	}
	label := "执行失败"
	if j.Status == models.JobStatusPartial {
		label = "部分完成"
	}
	if j.ErrorCount > 0 {
		return fmt.Sprintf("%s，%d 个节目处理失败，详见任务日志", label, j.ErrorCount)
	}
	return label + "，请核对任务日志和报告生成记录"
}

func failedRecoveryFinding(j models.Job, slot time.Time) patrolFinding {
	return patrolFinding{WorkflowID: j.WorkflowID, CycleKey: slot.UTC().Format(time.RFC3339), Kind: models.PatrolKindMissedRun, Impact: "该期未按计划启动，补跑后仍有缺口", Reason: fmt.Sprintf("补跑任务 #%d %s", j.ID, cycleFailure(j))}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

type patrolCursor struct {
	Workflow uint
	Through  time.Time
}

var errContinuePatrol = errors.New("巡检已保存进度，等待继续")

func (run *patrolRun) checkCycles(db *gorm.DB, state *patrolState, now time.Time, summary *PatrolRunSummary) error {
	workflows, loadErr := patrolPages[models.Workflow](db.Unscoped().Select("id,created_at,deleted_at,schedule,schedule_since,is_enabled"), func(row models.Workflow) uint { return row.ID })
	if loadErr != nil {
		return loadErr
	}
	for i := range workflows {
		wf := &workflows[i]
		if wf.ID < state.Cursor.Workflow {
			continue
		}
		start := state.From
		if wf.ID == state.Cursor.Workflow {
			start = state.Cursor.Through
		}
		var list []scheduleEpoch
		err := db.Transaction(func(tx *gorm.DB) error {
			current, err := patrolVersion(tx)
			if err != nil {
				return err
			}
			if current != run.version {
				return errPatrolChanged
			}
			list, err = scheduleHistory(tx, wf, state.LastCheck, now)
			return err
		})
		if err != nil {
			return err
		}
		start = maxTime(start, wf.CreatedAt)
		if wf.DeletedAt.Valid && !wf.DeletedAt.Time.After(start) {
			continue
		}
		stop := run.check
		if wf.DeletedAt.Valid {
			stop = minTime(stop, wf.DeletedAt.Time)
		}
		for start.Before(stop) {
			if !PatrolReady() {
				return context.Canceled
			}
			if deadline, ok := db.Statement.Context.Deadline(); ok && time.Until(deadline) < 3*time.Second && db.Statement.Context.Err() == nil && time.Since(run.started) > time.Second {
				return errContinuePatrol
			}
			if run.stage != "cycles" || run.workflowID != wf.ID {
				run.phase("cycles", wf.ID)
			}
			before, err := patrolVersion(db)
			if err != nil {
				return err
			}
			if before != run.version {
				return errPatrolChanged
			}
			page, e := cycleBatch(db, wf, list, start, stop, now)
			if e != nil {
				return e
			}
			if !page.Until.After(start) {
				return errors.New("巡检区间未前进")
			}
			next := *state
			for _, row := range page.Items {
				if row.Status == "unknown" {
					next.UnknownSchedule = true
				}
				if row.Status == "waiting" && (next.Recheck.IsZero() || row.At.Before(next.Recheck)) {
					next.Recheck = row.At
				}
			}
			next.Cursor = patrolCursor{wf.ID, page.Until}
			e = run.batch(db, func(conn *gorm.DB) error {
				return conn.Transaction(func(tx *gorm.DB) error {
					version, err := patrolVersion(tx)
					if err != nil {
						return err
					}
					if version != run.version {
						return errPatrolChanged
					}
					if !PatrolReady() {
						return context.Canceled
					}
					if err := writeCycleFindings(tx, wf.ID, page.Findings, run.check, state.LegacyChecked); err != nil {
						return err
					}
					if err := tx.Statement.Context.Err(); err != nil {
						return err
					}
					if !PatrolReady() {
						return context.Canceled
					}
					if err := next.save(tx); err != nil {
						return err
					}
					run.version, err = patrolVersion(tx)
					return err
				})
			})
			if e != nil {
				return e
			}
			for _, finding := range page.Findings {
				summary.ByKind[finding.Kind]++
				summary.Detected++
			}
			*state = next
			start = page.Until
		}
	}
	return nil
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Save only new anomalies or recurring open ones. Previously reviewed rows
// belong to the operator. Job evidence is the source for completed periods.
func writeCycleFindings(tx *gorm.DB, id uint, findings []patrolFinding, check, legacyCheck time.Time) error {
	if len(findings) == 0 {
		return nil
	}
	keys := make([]string, 0, len(findings))
	for _, f := range findings {
		keys = append(keys, f.CycleKey)
	}
	var prior []models.WorkflowPatrolFinding
	if err := tx.Where("workflow_id=? AND cycle_key IN ? AND kind IN ? AND object_key=''", id, keys, []string{models.PatrolKindMissedRun, models.PatrolKindDuplicateRun}).Find(&prior).Error; err != nil {
		return err
	}
	index := make(map[string]models.WorkflowPatrolFinding, len(prior))
	for _, row := range prior {
		index[row.CycleKey+"|"+row.Kind] = row
	}
	var fresh []models.WorkflowPatrolFinding
	for _, f := range findings {
		old, ok := index[f.CycleKey+"|"+f.Kind]
		if !ok {
			fresh = append(fresh, newPatrolFinding(f, check))
			continue
		}
		if old.Status == models.PatrolStatusOpen && !old.LastSeenAt.Equal(check) && !old.LastSeenAt.Equal(legacyCheck) {
			if _, err := updateRecurringFinding(tx, old, f, check); err != nil {
				return err
			}
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	return tx.CreateInBatches(fresh, 8).Error
}
