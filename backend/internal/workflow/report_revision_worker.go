package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"gorm.io/gorm"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"
)

// Publish the checked body first. Record a durable, single-use claim before
// any external call. A lost result is left for explicit reconciliation.
func (rg *ReportGenerator) UpdateRevisionSummary(ctx context.Context, id uint) error {
	db := rg.db.WithContext(ctx)
	head, err := revisionHead(db, id)
	if err != nil || head.SummaryState != "pending" || os.Getenv("MAGICPODCAST_PAUSE_REPORT_REVISIONS") == "1" {
		return err
	}
	var report models.Report
	if err := db.First(&report, id).Error; err != nil {
		return err
	}
	// Skip permanent input conflicts on later ticks so they cannot monopolize
	// the bounded queue. Never replace a concurrent worker's paid claim.
	needReview := func() error {
		if err := db.Model(&head).Where("summary_state=?", "pending").Update("summary_state", "review").Error; err != nil {
			return err
		}
		return ErrReportReview
	}
	if head.Fingerprint != reportFingerprint(report) || report.LLMAttemptStartedAt != nil {
		return needReview()
	}
	var job models.Job
	if err := db.Preload("Workflow").First(&job, report.JobID).Error; err != nil {
		return err
	}
	if !job.Workflow.RulesConfig.LLMEnabled {
		return db.Model(&head).Where("summary_state=?", "pending").Update("summary_state", "disabled").Error
	}
	if rg.summarizer == nil {
		return nil
	}
	if job.Selection != nil {
		frozen := job.Selection.Rules
		frozen.LLMUserPrompt = job.Workflow.RulesConfig.LLMUserPrompt
		job.Workflow.RulesConfig = frozen
	}
	data, err := NewReportGenerator(db, nil).revisionData(&job, storedReportEpisodeIDs(&report))
	if errors.Is(err, ErrReportReview) {
		return needReview()
	}
	if err != nil {
		return err
	}
	items := rg.buildStructuredEpisodes(data)
	if len(items) != len(report.StructuredEpisodes) {
		return needReview()
	}
	for i, item := range items {
		prev := report.StructuredEpisodes[i]
		if prev.EpisodeID != item.EpisodeID || prev.EpisodeTitle != item.EpisodeTitle || prev.Context != item.Context || prev.PodcastID != item.PodcastID {
			return needReview()
		}
	}
	owner := fmt.Sprintf("rev-%d-%d-%d", id, head.Version, time.Now().UnixNano())
	err = db.Transaction(func(tx *gorm.DB) error {
		op := tx.Model(&head).Where("summary_state=? AND fingerprint=? AND version=(SELECT max(version) FROM report_revisions WHERE report_id=?)", "pending", head.Fingerprint, id).Update("summary_state", "uncertain")
		if op.Error != nil {
			return op.Error
		}
		if op.RowsAffected != 1 {
			return ErrReportReview
		}
		claimed, err := ClaimReportVersion(tx, id, report.UpdatedAt, owner)
		if err != nil {
			return err
		}
		if !claimed {
			return ErrReportReview
		}
		return nil
	})
	if err != nil {
		return err
	}
	run, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	result, callErr := rg.summarize(run, &job.Workflow, data)
	if run.Err() != nil {
		return run.Err()
	}
	// A response lost in transit may still be billable. The persisted claim
	// prevents a restart or repeated recovery event from making a second call.
	if errors.Is(callErr, context.DeadlineExceeded) || errors.Is(callErr, context.Canceled) {
		return callErr
	}
	ApplyLLMOutcomeWithCoverage(&report, len(items), result, callErr, true)
	state := "ready"
	if report.LLMError != "" || report.LLMSummary == "" {
		state = "failed"
	}
	report.FileSize = len(report.Content)
	report.LLMAttemptStartedAt, report.LLMAttemptInstance = nil, ""
	return db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&models.Report{}).Where("id=? AND updated_at=? AND llm_attempt_instance=?", id, report.UpdatedAt, owner).
			Select("Content", "FileSize", "LLMSummary", "LLMModelUsed", "LLMTokensUsed", "LLMError", "LLMErrorKind", "LLMSummaryTotal", "LLMSummaryCovered", "LLMCoverageLimited", "LLMAttempts", "LLMAttemptTokens", "LLMAttemptStartedAt", "LLMAttemptInstance", "UpdatedAt").Updates(&report)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrReportReview
		}
		var saved models.Report
		if err := tx.First(&saved, id).Error; err != nil {
			return err
		}
		op := tx.Model(&head).Where("summary_state='uncertain' AND version=(SELECT max(version) FROM report_revisions WHERE report_id=?)", id).Updates(map[string]any{"fingerprint": reportFingerprint(saved), "summary_state": state})
		if op.Error != nil {
			return op.Error
		}
		if op.RowsAffected != 1 {
			return ErrReportReview
		}
		return nil
	})
}

// Work is durable in feed_gaps and report_revisions. The same loop handles
// process restarts. A manual conflict is surfaced rather than polled forever.
func (e *Executor) RunReportRevisions(ctx context.Context) {
	if e == nil || e.db == nil || !e.db.Migrator().HasTable(&models.ReportRevision{}) || !e.db.Migrator().HasTable(&models.FeedGap{}) {
		return
	}
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		if os.Getenv("MAGICPODCAST_PAUSE_REPORT_REVISIONS") != "1" {
			if err := e.reviseDueReports(ctx); err != nil && ctx.Err() == nil {
				logger.Warnf("核对原期报告失败，保留待核实项: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (e *Executor) reviseDueReports(ctx context.Context) error {
	db := e.db.WithContext(ctx)
	rg := NewReportGenerator(db, e.summarizer)
	var ids []uint
	if err := db.Table("feed_gaps AS g").Distinct("g.report_id").
		Joins("JOIN report_revisions v ON v.report_id=g.report_id AND v.version=(SELECT max(version) FROM report_revisions WHERE report_id=g.report_id)").
		Where("g.state=? AND g.pending>0 AND g.recovered_at IS NOT NULL AND g.checked_at IS NOT NULL AND v.kind <> 'rollback' AND v.summary_state NOT IN ('uncertain','pending','review')", models.GapAwaitReport).
		Order("g.report_id").Limit(12).Pluck("g.report_id", &ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		_, err := rg.PublishRevision(ctx, id)
		if errors.Is(err, ErrReportReview) {
			if e := db.Model(&models.FeedGap{}).Where("report_id=? AND state=?", id, models.GapAwaitReport).Updates(map[string]any{"state": models.GapManual, "evidence": "修订前检查发现正文、选集或收录冲突，需人工核实"}).Error; e != nil {
				return e
			}
		} else if err != nil {
			return err
		}
	}
	if e.summarizer == nil {
		return nil
	}
	var pending []uint
	if err := db.Table("report_revisions AS v").Where("summary_state=? AND version=(SELECT MAX(version) FROM report_revisions WHERE report_id=v.report_id)", "pending").Order("created_at").Limit(4).Pluck("report_id", &pending).Error; err != nil {
		return err
	}
	for _, id := range pending {
		if err := rg.UpdateRevisionSummary(ctx, id); err != nil && ctx.Err() == nil {
			logger.Warnf("报告 %d 补入后摘要仍待核对", id)
		}
	}
	return ctx.Err()
}
