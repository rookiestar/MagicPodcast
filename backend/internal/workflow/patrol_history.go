package workflow

import (
	"errors"
	"time"

	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

// The drill-down is derived from the same immutable schedule epochs and planned
// job keys. It may expose late evidence, but cannot advance the patrol cursor.
type CycleHistory struct {
	CursorWorkflow uint            `json:"cursor_workflow"`
	Workflows      []cycleWorkflow `json:"workflows"`
	WorkflowID     uint            `json:"workflow_id"`
	Start          time.Time       `json:"start"`
	End            time.Time       `json:"end"`
	Checked        time.Time       `json:"checked"`
	Cursor         time.Time       `json:"cursor"`
	InProgress     bool            `json:"in_progress"`
	Warning        string          `json:"warning"`
	Items          []cycleRow      `json:"items"`
	Next           *time.Time      `json:"next,omitempty"`
}

var ErrCycleRange = errors.New("请选择有效的工作流和核对日期")

func ReadCycleHistory(db *gorm.DB, id uint, from, to, now time.Time, preview bool) (CycleHistory, error) {
	out := CycleHistory{Items: []cycleRow{}, Workflows: []cycleWorkflow{}}
	state, err := readPatrolState(db)
	if err != nil {
		return out, err
	}
	out.Checked = state.LastCheck
	out.InProgress = !state.Pending.IsZero()
	out.Warning = state.Warning
	if state.UnknownSchedule {
		if out.Warning != "" {
			out.Warning += " · "
		}
		out.Warning += "部分时段排期证据不足，请在逐期核对中确认"
	}
	if state.validate(now) != nil {
		out.Warning = "巡检时间异常，请核实后再继续"
		return out, nil
	}
	out.Start, out.End = state.Baseline, state.LastCheck
	if out.Start.IsZero() {
		if out.End.IsZero() {
			out.End = state.LastSuccess
		}
		out.Start = out.End.Add(-PatrolWindow)
		out.Warning = "旧版记录只核对过最近一天，较早区间请打开升级前预览"
	}
	if out.InProgress {
		if state.Baseline.IsZero() {
			out.Start = state.From
		}
		if out.Start.IsZero() {
			out.Start = state.Pending.Add(-PatrolWindow)
		}
		out.End = state.Pending
		out.Cursor = state.Cursor.Through
		out.CursorWorkflow = state.Cursor.Workflow
	}
	if preview {
		out.InProgress = false
		out.End = state.Baseline
		if out.End.IsZero() {
			out.End = state.LastCheck
			if out.End.IsZero() && !state.LastSuccess.IsZero() {
				out.End = state.LastSuccess.Add(-PatrolWindow)
			}
		}
		if out.End.IsZero() {
			out.End = now
		}
		out.Start = out.End.In(time.Local).AddDate(0, 0, -30)
		out.Warning = "只读预览 · 排期缺失的时段无法推算期数。"
	} else if out.End.IsZero() {
		out.Warning = "尚无成功核对记录"
		return out, nil
	}
	if !from.IsZero() {
		out.Start = maxTime(out.Start, from)
	}
	if !to.IsZero() {
		out.End = minTime(out.End, to)
	}
	if out.End.Before(out.Start) {
		out.Warning = "所选日期不在此次核对范围内"
		out.Start = out.End
	}
	var workflows []models.Workflow
	if err = db.Unscoped().Select("id,name,created_at,deleted_at,schedule,schedule_since,is_enabled").Order("id").Find(&workflows).Error; err != nil {
		return out, err
	}
	for _, wf := range workflows {
		name := wf.Name
		if wf.DeletedAt.Valid {
			name += "（已删除）"
		} else if !wf.IsEnabled {
			name += "（已停用）"
		}
		out.Workflows = append(out.Workflows, cycleWorkflow{wf.ID, name})
	}
	if len(out.Workflows) == 0 {
		out.Warning = "暂无可核对的工作流"

		return out, nil
	}
	if id == 0 {
		id = out.Workflows[0].ID
	}
	out.WorkflowID = id
	for i := range workflows {
		wf := &workflows[i]
		if wf.ID != id {
			continue
		}
		list, err := scheduleHistory(db, wf, state.LastCheck, time.Time{})
		if err != nil {
			return out, err
		}
		start := maxTime(out.Start, wf.CreatedAt)
		if !preview && out.InProgress {
			if wf.ID < state.Cursor.Workflow {
				out.Cursor = out.End
			}
			if wf.ID > state.Cursor.Workflow {
				out.Cursor = state.From
			}
		}
		end := out.End
		if wf.DeletedAt.Valid {
			end = minTime(end, wf.DeletedAt.Time)
		}
		for pages := 0; start.Before(end); pages++ {
			if pages >= 30 || len(out.Items) >= patrolPageSize {
				out.Next = &start
				break
			}
			batch, err := cycleBatch(db, wf, list, start, end, now)
			if err != nil {
				return out, err
			}
			if !batch.Until.After(start) {
				return out, ErrCycleRange
			}
			if remaining := patrolPageSize - len(out.Items); len(batch.Items) > remaining {
				out.Items = append(out.Items, batch.Items[:remaining]...)
				last := out.Items[len(out.Items)-1].At
				out.Next = &last
				break
			}
			out.Items = append(out.Items, batch.Items...)
			start = batch.Until
		}
		if !preview && out.InProgress {
			for k := range out.Items {
				row := &out.Items[k]
				if row.At.After(out.Cursor) {
					row.Provisional = true
				}
			}
		}
		// Never reserve an allowance from either read-only view.
		if !preview {
			var recovery Recovery
			ok, e := readConfig(db, recoveryKey(id), &recovery)
			if e != nil {
				return out, e
			}
			if ok && !wf.DeletedAt.Valid {
				for i := range out.Items {
					row := &out.Items[i]
					if row.At.Equal(recovery.First) && row.JobID == 0 && row.Status == "missing" {
						switch {
						case recovery.JobID != 0:
							row.Reason += " · 已有执行登记，但任务证据缺失，请核实。"
						case !recovery.validFor(wf):
							row.Reason += " · 原补跑计划已失效，请核实排期。"
						case recovery.Paused:
							row.Reason += " · 多次未能启动，自动补跑已暂停。"
						default:
							row.PendingRecovery = true
							row.Reason += " · 已排队，等待补跑。"
						}
					}
				}
			}
		}
		if err = addCycleDetails(db, id, out.Items); err != nil {
			return out, err
		}
		return out, nil
	}
	return out, ErrCycleRange
}

func addCycleDetails(db *gorm.DB, id uint, rows []cycleRow) error {
	var ids []uint
	var keys []string
	for _, item := range rows {
		if item.JobID > 0 {
			ids = append(ids, item.JobID)
		}
		keys = append(keys, item.At.UTC().Format(time.RFC3339))
	}
	if len(keys) == 0 {
		return nil
	}
	var reports []models.Report
	if len(ids) > 0 {
		if err := db.Select("id,job_id,time_range_start,time_range_end").Where("job_id IN ?", ids).Find(&reports).Error; err != nil {
			return err
		}
	}
	var findings []models.WorkflowPatrolFinding
	if err := db.Select("cycle_key,kind,status,last_action").Where("workflow_id=? AND cycle_key IN ? AND kind IN ?", id, keys, []string{models.PatrolKindMissedRun, models.PatrolKindDuplicateRun}).Find(&findings).Error; err != nil {
		return err
	}
	for i := range rows {
		row := &rows[i]
		for j := range reports {
			rep := &reports[j]
			if row.JobID > 0 && rep.JobID == row.JobID {
				row.ReportID = rep.ID
				if !rep.TimeRangeStart.IsZero() && rep.TimeRangeEnd.After(rep.TimeRangeStart) {
					row.From = &rep.TimeRangeStart
					row.Until = &rep.TimeRangeEnd
				}
			}
		}
		for _, finding := range findings {
			if (row.Status == "duplicate") != (finding.Kind == models.PatrolKindDuplicateRun) {
				continue
			}
			if finding.CycleKey == row.At.UTC().Format(time.RFC3339) {
				row.Action = finding.LastAction
				row.Archived = finding.Status == models.PatrolStatusArchived
			}
		}
	}
	return nil
}

type cycleWorkflow struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}
