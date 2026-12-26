package workflow

import (
	"fmt"
	"gorm.io/gorm"
	"magicpodcast/internal/models"
	"time"
)

// ReviewEvidence contains only identifiers, conclusions and display-safe evidence.
// Preview never queues work, generates a report or opens a network connection.
type ReviewEvidence struct {
	Action           string `json:"action"`
	Evidence         string `json:"evidence"`
	State            string `json:"state"`
	IncludedReportID uint   `json:"included_report_id,omitempty"`
	Releasable       bool   `json:"releasable"`
}

func PreviewFinding(db *gorm.DB, r models.WorkflowPatrolFinding, now time.Time) (ReviewEvidence, error) {
	var plan ReviewEvidence
	switch r.Kind {
	case models.PatrolKindSlowRun:
		recovered, err := patrolResolved(db, r)
		if err != nil {
			return plan, err
		}
		if recovered {
			return ReviewEvidence{Action: "转入性能历史", State: "performance", Evidence: "已有连续两轮按时完成并生成报告", Releasable: true}, nil
		}
		return ReviewEvidence{Action: "保留性能记录，核实相邻任务", State: "performance", Evidence: "需核对后续两轮耗时及报告"}, nil
	case models.PatrolKindFeedFailed:
		id, job, ok := gapIdentity(r.ObjectKey)
		if !ok || !db.Migrator().HasTable(&models.FeedGap{}) {
			break
		}
		var gap models.FeedGap
		if err := db.Where("job_id=? AND podcast_id=? AND workflow_id=?", job, id, r.WorkflowID).Limit(1).Find(&gap).Error; err != nil {
			return plan, err
		}
		if gap.JobID == 0 {
			return ReviewEvidence{Action: "核实原任务及订阅后登记", State: models.GapUnknown, Evidence: "缺少原报告区间的核对记录"}, nil
		}
		if gap.LeaseUntil != nil && gap.LeaseUntil.After(now) {
			return ReviewEvidence{Action: "等待本次复查", State: gap.State, Evidence: "后台正在核对原范围"}, nil
		}
		if err := EvaluateGap(db, &gap, now); err != nil {
			return plan, err
		}
		plan = ReviewEvidence{Action: "保留原记录，等待核对", Evidence: gap.Evidence, State: gap.State, IncludedReportID: gap.IncludedReportID, Releasable: GapComplete(gap)}
		switch {
		case plan.Releasable:
			plan.Action = "可归档"
		case gap.State == models.GapManual:
			plan.Action = "需人工核实"
		case gap.DueAt != nil:
			plan.Action = "按原时间继续复查"
		}
		return plan, nil
	}
	return ReviewEvidence{Action: "保留供人工核查", State: models.GapUnknown, Evidence: "无可用于自动处置的证据"}, nil
}

// applyReviewedFinding is shared by the isolated replay and guarded maintenance.
// Re-read the observation and its evidence in the same short write transaction.
// A changed suggestion must go through preview again.
func applyReviewedFinding(tx *gorm.DB, before models.WorkflowPatrolFinding, expected ReviewEvidence, now time.Time) (bool, error) {
	if !expected.Releasable || before.Status != models.PatrolStatusOpen {
		return false, nil
	}

	var current models.WorkflowPatrolFinding
	if err := tx.Where("id=? AND status=? AND kind=? AND workflow_id=? AND object_key=? AND cycle_key=? AND occurrences=? AND last_seen_at=?", before.ID, models.PatrolStatusOpen, before.Kind, before.WorkflowID, before.ObjectKey, before.CycleKey, before.Occurrences, before.LastSeenAt).Limit(1).Find(&current).Error; err != nil {
		return false, err
	}
	if current.ID == 0 {
		return false, nil
	}
	plan, err := PreviewFinding(tx, current, now)
	if err != nil || plan != expected {
		return false, err
	}
	return archiveFinding(tx, current, now, fmt.Sprintf("已核实恢复，%s", plan.Evidence))
}
