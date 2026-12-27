package workflow

import (
	"context"
	"fmt"
	"strings"

	"magicpodcast/internal/database"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

// StoredReportSummaryEpisodes reads the original episode selection for a summary
// refresh. Reports written before structured episodes existed use their saved window.
func (rg *ReportGenerator) StoredReportSummaryEpisodes(job *models.Job, report *models.Report) ([]EpisodeReportData, error) {
	reportedIDs := storedReportEpisodeIDs(report)
	if len(reportedIDs) > 0 {
		query := rg.db.Model(&models.Episode{}).Where("episodes.id IN ?", database.IDList(reportedIDs))
		return rg.collectReportEpisodes(job, query)
	}
	start, end := report.TimeRangeStart, report.TimeRangeEnd
	if start.IsZero() || end.IsZero() {
		_, start, end, _ = jobEpisodeWindow(job, &job.Workflow, job.Workflow.RulesConfig.TimeRange)
	}
	query := workflowEpisodesInWindow(rg.db, start, end)
	if !report.GeneratedAt.IsZero() {
		query = query.Where("julianday(episodes.created_at) <= julianday(?)", report.GeneratedAt)
	}
	return rg.collectReportEpisodes(job, query)
}

// rebuildSelectionEpisodes computes the corrected episode selection for a stored
// report: original reported IDs stay, the saved window is re-checked against
// episodes known by the original generation, plus explicitly recovered ones.
func (rg *ReportGenerator) rebuildSelectionEpisodes(job *models.Job, report *models.Report, recoveredEpisodes []uint) ([]EpisodeReportData, error) {
	reportedIDs := storedReportEpisodeIDs(report)
	window := rg.db.Where(workflowEpisodeTime+" BETWEEN julianday(?) AND julianday(?)", report.TimeRangeStart, report.TimeRangeEnd)
	if len(recoveredEpisodes) > 0 {
		window = window.Where("(julianday(episodes.created_at) <= julianday(?) OR episodes.id IN ?)", report.GeneratedAt, database.IDList(recoveredEpisodes))
	} else {
		window = window.Where("julianday(episodes.created_at) <= julianday(?)", report.GeneratedAt)
	}
	selection := rg.db.Where(window)
	if len(reportedIDs) > 0 {
		selection = selection.Or("episodes.id IN ?", database.IDList(reportedIDs))
	}
	query := rg.db.Model(&models.Episode{}).Where("episodes.collection_only = ?", false).Where(selection)
	return rg.collectReportEpisodes(job, rg.excludeClaimed(query, job, report.ID))
}

// ReportRebuildPreview 是历史修正的精确差异预览（#756 §01）。预览只读：
// 不写库、不调用摘要服务。
type ReportRebuildPreview struct {
	JobID              uint   `json:"job_id"`
	ReportID           uint   `json:"report_id"`
	CurrentEpisodeIDs  []uint `json:"current_episode_ids"`
	ResultEpisodeIDs   []uint `json:"result_episode_ids"`
	AddedEpisodeIDs    []uint `json:"added_episode_ids"`
	RemovedEpisodeIDs  []uint `json:"removed_episode_ids"`
	MatchedCountBefore int    `json:"matched_count_before"`
	MatchedCountAfter  int    `json:"matched_count_after"`
	// WouldRegenerateSummary 表示正式执行会用同一选集重出 AI 摘要。
	WouldRegenerateSummary bool `json:"would_regenerate_summary"`
}

// PreviewStoredReportRebuild 以只读方式核对指定历史修正的精确差异。校验与
// RebuildStoredReport 相同：修正单集必须落在原报告可选范围内，且不删除任何
// 既有条目；差异全部来自新增。
func (rg *ReportGenerator) PreviewStoredReportRebuild(job *models.Job, report *models.Report, recoveredEpisodes ...uint) (*ReportRebuildPreview, error) {
	if err := validateStoredReportRebuild(job, report); err != nil {
		return nil, err
	}
	data, err := rg.rebuildSelectionEpisodes(job, report, recoveredEpisodes)
	if err != nil {
		return nil, err
	}
	episodes := rg.buildStructuredEpisodes(data)
	recoveredSet := make(map[uint]struct{}, len(recoveredEpisodes))
	for _, id := range recoveredEpisodes {
		recoveredSet[id] = struct{}{}
	}
	selected := make(map[uint]struct{}, len(episodes))
	for _, episode := range episodes {
		selected[episode.EpisodeID] = struct{}{}
	}
	for _, id := range recoveredEpisodes {
		if _, ok := selected[id]; !ok {
			return nil, fmt.Errorf("episode %d is outside job %d report selection", id, job.ID)
		}
	}
	oldIDs := storedReportEpisodeIDs(report)
	oldSet := make(map[uint]struct{}, len(oldIDs))
	for _, id := range oldIDs {
		oldSet[id] = struct{}{}
	}
	added := make([]uint, 0, len(recoveredEpisodes))
	removed := make([]uint, 0)
	for _, id := range orderedEpisodeIDs(episodes) {
		if _, existed := oldSet[id]; !existed {
			added = append(added, id)
		}
	}
	for _, id := range oldIDs {
		if _, kept := selected[id]; !kept {
			removed = append(removed, id)
		}
	}
	wf := job.Workflow
	preview := &ReportRebuildPreview{
		JobID:                  job.ID,
		ReportID:               report.ID,
		CurrentEpisodeIDs:      oldIDs,
		ResultEpisodeIDs:       orderedEpisodeIDs(episodes),
		AddedEpisodeIDs:        added,
		RemovedEpisodeIDs:      removed,
		MatchedCountBefore:     report.MatchedCount,
		MatchedCountAfter:      len(episodes),
		WouldRegenerateSummary: wf.RulesConfig.LLMEnabled && len(data) > 0,
	}
	return preview, nil
}

func orderedEpisodeIDs(episodes models.ReportEpisodeList) []uint {
	ids := make([]uint, 0, len(episodes))
	for _, episode := range episodes {
		ids = append(ids, episode.EpisodeID)
	}
	return ids
}

// validateStoredReportRebuild 校验历史修正资格：报告属于该任务、已生成且
// 任务处于可修正终态。
func validateStoredReportRebuild(job *models.Job, report *models.Report) error {
	if report.JobID != job.ID || report.GeneratedAt.IsZero() ||
		(job.Status != models.JobStatusCompleted && job.Status != models.JobStatusPartial) {
		return fmt.Errorf("job %d report is not eligible for a historical rebuild", job.ID)
	}
	return nil
}

// RebuildStoredReport corrects an existing report without refetching Feeds, advancing
// sync state, or automatically including episodes first stored after the original report.
// 正式轮次的修正与报告更新同事务登记跨期收录：同一集不会在未来轮次重复
// 入选（#756 §01）；手动任务的修正不写收录。失败时保留原报告。
func (rg *ReportGenerator) RebuildStoredReport(ctx context.Context, job *models.Job, report *models.Report, recoveredEpisodes ...uint) (bool, error) {
	if err := validateStoredReportRebuild(job, report); err != nil {
		return false, err
	}
	data, err := rg.rebuildSelectionEpisodes(job, report, recoveredEpisodes)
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
	for _, id := range storedReportEpisodeIDs(report) {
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
	draft.LLMErrorKind, draft.LLMCoverageLimited = "", ""
	draft.LLMSummaryTotal, draft.LLMSummaryCovered, draft.LLMAttempts, draft.LLMAttemptTokens = 0, 0, 0, 0
	draft.LLMAttemptStartedAt, draft.LLMAttemptInstance = nil, ""
	if wf.RulesConfig.LLMEnabled && len(data) > 0 {
		if rg.summarizer == nil {
			return false, fmt.Errorf("job %d needs a summarizer to rebuild the report", job.ID)
		}
		result, genErr := rg.summarize(ctx, &wf, data)
		ApplyLLMOutcomeWithCoverage(&draft, rg.countEpisodes(data), result, genErr, false)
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
		var current models.Report
		if err := tx.Select("updated_at", "llm_attempt_instance").First(&current, report.ID).Error; err != nil {
			return err
		}
		if current.LLMAttemptInstance != report.LLMAttemptInstance || !current.UpdatedAt.Equal(report.UpdatedAt) {
			return fmt.Errorf("job %d report changed during rebuild", job.ID)
		}
		update := tx.Model(&draft).
			Select("Content", "Summary", "StructuredEpisodes", "FileSize", "EpisodesCount", "MatchedCount",
				"PodcastsCount", "LLMSummary", "LLMModelUsed", "LLMTokensUsed", "LLMError", "LLMErrorKind", "LLMSummaryTotal", "LLMSummaryCovered", "LLMCoverageLimited", "LLMAttempts", "LLMAttemptTokens", "LLMAttemptStartedAt", "LLMAttemptInstance", "UpdatedAt").
			Updates(&draft)
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return fmt.Errorf("job %d report changed during rebuild", job.ID)
		}
		// 正式轮次修正：新增条目同时登记为正式收录，防止未来轮次重复收录。
		// 手动任务修正不抢占正式收录（#756 §01）。
		if models.OfficialReportTrigger(job.TriggeredBy) {
			if err := persistEpisodeInclusions(tx, wf.ID, &draft, job.TriggeredBy); err != nil {
				return err
			}
		}
		if err := tx.Model(&models.JobExecution{}).Where("job_id=? AND status=?", job.ID, models.ExecutionStatusSuccess).Update("episodes_matched", 0).Error; err != nil {
			return err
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
