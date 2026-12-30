package services

import (
	"time"

	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

// Read just the publication metadata. Recovery snapshots can contain a full
// report, and the directory can contain a hundred reports.
type ReportCoverage struct {
	Total      int        `json:"total"`
	Verified   int        `json:"verified"`
	Pending    int        `json:"pending"`
	Reason     string     `json:"reason,omitempty"`
	DueAt      *time.Time `json:"due_at,omitempty"`
	Version    int        `json:"version"`
	RevisedAt  *time.Time `json:"revised_at,omitempty"`
	Added      int        `json:"added"`
	Summary    string     `json:"summary,omitempty"`
	RolledBack bool       `json:"rolled_back,omitempty"`
}

func ReportCoverageByJob(db *gorm.DB, ids []uint) (map[uint]*ReportCoverage, error) {
	result := map[uint]*ReportCoverage{}
	if len(ids) == 0 || !db.Migrator().HasTable(&models.FeedGap{}) {
		return result, nil
	}
	var gaps []models.FeedGap
	if err := db.Select("job_id,report_id,podcast_id,state,due_at,pending,evidence").Where("job_id IN ? AND report_id>0", ids).Order("job_id,podcast_id").Find(&gaps).Error; err != nil {
		return nil, err
	}
	// Pre-upgrade failures without a source record have no verified count.
	// Require a stored report so a failed task alone cannot expose a draft.
	var legacy []uint
	if err := db.Table("reports").Joins("JOIN jobs j ON j.id=reports.job_id AND j.deleted_at IS NULL").Where("reports.deleted_at IS NULL AND j.id IN ? AND j.status=? AND j.triggered_by IN ?", ids, models.JobStatusPartial, []string{"cron", "cron-catchup"}).Pluck("reports.job_id", &legacy).Error; err != nil {
		return nil, err
	}
	for _, id := range legacy {
		result[id] = &ReportCoverage{Reason: "旧报告缺少覆盖记录，待核实"}
	}
	if len(gaps) == 0 {
		return result, nil
	}
	var jobs []uint
	unresolved := map[uint]int{}
	reports := map[uint]uint{}
	for _, g := range gaps {
		c := result[g.JobID]
		if reports[g.ReportID] == 0 {
			c = &ReportCoverage{}
			result[g.JobID] = c
			jobs = append(jobs, g.JobID)
			reports[g.ReportID] = g.JobID
		}
		if g.State == models.GapCovered || g.State == models.GapIncluded {
			continue
		}
		unresolved[g.JobID]++
		c.Pending += g.Pending
		if c.Reason == "" {
			c.Reason = g.Evidence
			if c.Reason == "" {
				c.Reason = "来源覆盖待确认"
			}
		}
		if g.DueAt != nil && (c.DueAt == nil || g.DueAt.Before(*c.DueAt)) {
			c.DueAt = g.DueAt
		}
	}
	var totals []struct {
		JobID uint
		Total int
	}
	if err := db.Model(&models.JobExecution{}).Select("job_id,count(distinct podcast_id) as total").Where("job_id IN ?", jobs).Group("job_id").Scan(&totals).Error; err != nil {
		return nil, err
	}
	for _, r := range totals {
		c := result[r.JobID]
		c.Total = max(r.Total, unresolved[r.JobID])
		c.Verified = c.Total - unresolved[r.JobID]
	}
	if db.Migrator().HasTable(&models.ReportRevision{}) {
		var versions []models.ReportRevision
		if err := db.Select("report_id,version,kind,added,created_at,summary_state").Where("report_id IN (?) AND version=(SELECT max(v.version) FROM report_revisions v WHERE v.report_id=report_revisions.report_id)", db.Table("reports").Select("id").Where("job_id IN ?", jobs)).Find(&versions).Error; err != nil {
			return nil, err
		}
		for _, v := range versions {
			c := result[reports[v.ReportID]]
			if c == nil {
				continue
			}
			c.Version, c.Summary, c.RolledBack, c.Added = v.Version, v.SummaryState, v.Kind == "rollback", v.Added
			if v.Version > 1 {
				c.RevisedAt = &v.CreatedAt
			}
		}
	}
	return result, nil
}
