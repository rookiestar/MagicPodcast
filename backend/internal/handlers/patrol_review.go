package handlers

import (
	"fmt"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"magicpodcast/internal/models"
	"magicpodcast/internal/workflow"
	"sort"
	"strings"
	"time"
)

type reviewGroup struct {
	key      string
	category string
	rows     []gin.H
}

func patrolReview(db *gorm.DB, after string, limit int, preview bool) (gin.H, error) {
	check, finished, pending, err := workflow.PatrolProgress(db)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{"open": 0, "new": 0, "ongoing": 0, "recovering": 0, "manual": 0, "resolved": 0, "checking": 0, "performance": 0}
	groups := map[string]*reviewGroup{}
	failures := 0
	hasGaps := db.Migrator().HasTable(&models.FeedGap{})
	observations := map[uint]models.WorkflowPatrolFinding{}
	details := map[uint]models.FeedGap{}
	var last uint
	var maxID uint
	if err := db.Model(&models.WorkflowPatrolFinding{}).Select("COALESCE(MAX(id),0)").Scan(&maxID).Error; err != nil {
		return nil, err
	}
	if after != "" {
		maxSeen, cursor, ok := strings.Cut(after, ":")
		var mark uint
		if n, err := fmt.Sscanf(maxSeen, "%d", &mark); !ok || err != nil || n != 1 || mark == 0 || mark > maxID {
			return nil, fmt.Errorf("巡检列表已变化，请刷新")
		}
		maxID, after = mark, cursor
	}
	for {
		var rows []models.WorkflowPatrolFinding
		if err := db.Where("id>? AND id<=?", last, maxID).Order("id").Limit(100).Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}
		var jobs []uint
		reportKeys := []uint{}
		for _, r := range rows {
			if id, ok := objectKeyID(r.ObjectKey, "report:"); ok {
				reportKeys = append(reportKeys, id)
			}
		}
		for _, r := range rows {
			if _, part, ok := strings.Cut(r.ObjectKey, "/job:"); ok {
				if id, ok := objectKeyID("job:"+part, "job:"); ok {
					jobs = append(jobs, id)
				}
			}
		}
		gaps := map[string]models.FeedGap{}
		if hasGaps && len(jobs) > 0 {
			var batch []models.FeedGap
			if err := db.Where("job_id IN ?", jobs).Find(&batch).Error; err != nil {
				return nil, err
			}
			for _, g := range batch {
				gaps[fmt.Sprintf("podcast:%d/job:%d", g.PodcastID, g.JobID)] = g
				if g.IncludedReportID != 0 {
					reportKeys = append(reportKeys, g.IncludedReportID)
				}
				if g.ReportID != 0 {
					reportKeys = append(reportKeys, g.ReportID)
				}
			}
		}
		reports := map[uint]uint{}
		if len(reportKeys) > 0 {
			var returned []models.Report
			if err := db.Select("id,job_id").Where("id IN ?", reportKeys).Find(&returned).Error; err != nil {
				return nil, err
			}
			for _, v := range returned {
				reports[v.ID] = v.JobID
			}
		}
		for _, r := range rows {
			last = r.ID
			if r.WorkflowID == 0 {
				if r.Status == models.PatrolStatusOpen {
					failures++
				}
				continue
			}
			item := gin.H{"id": r.ID, "workflow_id": r.WorkflowID, "cycle_key": r.CycleKey, "kind": r.Kind, "kind_label": models.PatrolFindingLabel(r.Kind), "status": r.Status, "impact": r.Impact, "reason": r.Reason, "last_action": r.LastAction, "manual_hint": r.ManualHint, "occurrences": r.Occurrences, "last_seen_at": r.LastSeenAt, "resolved_at": r.ResolvedAt}
			object, part, found := strings.Cut(r.ObjectKey, "/job:")
			if found {
				if j, ok := objectKeyID("job:"+part, "job:"); ok {
					item["job_id"] = j
				}
			} else if j, ok := objectKeyID(object, "job:"); ok {
				item["job_id"] = j
			}
			if id, ok := objectKeyID(object, "report:"); ok {
				if reports[id] != 0 {
					item["report_id"], item["job_id"] = id, reports[id]
				}
			}
			category := "checking"
			if r.ManualHint != "" || r.Kind == models.PatrolKindFeedFailed {
				category = "manual"
			}
			if g, ok := gaps[r.ObjectKey]; ok && g.WorkflowID == r.WorkflowID {

				item["evidence"], item["reviews"], item["due_at"], item["checked_at"] = g.Evidence, g.Attempts, g.DueAt, g.CheckedAt
				if g.ReportID > 0 && reports[g.ReportID] == g.JobID {
					item["report_id"] = g.ReportID
				}
				if g.IncludedReportID != 0 && reports[g.IncludedReportID] != 0 {
					item["included_report_id"], item["included_job_id"] = g.IncludedReportID, reports[g.IncludedReportID]
				}
				if !preview && g.RecoveredAt != nil && g.ReportID > 0 && reports[g.ReportID] == g.JobID {
					details[r.ID] = g
				}
				item["from"], item["until"], item["pending"] = g.From, g.Until, g.Pending
				switch {
				case g.State == models.GapManual || g.Identity == "" || g.ReportID == 0 || reports[g.ReportID] != g.JobID:
					category = "manual"
				case g.DueAt != nil:
					category = "recovering"
				default:
					category = "checking"
				}
			}
			if r.Status == models.PatrolStatusArchived {
				category = "resolved"
				if r.Kind == models.PatrolKindSlowRun {
					category = "performance"
				}
			} else {
				counts["open"]++
				if !check.IsZero() && (r.FirstSeenAt.Equal(check) || r.Occurrences > 1 && r.LastSeenAt.Equal(check) && r.LastAction == "复核复现，重新打开") {
					counts["new"]++
				} else {
					counts["ongoing"]++
				}
			}
			counts[category]++
			if preview && r.Status == models.PatrolStatusOpen {
				observations[r.ID] = r
			}
			item["category"] = category
			item["first_seen_at"] = r.FirstSeenAt
			if r.Kind == models.PatrolKindFeedFailed && item["evidence"] == nil {
				item["evidence"] = "缺少已核对的来源和原报告区间，请打开任务核实"
			}
			if r.Kind == models.PatrolKindSlowRun {
				object = "performance"
			}
			key := fmt.Sprintf("%d/%s/%s", r.WorkflowID, r.Kind, object)
			group := groups[key]
			if group == nil {
				group = &reviewGroup{key: key, category: category}
				groups[key] = group
			}
			if reviewOrder[category] < reviewOrder[group.category] {
				group.category = category
			}
			group.rows = append(group.rows, item)
		}
	}
	list := make([]*reviewGroup, 0, len(groups))
	for _, g := range groups {
		list = append(list, g)
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.category != b.category {
			return reviewOrder[a.category] < reviewOrder[b.category]
		}
		return a.key < b.key
	})
	items := []gin.H{}
	next := ""
	for i, g := range list {
		if after != "" && (fmt.Sprint(reviewOrder[g.category])+"/"+g.key) <= after {
			continue
		}
		sort.Slice(g.rows, func(i, j int) bool {
			a, b := g.rows[i], g.rows[j]
			if a["category"] != b["category"] {
				return reviewOrder[a["category"].(string)] < reviewOrder[b["category"].(string)]
			}
			return a["id"].(uint) > b["id"].(uint)
		})
		for _, period := range g.rows {
			if gap, ok := details[period["id"].(uint)]; ok {
				entries, err := workflow.GapDetails(db, &gap, time.Now().UTC())
				if err != nil {
					return nil, err
				}
				period["entries"] = entries
				period["evidence"] = gap.Evidence
				period["pending"] = gap.Pending
			}
			if row, ok := observations[period["id"].(uint)]; ok {
				if err := db.Statement.Context.Err(); err != nil {
					return nil, err
				}
				preview, err := workflow.PreviewFinding(db, row, time.Now().UTC())
				if err != nil {
					return nil, err
				}
				period["preview"] = preview
			}
		}
		head := gin.H{}
		for k, v := range g.rows[0] {
			head[k] = v
		}
		head["periods"] = g.rows
		primary := 0
		for _, row := range g.rows {
			if row["status"] == models.PatrolStatusOpen {
				primary++
			}
		}
		head["open_periods"] = primary
		items = append(items, head)
		if len(items) == limit {
			if i+1 < len(list) {
				next = fmt.Sprint(maxID) + ":" + fmt.Sprint(reviewOrder[g.category]) + "/" + g.key
			}
			break
		}
	}
	out := gin.H{"items": items, "counts": counts, "patrol_failures": failures, "next": next, "groups": len(groups)}
	if !finished.IsZero() {
		out["finished_at"] = finished.UTC()
	}
	if !pending.IsZero() {
		out["pending_at"] = pending.UTC()
	}
	return out, nil
}

var reviewOrder = map[string]int{"manual": 0, "recovering": 1, "checking": 2, "resolved": 3, "performance": 4}
