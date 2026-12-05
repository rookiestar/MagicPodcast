package workflow

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

// StoredReportSummaryEpisodes reads the original episode selection for a summary
// refresh. Reports written before structured episodes existed use their saved window.
func (rg *ReportGenerator) StoredReportSummaryEpisodes(job *models.Job, report *models.Report) ([]EpisodeReportData, error) {
	start, end := report.TimeRangeStart, report.TimeRangeEnd
	if start.IsZero() || end.IsZero() {
		_, start, end, _ = jobEpisodeWindow(job, job.Workflow.RulesConfig.TimeRange)
	}
	reportedIDs := storedReportEpisodeIDs(report)
	data, err := rg.collectMatchedEpisodesThrough(job, start, end, report.GeneratedAt, reportedIDs...)
	if err != nil || len(reportedIDs) == 0 {
		return data, err
	}
	selected := make(map[uint]bool, len(report.StructuredEpisodes))
	for _, id := range reportedIDs {
		selected[id] = true
	}
	for i := range data {
		data[i].Episodes = slices.DeleteFunc(data[i].Episodes, func(ep EpisodeDetail) bool { return !selected[ep.EpisodeID] })
	}
	return slices.DeleteFunc(data, func(podcast EpisodeReportData) bool { return len(podcast.Episodes) == 0 }), nil
}

// RebuildStoredReport corrects an existing report without refetching Feeds, advancing
// sync state, or automatically including episodes first stored after the original report.
func (rg *ReportGenerator) RebuildStoredReport(ctx context.Context, job *models.Job, report *models.Report, recoveredEpisodes ...uint) (bool, error) {
	if report.JobID != job.ID || report.GeneratedAt.IsZero() ||
		(job.Status != models.JobStatusCompleted && job.Status != models.JobStatusPartial) {
		return false, fmt.Errorf("job %d report is not eligible for a historical rebuild", job.ID)
	}
	reportedIDs := storedReportEpisodeIDs(report)
	includedIDs := append(reportedIDs, recoveredEpisodes...)
	data, err := rg.collectMatchedEpisodesThrough(job, report.TimeRangeStart, report.TimeRangeEnd, report.GeneratedAt, includedIDs...)
	if err != nil {
		return false, err
	}
	episodes := rg.buildStructuredEpisodes(data)
	if len(recoveredEpisodes) > 0 {
		selected := make(map[uint]bool, len(episodes))
		for _, episode := range episodes {
			selected[episode.EpisodeID] = true
		}
		for _, id := range recoveredEpisodes {
			if !selected[id] {
				return false, fmt.Errorf("episode %d is outside job %d report selection", id, job.ID)
			}
		}
	}
	oldIDs := make(map[uint]bool, len(report.StructuredEpisodes))
	for _, id := range reportedIDs {
		oldIDs[id] = true
	}
	for _, episode := range episodes {
		delete(oldIDs, episode.EpisodeID)
	}
	if len(oldIDs) > 0 {
		return false, fmt.Errorf("job %d rebuild would remove %d previously reported episodes", job.ID, len(oldIDs))
	}
	if len(episodes) == len(report.StructuredEpisodes) && len(episodes) == report.MatchedCount {
		return false, nil
	}

	wf := job.Workflow
	draft := *report
	draft.LLMSummary = ""
	draft.LLMModelUsed = ""
	draft.LLMTokensUsed = 0
	draft.LLMError = ""
	if wf.RulesConfig.LLMEnabled && len(data) > 0 {
		if rg.summarizer == nil {
			return false, fmt.Errorf("job %d needs a summarizer to rebuild the report", job.ID)
		}
		result, genErr := rg.summarize(ctx, &wf, data)
		ApplyLLMOutcome(&draft, result, genErr, false)
		if draft.DeriveAIStatus() != models.AIStatusGenerated {
			return false, fmt.Errorf("job %d new summary is incomplete: %s", job.ID, draft.LLMError)
		}
	} else if len(data) > 0 {
		draft.LLMError = models.LLMErrorDisabled
	}
	title := report.WorkflowName
	if title == "" {
		title = wf.Name
	}
	draft.Content = rg.generateMarkdown(job, data, report.TimeRangeStart, report.TimeRangeEnd, report.TimeRangeMode, title,
		draft.LLMTokensUsed, draft.LLMModelUsed, rg.feedCoverage(job))
	if strings.TrimSpace(draft.LLMSummary) != "" {
		draft.Content = ReplaceOrInsertLLMSummary(draft.Content, draft.LLMSummary)
	}
	draft.Summary = rg.generateSummary(job, data)
	draft.FileSize = len(draft.Content)
	draft.StructuredEpisodes = episodes
	draft.MatchedCount = len(episodes)
	draft.EpisodesCount = len(episodes)
	draft.PodcastsCount = len(data)

	err = rg.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		update := tx.Model(&draft).Where("updated_at = ?", report.UpdatedAt).
			Select("Content", "Summary", "StructuredEpisodes", "FileSize", "EpisodesCount", "MatchedCount",
				"PodcastsCount", "LLMSummary", "LLMModelUsed", "LLMTokensUsed", "LLMError", "UpdatedAt").
			Updates(&draft)
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return fmt.Errorf("job %d report changed during rebuild", job.ID)
		}
		for _, podcast := range data {
			if err := tx.Model(&models.JobExecution{}).
				Where("job_id = ? AND podcast_id = ? AND status = ?", job.ID, podcast.PodcastID, models.ExecutionStatusSuccess).
				Update("episodes_matched", len(podcast.Episodes)).Error; err != nil {
				return err
			}
		}
		return tx.Model(job).Update("episodes_matched", draft.MatchedCount).Error
	})
	if err != nil {
		return false, err
	}
	*report = draft
	return true, nil
}

func storedReportEpisodeIDs(report *models.Report) []uint {
	ids := make([]uint, 0, len(report.StructuredEpisodes))
	for _, episode := range report.StructuredEpisodes {
		ids = append(ids, episode.EpisodeID)
	}
	return ids
}
