package processing

import (
	"context"
	"fmt"
	"time"

	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"
)

var audioPreparationRetryDelays = [...]time.Duration{2 * time.Second, 8 * time.Second}

func (s *Service) reconcileFailedAudioPreparation(
	ctx context.Context,
	run models.EpisodeProcessingRun,
	asset models.EpisodeAudioAsset,
	failedHost string,
) error {
	now := s.now().UTC()
	if run.NextAttemptAt != nil && asset.FailedAt != nil && asset.FailedAt.Before(*run.NextAttemptAt) {
		if now.Before(*run.NextAttemptAt) {
			return nil
		}
		// The latest failure already has a scheduled retry. Only requeue it
		// while the original run is still waiting for audio.
		update := s.db.WithContext(ctx).Model(&models.EpisodeAudioAsset{}).
			Where("id = ? AND status = ? AND failed_at = ?", asset.ID, models.EpisodeAudioAssetStatusFailed, asset.FailedAt).
			Where(`EXISTS (
				SELECT 1 FROM episode_processing_runs
				WHERE id = ? AND status = ? AND current_step = ? AND next_attempt_at = ?
			)`, run.ID, models.ProcessingRunStatusQueued, StepAudioPreparation, run.NextAttemptAt).
			Updates(map[string]any{
				"status":     models.EpisodeAudioAssetStatusQueued,
				"updated_at": now,
			})
		if update.Error != nil {
			return fmt.Errorf("requeue audio download: %w", update.Error)
		}
		return nil
	}

	var scheduled int64
	if err := s.db.WithContext(ctx).Model(&models.ProcessingRunEvent{}).
		Where("run_id = ? AND step = ? AND kind = ?", run.ID, StepAudioPreparation, "retry_scheduled").
		Count(&scheduled).Error; err != nil {
		return fmt.Errorf("count audio download retries: %w", err)
	}
	if failedHost != "" {
		logger.Warnf("audio download failed run=%d asset=%d attempt=%d host=%q code=%s",
			run.ID, asset.ID, scheduled+1, failedHost, asset.ErrorCode)
	}

	if asset.FailedAt != nil && !asset.FailedAt.Before(run.CreatedAt) &&
		retryableAudioDownload(asset.ErrorCode) && scheduled < int64(len(audioPreparationRetryDelays)) {
		// #669：服务端 Retry-After 提示优先于固定退避（取较大值，上限 60s）。
		delay := audioPreparationRetryDelays[scheduled]
		if asset.RetryAfterSeconds > 0 {
			if hinted := time.Duration(asset.RetryAfterSeconds) * time.Second; hinted > delay {
				delay = hinted
			}
		}
		if delay > time.Minute {
			delay = time.Minute
		}
		next := now.Add(delay)
		update := s.db.WithContext(ctx).Model(&models.EpisodeProcessingRun{}).
			Where("id = ? AND status = ? AND current_step = ?", run.ID, models.ProcessingRunStatusQueued, StepAudioPreparation).
			Where("(next_attempt_at IS NULL OR next_attempt_at <= ?)", asset.FailedAt).
			Updates(map[string]any{
				"next_attempt_at": next,
				"error_code":      asset.ErrorCode,
				"error_message":   asset.ErrorMessage,
				"error_retryable": true,
				"updated_at":      now,
			})
		if update.Error != nil {
			return fmt.Errorf("schedule audio download retry: %w", update.Error)
		}
		return nil
	}

	return s.failRun(ctx, run.ID, asset.ErrorCode, asset.ErrorMessage, audioFailureRetryable(asset.ErrorCode), now)
}

func retryableAudioDownload(code string) bool {
	switch code {
	case AudioErrorSourceUnavailable, AudioErrorHTTPTemporary, AudioErrorEmpty,
		AudioErrorDownloadTimeout, AudioErrorDownloadFailed:
		return true
	case "audio_decode_failed":
		// #669：解码失败的重取与网络重试共享同一预算（初次后最多两次完整获取，
		// 由「同内容停止」兜底避免循环）。
		return true
	default:
		return false
	}
}
