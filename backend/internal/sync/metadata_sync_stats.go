package sync

import (
	"fmt"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
)

type metadataSyncStats struct {
	successCount          int
	failedCount           int
	skippedCount          int
	restrictedCount       int // 来源受限（403 等）：仍属跳过，但单独可见（#601 AC4）
	noUpdateCount         int
	totalEpisodesCreated  int
	totalEpisodesUpdated  int
	totalEpisodesUnchanged int
	totalEpisodesConflicts int
	totalEpisodesSkipped  int
	totalEpisodesErrors   int
}

func (stats *metadataSyncStats) record(result metadataSyncResult, current, total int, reporter ProgressReporter) {
	podcast := result.podcast

	if result.err != nil {
		if shouldSkip, reasonStr, _ := feed.GetSkipReasonFromError(result.err); shouldSkip {
			stats.skippedCount++
			if isAccessRestrictedReason(reasonStr) {
				stats.restrictedCount++
			}
			reason := SkipReason(reasonStr)
			reporter.ReportSkip(reason, fmt.Sprintf("[%d/%d] %s - %s", current, total, podcast.Title, result.err.Error()))
			// 受限/跳过同样可能带部分写入（先提交后中断），照实计入（#601）。
			stats.addEpisodeResult(result.episodeResult)
			return
		}

		stats.failedCount++
		// #601 核心口径：节目失败前已实际提交的单集必须计入汇总，
		// 否则出现「实际新增 8,541、汇总 7,941」的差额（提交了但没算）。
		stats.addEpisodeResult(result.episodeResult)
		retryMsg := ""
		if result.retries > 0 {
			retryMsg = fmt.Sprintf(" (重试%d次后失败)", result.retries)
		}
		reporter.ReportError(fmt.Sprintf("[%d/%d] %s - %s%s", current, total, podcast.Title, result.err.Error(), retryMsg))
		return
	}

	// #601：节目档位按「本轮真实写入」判定。元数据无变化但写入了单集
	// （新增/修订/冲突/错误）时不得报「无更新」——否则出现 success_count=0
	// 而单集已提交 8,541 的口径脱节。
	wroteEpisodes := episodeResultWrote(result.episodeResult)

	if result.noUpdate && !wroteEpisodes {
		stats.noUpdateCount++
		reporter.ReportSkip(SkipReasonNoUpdate, fmt.Sprintf("[%d/%d] %s - 无内容更新", current, total, podcast.Title))
		return
	}

	stats.successCount++
	msg := fmt.Sprintf("[%d/%d] 成功同步: %s", current, total, podcast.Title)
	if result.noUpdate && wroteEpisodes {
		// 元数据未变但单集有实际提交：明确说出单集事实，避免误导。
		msg = fmt.Sprintf("[%d/%d] 单集已提交: %s", current, total, podcast.Title)
	}
	if result.episodeResult != nil && (result.episodeResult.Created > 0 || result.episodeResult.Updated > 0 ||
		result.episodeResult.Conflicts > 0 || result.episodeResult.Errors > 0) {
		msg += fmt.Sprintf(" (单集: +%d, ~%d, 未变=%d, 冲突=%d, 失败=%d)",
			result.episodeResult.Created, result.episodeResult.Updated,
			result.episodeResult.Unchanged, result.episodeResult.Conflicts, result.episodeResult.Errors)
	}
	reporter.ReportSuccess(msg)
	stats.addEpisodeResult(result.episodeResult)
}

func episodeResultWrote(result *EpisodeSyncResult) bool {
	if result == nil {
		return false
	}
	return result.Created > 0 || result.Updated > 0 || result.Conflicts > 0 || result.Errors > 0
}

func isAccessRestrictedReason(reason string) bool {
	switch reason {
	case "access_denied", "user_agent_denied", "user_agent_blocked", "geo_blocked":
		return true
	}
	return false
}

func (stats *metadataSyncStats) addEpisodeResult(result *EpisodeSyncResult) {
	if result == nil {
		return
	}

	stats.totalEpisodesCreated += result.Created
	stats.totalEpisodesUpdated += result.Updated
	stats.totalEpisodesUnchanged += result.Unchanged
	stats.totalEpisodesConflicts += result.Conflicts
	stats.totalEpisodesSkipped += result.Skipped
	stats.totalEpisodesErrors += result.Errors
}

func (stats metadataSyncStats) reportProgress(current, total int, reporter ProgressReporter) {
	reporter.ReportProgress(
		current,
		total,
		fmt.Sprintf(
			"已处理 %d/%d (成功: %d, 跳过: %d, 无更新: %d)",
			current,
			total,
			stats.successCount,
			stats.skippedCount,
			stats.noUpdateCount,
		),
	)
}

func (stats metadataSyncStats) summary(total int, duration time.Duration) *SyncSummary {
	return &SyncSummary{
		Operation:        "sync",
		TotalPodcasts:    total,
		SuccessPodcasts:  stats.successCount,
		FailedPodcasts:   stats.failedCount,
		SkippedPodcasts:  stats.skippedCount,
		NoUpdatePodcasts: stats.noUpdateCount,
		AccessRestrictedPodcasts: stats.restrictedCount,
		TotalEpisodes: stats.totalEpisodesCreated +
			stats.totalEpisodesUpdated +
			stats.totalEpisodesUnchanged +
			stats.totalEpisodesConflicts +
			stats.totalEpisodesSkipped +
			stats.totalEpisodesErrors,
		NewEpisodes:      stats.totalEpisodesCreated,
		UpdatedEpisodes:  stats.totalEpisodesUpdated,
		UnchangedEpisodes: stats.totalEpisodesUnchanged,
		ConflictEpisodes:  stats.totalEpisodesConflicts,
		EpisodeErrors:     stats.totalEpisodesErrors,
		Duration:          duration,
	}
}

func (stats metadataSyncStats) logSummary(duration time.Duration) {
	logger.Infof("✅ 元数据同步完成: 成功=%d, 失败=%d, 跳过=%d(受限=%d), 无更新=%d, 耗时=%s",
		stats.successCount, stats.failedCount, stats.skippedCount, stats.restrictedCount, stats.noUpdateCount, formatDuration(duration))
	logger.Infof("📝 单集统计: 新增=%d, 更新=%d, 未变=%d, 冲突=%d, 跳过=%d, 错误=%d",
		stats.totalEpisodesCreated, stats.totalEpisodesUpdated, stats.totalEpisodesUnchanged,
		stats.totalEpisodesConflicts, stats.totalEpisodesSkipped, stats.totalEpisodesErrors)
}
