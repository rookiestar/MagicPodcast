package processing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

const scheduledRunCancelledOutsideFocusCode = "scheduled_not_in_focus"

type Service struct {
	history        historyBatch
	db             *gorm.DB
	inputResolver  ProcessingInputResolver
	artifactReader ArtifactReader
	audioPreparer  AudioPreparer
	audioRecovery  AudioRecovery
	feishuRetry    *FeishuMinutesAdapter
	retryPolicy    RetryPolicy
	now            func() time.Time
}

type ServiceOption func(*Service)

func WithRetryPolicy(policy RetryPolicy) ServiceOption {
	return func(service *Service) {
		service.retryPolicy = policy
	}
}

func WithProcessingInputResolver(resolver ProcessingInputResolver) ServiceOption {
	return func(service *Service) {
		service.inputResolver = resolver
	}
}

func WithArtifactReader(reader ArtifactReader) ServiceOption {
	return func(service *Service) {
		service.artifactReader = reader
	}
}

func WithAudioPreparer(preparer AudioPreparer) ServiceOption {
	return func(service *Service) {
		service.audioPreparer = preparer
	}
}

func WithAudioRecovery(recovery AudioRecovery) ServiceOption {
	return func(service *Service) {
		service.audioRecovery = recovery
	}
}

func WithFeishuRetryRecovery(adapter *FeishuMinutesAdapter) ServiceOption {
	return func(service *Service) {
		service.feishuRetry = adapter
	}
}

func WithClock(now func() time.Time) ServiceOption {
	return func(service *Service) {
		if now != nil {
			service.now = now
		}
	}
}

func NewService(db *gorm.DB, options ...ServiceOption) *Service {
	service := &Service{
		db:          db,
		retryPolicy: DefaultRetryPolicy(),
		now:         time.Now,
	}
	for _, option := range options {
		option(service)
	}
	if service.retryPolicy.MaxAttempts < 1 {
		service.retryPolicy.MaxAttempts = 1
	}
	if service.retryPolicy.MaxElapsed <= 0 {
		service.retryPolicy.MaxElapsed = 24 * time.Hour
	}
	if service.retryPolicy.BaseDelay < 0 {
		service.retryPolicy.BaseDelay = 0
	}
	return service
}

func (s *Service) StartEpisodeProcessing(
	ctx context.Context,
	request StartRequest,
) (StartResult, error) {
	normalized, err := normalizeStartRequest(request)
	if err != nil {
		return StartResult{}, err
	}
	active, found, err := s.findActiveRun(ctx, normalized.EpisodeID)
	if err != nil {
		return StartResult{}, err
	}
	if found {
		return StartResult{Run: active, ReusedActive: true}, nil
	}
	if err := requireProcessingEpisode(s.db.WithContext(ctx), normalized.EpisodeID, normalized.TriggerSource); err != nil {
		return StartResult{}, err
	}
	if s.inputResolver == nil {
		return StartResult{}, ErrProcessingInputUnavailable
	}
	input, err := s.inputResolver.ResolveProcessingInput(ctx, normalized.EpisodeID)
	if err != nil {
		if normalized.RequireReadyAudio {
			return StartResult{}, classifyScheduledReadyAudioError(err)
		}
		if s.audioPreparer == nil {
			return StartResult{}, ErrProcessingInputUnavailable
		}
		queued, queueErr := s.audioPreparer.Enqueue(ctx, normalized.EpisodeID)
		if queueErr != nil {
			return StartResult{}, queueErr
		}
		if queued.ReusedReady {
			return StartResult{}, ErrProcessingInputUnavailable
		}
		return s.startAudioPreparationRun(ctx, normalized, queued, nil)
	}
	input, err = normalizeProcessingInput(input)
	if err != nil {
		return StartResult{}, err
	}
	return s.startResolvedEpisodeProcessing(ctx, normalized, input)
}

// classifyScheduledReadyAudioError keeps a scheduler skip limited to the one
// expected condition: a managed audio asset has not finished preparation.
// Storage and integrity failures must surface as a failed schedule run rather
// than being silently treated as a normal candidate skip.
func classifyScheduledReadyAudioError(err error) error {
	switch {
	case errors.Is(err, ErrProcessingInputUnavailable):
		return ErrProcessingInputUnavailable
	case errors.Is(err, ErrEpisodeNotFound):
		return ErrEpisodeNotFound
	}

	var audioErr *AudioStoreError
	if errors.As(err, &audioErr) {
		switch audioErr.Code {
		case AudioErrorNotReady:
			return ErrProcessingInputUnavailable
		case AudioErrorAssetNotFound:
			return ErrEpisodeNotFound
		}
	}
	return fmt.Errorf("resolve scheduled ready audio: %w", err)
}

func (s *Service) startAudioPreparationRun(
	ctx context.Context,
	request StartRequest,
	queued AudioEnqueueResult,
	previousRunID *uint,
) (StartResult, error) {
	pipelineVersion := strings.TrimSpace(s.inputResolver.PipelineVersion())
	if pipelineVersion == "" || len(pipelineVersion) > 100 ||
		queued.Asset.ID == 0 ||
		queued.Asset.EpisodeID != request.EpisodeID ||
		!sha256Pattern.MatchString(queued.Asset.SourceDigest) {
		return StartResult{}, ErrProcessingInputUnavailable
	}
	now := s.now().UTC()
	provisionalKey := audioPreparationKey(
		request.EpisodeID,
		queued.Asset.SourceDigest,
		pipelineVersion,
	)
	var result StartResult
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var active models.EpisodeProcessingRun
		activeErr := tx.
			Where("episode_id = ? AND status IN ?", request.EpisodeID, models.ProcessingRunActiveStatuses).
			Order("created_at DESC, id DESC").
			First(&active).Error
		switch {
		case activeErr == nil:
			result = StartResult{
				Run:            active,
				ReusedActive:   true,
				AudioAsset:     &queued.Asset,
				PreparingAudio: active.CurrentStep == StepAudioPreparation,
			}
			return nil
		case !errors.Is(activeErr, gorm.ErrRecordNotFound):
			return fmt.Errorf("read active processing run: %w", activeErr)
		}

		if err := requireProcessingQueue(tx, request.EpisodeID, request.TriggerSource); err != nil {
			return err
		}

		if pending, err := unresolvedUpload(tx, request.EpisodeID); err != nil {
			return err
		} else if pending != nil {
			result = StartResult{Run: *pending, ReusedTerminal: true}
			return nil
		}

		run := models.EpisodeProcessingRun{
			EpisodeID:       request.EpisodeID,
			ProcessingKey:   provisionalKey,
			AudioDigest:     "",
			PipelineVersion: pipelineVersion,
			TriggerSource:   request.TriggerSource,
			ScheduleRunID:   request.ScheduleRunID,
			Status:          models.ProcessingRunStatusQueued,
			CurrentStep:     StepAudioPreparation,
			PreviousRunID:   previousRunID,
			MaxAttempts:     s.retryPolicy.MaxAttempts,
			RetryDeadlineAt: now.Add(s.retryPolicy.MaxElapsed),
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if err := tx.Create(&run).Error; err != nil {
			if isUniqueConstraintError(err) {
				var concurrent models.EpisodeProcessingRun
				if queryErr := tx.
					Where("episode_id = ? AND status IN ?", request.EpisodeID, models.ProcessingRunActiveStatuses).
					Order("created_at DESC, id DESC").
					First(&concurrent).Error; queryErr == nil {
					result = StartResult{
						Run:            concurrent,
						ReusedActive:   true,
						AudioAsset:     &queued.Asset,
						PreparingAudio: concurrent.CurrentStep == StepAudioPreparation,
					}
					return nil
				}
			}
			return fmt.Errorf("create audio preparation run: %w", err)
		}
		if err := createScheduledProcessingItem(tx, request, run, now); err != nil {
			return err
		}
		result = StartResult{
			Run:            run,
			AudioAsset:     &queued.Asset,
			PreparingAudio: true,
		}
		return nil
	})
	return result, err
}

func (s *Service) reusableRun(tx *gorm.DB, episodeID uint, input ProcessingInput) (models.EpisodeProcessingRun, error) {
	var completed models.EpisodeProcessingRun
	keys, err := s.reusableKeys(tx, episodeID, input)
	if err != nil {
		return completed, err
	}
	err = tx.Joins("JOIN episode_artifact_sets ON episode_artifact_sets.run_id = episode_processing_runs.id").
		Where("episode_processing_runs.episode_id = ? AND processing_key IN ? AND status = ?", episodeID, keys, models.ProcessingRunStatusCompleted).
		Order("finished_at DESC, episode_processing_runs.id DESC").First(&completed).Error
	return completed, err
}

func (s *Service) completeAudioPreparation(
	ctx context.Context,
	episodeID uint,
	ready ReadyAudio,
) (models.EpisodeProcessingRun, bool, error) {
	now := s.now().UTC()
	input, err := normalizeProcessingInput(ProcessingInput{
		AudioDigest:     ready.SHA256,
		PipelineVersion: s.inputResolver.PipelineVersion(),
	})
	if err != nil {
		return models.EpisodeProcessingRun{}, false, err
	}
	var run models.EpisodeProcessingRun
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		queryErr := tx.
			Where(
				"episode_id = ? AND status = ? AND current_step = ?",
				episodeID,
				models.ProcessingRunStatusQueued,
				StepAudioPreparation,
			).
			Order("created_at DESC, id DESC").
			First(&run).Error
		if errors.Is(queryErr, gorm.ErrRecordNotFound) {
			return nil
		}
		if queryErr != nil {
			return fmt.Errorf("read audio preparation run: %w", queryErr)
		}
		// #671：换址同内容——下载完成后内容校验值与既有已完成成果一致时，
		// 不再发起第二次转写/上传（同 processing_key 的复用检查此前只覆盖
		// 「音频已就绪」的启动路径，音频准备运行绕过了它）。预检查运行以
		// 取消收尾，页面提示复用现有成果；旧成果与妙记身份原样保留。
		_, completedErr := s.reusableRun(tx, episodeID, input)
		if completedErr == nil {
			update := tx.Model(&models.EpisodeProcessingRun{}).
				Where("id = ? AND status = ?", run.ID, models.ProcessingRunStatusQueued).
				Updates(map[string]any{
					"status":        models.ProcessingRunStatusCancelled,
					"error_code":    AudioReusedExistingArtifactCode,
					"error_message": "重取的音频与已完成成果内容一致，已复用现有成果，未重复上传。",
					"finished_at":   now,
					"updated_at":    now,
				})
			if update.Error != nil {
				return fmt.Errorf("close reused audio preparation run: %w", update.Error)
			}
			run = models.EpisodeProcessingRun{}
			return nil
		}
		if !errors.Is(completedErr, gorm.ErrRecordNotFound) {
			return fmt.Errorf("read reusable completed run: %w", completedErr)
		}
		update := tx.Model(&models.EpisodeProcessingRun{}).
			Where(
				"id = ? AND status = ? AND current_step = ?",
				run.ID,
				models.ProcessingRunStatusQueued,
				StepAudioPreparation,
			).
			Updates(map[string]any{
				"processing_key":   processingKey(episodeID, input.AudioDigest, input.PipelineVersion),
				"audio_digest":     input.AudioDigest,
				"pipeline_version": input.PipelineVersion,
				"current_step":     "",
				"next_attempt_at":  nil,
				"error_code":       "",
				"error_message":    "",
				"error_retryable":  false,
				"updated_at":       s.now().UTC(),
			})
		if update.Error != nil {
			return fmt.Errorf("complete audio preparation run: %w", update.Error)
		}
		if update.RowsAffected == 0 {
			run = models.EpisodeProcessingRun{}
			return nil
		}
		return loadProcessingRun(tx, run.ID, &run)
	})
	return run, run.ID != 0, err
}

func (s *Service) failAudioPreparation(
	ctx context.Context,
	episodeID uint,
	code string,
	message string,
	retryable bool,
) error {
	run, err := s.findAudioPreparationRun(ctx, episodeID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read audio preparation run: %w", err)
	}
	code = strings.TrimSpace(code)
	message = strings.TrimSpace(message)
	if code == "" {
		code = AudioErrorDownloadFailed
	}
	if message == "" {
		message = "episode audio preparation failed"
	}
	return s.failRun(ctx, run.ID, code, message, retryable, s.now().UTC())
}

func (s *Service) findAudioPreparationRun(ctx context.Context, episodeID uint) (models.EpisodeProcessingRun, error) {
	var run models.EpisodeProcessingRun
	err := s.db.WithContext(ctx).
		Where("episode_id = ? AND status = ? AND current_step = ?", episodeID, models.ProcessingRunStatusQueued, StepAudioPreparation).
		First(&run).Error
	return run, err
}

func (s *Service) listAudioPreparationRuns(
	ctx context.Context,
) ([]models.EpisodeProcessingRun, error) {
	runs := make([]models.EpisodeProcessingRun, 0)
	if err := s.db.WithContext(ctx).
		Where(
			"status = ? AND current_step = ?",
			models.ProcessingRunStatusQueued,
			StepAudioPreparation,
		).
		Order("created_at ASC, id ASC").
		Find(&runs).Error; err != nil {
		return nil, fmt.Errorf("list audio preparation runs: %w", err)
	}
	return runs, nil
}

func (s *Service) GetLatestEpisodeAudioAsset(
	ctx context.Context,
	episodeID uint,
) (models.EpisodeAudioAsset, error) {
	if episodeID == 0 {
		return models.EpisodeAudioAsset{}, ErrEpisodeNotFound
	}
	var episodeCount int64
	if err := s.db.WithContext(ctx).Model(&models.Episode{}).
		Where("id = ?", episodeID).
		Count(&episodeCount).Error; err != nil {
		return models.EpisodeAudioAsset{}, fmt.Errorf("check audio episode: %w", err)
	}
	if episodeCount == 0 {
		return models.EpisodeAudioAsset{}, ErrEpisodeNotFound
	}
	var asset models.EpisodeAudioAsset
	if err := s.db.WithContext(ctx).
		Where("episode_id = ?", episodeID).
		Order("created_at DESC, id DESC").
		First(&asset).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.EpisodeAudioAsset{}, ErrProcessingInputUnavailable
		}
		return models.EpisodeAudioAsset{}, fmt.Errorf("read episode audio asset: %w", err)
	}
	return asset, nil
}

func (s *Service) startResolvedEpisodeProcessing(
	ctx context.Context,
	request StartRequest,
	input ProcessingInput,
) (StartResult, error) {
	now := s.now().UTC()
	key := processingKey(request.EpisodeID, input.AudioDigest, input.PipelineVersion)
	var result StartResult

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var episodeCount int64
		if err := tx.Model(&models.Episode{}).
			Where("id = ?", request.EpisodeID).
			Count(&episodeCount).Error; err != nil {
			return fmt.Errorf("check processing episode: %w", err)
		}
		if episodeCount == 0 {
			return ErrEpisodeNotFound
		}

		var active models.EpisodeProcessingRun
		activeErr := tx.
			Where("episode_id = ? AND status IN ?", request.EpisodeID, models.ProcessingRunActiveStatuses).
			Order("created_at DESC, id DESC").
			First(&active).Error
		switch {
		case activeErr == nil:
			result = StartResult{Run: active, ReusedActive: true}
			return nil
		case !errors.Is(activeErr, gorm.ErrRecordNotFound):
			return fmt.Errorf("read active processing run: %w", activeErr)
		}

		if err := requireProcessingQueue(tx, request.EpisodeID, request.TriggerSource); err != nil {
			return err
		}

		if pending, err := unresolvedUpload(tx, request.EpisodeID); err != nil {
			return err
		} else if pending != nil {
			result = StartResult{Run: *pending, ReusedTerminal: true}
			return nil
		}

		if !request.Force {
			completed, completedErr := s.reusableRun(tx, request.EpisodeID, input)
			switch {
			case completedErr == nil:
				result = StartResult{Run: completed, ReusedSuccessful: true}
				return nil
			case !errors.Is(completedErr, gorm.ErrRecordNotFound):
				return fmt.Errorf("read reusable processing run: %w", completedErr)
			}

			// The engine owns bounded automatic retry for one processing run. Once
			// it reaches a terminal state, a later cron tick must not create a
			// fresh external request for the same audio/pipeline identity. That is
			// especially important for fail-closed unknown external write results.
			// The sole exception is a queued scheduled run that was skipped after
			// the episode left Focus: it has made no external request, so a later
			// return to Focus is eligible for a fresh scheduled run.
			if request.TriggerSource == models.ProcessingTriggerScheduled {
				var terminal models.EpisodeProcessingRun
				terminalErr := tx.
					Where(
						"episode_id = ? AND processing_key = ? AND (status = ? OR (status = ? AND error_code <> ?))",
						request.EpisodeID,
						key,
						models.ProcessingRunStatusFailed,
						models.ProcessingRunStatusCancelled,
						scheduledRunCancelledOutsideFocusCode,
					).
					Order("finished_at DESC, id DESC").
					First(&terminal).Error
				switch {
				case terminalErr == nil:
					result = StartResult{Run: terminal, ReusedTerminal: true}
					return nil
				case !errors.Is(terminalErr, gorm.ErrRecordNotFound):
					return fmt.Errorf("read terminal processing run: %w", terminalErr)
				}
			}
		}

		var previousRunID *uint
		if request.Force {
			var previous models.EpisodeProcessingRun
			previousErr := tx.
				Where("episode_id = ? AND processing_key = ?", request.EpisodeID, key).
				Order("created_at DESC, id DESC").
				First(&previous).Error
			switch {
			case previousErr == nil:
				previousRunID = &previous.ID
			case !errors.Is(previousErr, gorm.ErrRecordNotFound):
				return fmt.Errorf("read previous processing run: %w", previousErr)
			}
		}

		run := models.EpisodeProcessingRun{
			EpisodeID:       request.EpisodeID,
			ProcessingKey:   key,
			AudioDigest:     input.AudioDigest,
			PipelineVersion: input.PipelineVersion,
			TriggerSource:   request.TriggerSource,
			ScheduleRunID:   request.ScheduleRunID,
			Status:          models.ProcessingRunStatusQueued,
			PreviousRunID:   previousRunID,
			MaxAttempts:     s.retryPolicy.MaxAttempts,
			RetryDeadlineAt: now.Add(s.retryPolicy.MaxElapsed),
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if err := tx.Create(&run).Error; err != nil {
			if isUniqueConstraintError(err) {
				var concurrent models.EpisodeProcessingRun
				if queryErr := tx.
					Where("episode_id = ? AND status IN ?", request.EpisodeID, models.ProcessingRunActiveStatuses).
					Order("created_at DESC, id DESC").
					First(&concurrent).Error; queryErr == nil {
					result = StartResult{Run: concurrent, ReusedActive: true}
					return nil
				}
			}
			return fmt.Errorf("create processing run: %w", err)
		}
		if err := createScheduledProcessingItem(tx, request, run, now); err != nil {
			return err
		}
		result = StartResult{Run: run}
		return nil
	})
	return result, err
}

func (s *Service) findActiveRun(
	ctx context.Context,
	episodeID uint,
) (models.EpisodeProcessingRun, bool, error) {
	var active models.EpisodeProcessingRun
	err := s.db.WithContext(ctx).
		Where("episode_id = ? AND status IN ?", episodeID, models.ProcessingRunActiveStatuses).
		Order("created_at DESC, id DESC").
		First(&active).Error
	switch {
	case err == nil:
		return active, true, nil
	case errors.Is(err, gorm.ErrRecordNotFound):
		return models.EpisodeProcessingRun{}, false, nil
	default:
		return models.EpisodeProcessingRun{}, false, fmt.Errorf("read active processing run: %w", err)
	}
}

func requireProcessingEpisode(db *gorm.DB, episodeID uint, triggerSource string) error {
	var episodeCount int64
	if err := db.Model(&models.Episode{}).
		Where("id = ?", episodeID).
		Count(&episodeCount).Error; err != nil {
		return fmt.Errorf("check processing episode: %w", err)
	}
	if episodeCount == 0 {
		return ErrEpisodeNotFound
	}
	return requireProcessingQueue(db, episodeID, triggerSource)
}

func requireProcessingQueue(db *gorm.DB, episodeID uint, triggerSource string) error {
	queues := []string{models.QueueStateFocus}
	ineligible := ErrEpisodeNotFocused
	if triggerSource == models.ProcessingTriggerManual {
		queues = append(queues, models.QueueStateDone)
		ineligible = ErrEpisodeNotEligible
	}
	var count int64
	if err := db.Model(&models.EpisodeTriageDecision{}).
		Where("episode_id = ? AND queue_state IN ?", episodeID, queues).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check episode processing eligibility: %w", err)
	}
	if count == 0 {
		return ineligible
	}
	return nil
}

// EarlierUnconfirmedUpload is a read-only reference. It does not grant retry
// permission on a completed run or expose an external file or minutes token.
type EarlierUnconfirmedUpload struct {
	RunID uint   `json:"run_id"`
	Stage string `json:"stage"`
}

type RunDetail struct {
	EarlierUnconfirmedUpload *EarlierUnconfirmedUpload   `json:"earlier_unconfirmed_upload,omitempty"`
	Events                   []models.ProcessingRunEvent `json:"events"`
	Run                      models.EpisodeProcessingRun `json:"run"`
	Artifact                 *models.EpisodeArtifactSet  `json:"artifact,omitempty"`
	CurrentArtifact          *models.EpisodeArtifactSet  `json:"current_artifact,omitempty"`
	Deliveries               []models.KnowledgeDelivery  `json:"deliveries"`
	ExternalResultUnresolved bool                        `json:"external_result_unresolved"`
	FeishuRetryStep          string                      `json:"feishu_retry_step,omitempty"`
	ActionSuggestion         string                      `json:"action_suggestion,omitempty"`
}

func (s *Service) GetProcessingRun(ctx context.Context, runID uint) (RunDetail, error) {
	run, err := s.getRunModel(ctx, runID)
	if err != nil {
		return RunDetail{}, err
	}
	if err := s.hydratePartProgress(ctx, &run); err != nil {
		return RunDetail{}, err
	}
	detail := RunDetail{Run: run, Deliveries: []models.KnowledgeDelivery{}}
	if err := s.db.WithContext(ctx).Where("run_id = ?", runID).
		Order("occurred_at DESC, id DESC").Find(&detail.Events).Error; err != nil {
		return RunDetail{}, fmt.Errorf("read processing events: %w", err)
	}
	detail.ExternalResultUnresolved, err = externalResultUnresolved(
		s.db.WithContext(ctx),
		run,
	)
	if err != nil {
		return RunDetail{}, fmt.Errorf("check external processing result: %w", err)
	}
	if detail.ExternalResultUnresolved && s.feishuRetry != nil {
		_, state, retryErr := feishuRetryState(s.db.WithContext(ctx), run)
		switch {
		case retryErr == nil:
			detail.FeishuRetryStep = state.Phase
		case !errors.Is(retryErr, ErrRetryUnsafe):
			return RunDetail{}, retryErr
		}
	}
	detail.ActionSuggestion = processingActionSuggestion(
		run,
		detail.ExternalResultUnresolved,
	)

	var artifact models.EpisodeArtifactSet
	artifactErr := s.db.WithContext(ctx).Where("run_id = ?", runID).First(&artifact).Error
	switch {
	case artifactErr == nil:
		if err := s.hydrateArtifactCapabilities(ctx, &artifact); err != nil {
			return RunDetail{}, err
		}
		detail.Artifact = &artifact
		if err := s.db.WithContext(ctx).
			Where("artifact_set_id = ?", artifact.ID).
			Order("created_at ASC, id ASC").
			Find(&detail.Deliveries).Error; err != nil {
			return RunDetail{}, fmt.Errorf("list processing deliveries: %w", err)
		}
	case !errors.Is(artifactErr, gorm.ErrRecordNotFound):
		return RunDetail{}, fmt.Errorf("read processing artifact: %w", artifactErr)
	}
	var currentArtifact models.EpisodeArtifactSet
	currentArtifactErr := s.db.WithContext(ctx).
		Where("episode_id = ? AND is_current = ?", run.EpisodeID, true).
		Order("created_at DESC, id DESC").
		First(&currentArtifact).Error
	switch {
	case currentArtifactErr == nil:
		if err := s.hydrateArtifactCapabilities(ctx, &currentArtifact); err != nil {
			return RunDetail{}, err
		}
		detail.CurrentArtifact = &currentArtifact
		// A newer readable artifact cannot resolve an older external write.
		if run.Status == models.ProcessingRunStatusCompleted && currentArtifact.RunID == run.ID {
			prior, err := unresolvedUpload(s.db.WithContext(ctx), run.EpisodeID)
			if err != nil {
				return RunDetail{}, err
			}
			if prior != nil && prior.ID < run.ID {
				stage := "unknown"
				switch prior.ErrorCode {
				case "lark_drive_result_unknown":
					stage = "drive"
				case "lark_minutes_result_unknown":
					stage = "minutes"
				}
				detail.EarlierUnconfirmedUpload = &EarlierUnconfirmedUpload{RunID: prior.ID, Stage: stage}
			}
		}
	case !errors.Is(currentArtifactErr, gorm.ErrRecordNotFound):
		return RunDetail{}, fmt.Errorf("read current episode artifact: %w", currentArtifactErr)
	}
	return detail, nil
}

func processingActionSuggestion(
	run models.EpisodeProcessingRun,
	externalResultUnresolved bool,
) string {
	switch run.ErrorCode {
	case TranscriptTimelineOutOfRangeCode:
		return "逐字稿时间戳超出实测音频范围，已阻止发布；请核对妙记逐字稿后重新同步。"
	case AudioReusedExistingArtifactCode:
		return "重取的音频与已完成成果内容一致，已复用现有成果；无需重复加工。"
	case AudioDurationUnresolvedCode:
		return "两次获取的音频实测时长均明显短于节目标注，已暂停；请确认来源完整后重新检查。"
	case AudioDurationSuspiciousCode:
		return "实测时长明显偏短，正在复核；无需手动重试。"
	case AudioErrorBadContentRepeated:
		return "两次获取的音频内容相同且都无法使用，已停止自动重取；请检查来源后重新发起，或稍后再试。"
	case AudioErrorHTTPStatus:
		return "音频来源拒绝访问或文件已下架，请检查原音频链接。"
	case AudioErrorFormatUnsupported, AudioErrorContentTypeInvalid:
		return "音频来源返回了不支持的格式，请检查原音频链接。"
	case "audio_not_ready", "audio_digest_mismatch":
		return "请重新准备受管音频后再开始加工。"
	case "lark_cli_unavailable":
		return "请检查生产机上的 lark-cli 安装。"
	case "lark_auth_expired":
		return "飞书用户授权不可用。重新授权后，可从失败的步骤继续转写。"
	case driveUploadAuthorizationUnavailable:
		return "暂时无法验证飞书用户授权，音频尚未上传。请检查连接或飞书登录后重试。"
	case "lark_permission_denied":
		return "请补齐飞书云空间与妙记所需的用户权限后重试。"
	case "lark_result_unknown", "lark_drive_result_unknown", "lark_minutes_result_unknown", "external_result_unknown":
		if !externalResultUnresolved {
			return "已核对飞书结果并发起后续任务。"
		}
		return "请先在飞书确认远端资源是否已创建；系统不会自动重复上传。"
	case cancellationExternalResultUnknown:
		if !externalResultUnresolved {
			return "飞书逐字稿已完整保存，可重新转写。"
		}
		return "请先在飞书确认转写是否仍在继续或远端资源是否已创建；确认前不可重新加工。"
	case cancellationRuntimeResultUnknown:
		return "请确认本地 Codex Runtime 已停止后再重新加工。"
	case "runtime_unavailable", "runtime_error":
		return "请检查本地 Codex Runtime 后重试，已完成的逐字稿会继续复用。"
	case "transcript_empty", "empty_transcript":
		return "请等待飞书转写完成或检查妙记产物后重试。"
	case externalWaitTimeoutCode:
		return "请检查飞书妙记是否已生成完整纪要与逐字稿，确认后重试转写。"
	}
	if isMinutesEnrichmentResyncError(run.ErrorCode) {
		return "可重新同步同一条妙记，不会重复上传音频或新建妙记。"
	}
	switch run.ErrorCode {
	case artifactPublicReadLimitExceededCode:
		return "生成产物超过公开读取上限；请缩短音频或确认妙记内容后重新转写。"
	case artifactTextInvalidCode:
		return "生成产物不是有效文本；请确认妙记内容后重新转写。"
	}
	if strings.HasPrefix(run.ErrorCode, "audio_") {
		if run.ErrorRetryable {
			return "请检查音频来源或本机存储后从准备阶段重试。"
		}
		return "请修正音频来源、格式、大小或时长后重试。"
	}
	if run.ErrorRetryable {
		return "当前检查点可安全重试。"
	}
	return ""
}

func (s *Service) GetArtifactContent(
	ctx context.Context,
	artifactSetID uint,
	kind string,
) (ArtifactContent, error) {
	if artifactSetID == 0 {
		return ArtifactContent{}, ErrInvalidArtifact
	}
	if s.artifactReader == nil {
		return ArtifactContent{}, ErrInvalidArtifact
	}
	var artifact models.EpisodeArtifactSet
	if err := s.db.WithContext(ctx).First(&artifact, artifactSetID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ArtifactContent{}, ErrArtifactNotFound
		}
		return ArtifactContent{}, fmt.Errorf("read artifact set: %w", err)
	}
	content, err := s.artifactReader.ReadText(ctx, artifact, kind)
	if err != nil {
		return ArtifactContent{}, err
	}
	if kind == "transcript" {
		view, readErr := ReadingTranscript(ctx, s.db, artifact, content)
		if readErr != nil {
			if ctx.Err() != nil {
				return ArtifactContent{}, ctx.Err()
			}
			view = independentSpeakers(content)
		}
		content = view
		matchingAudio, hasAudio := s.matchingManagedAudio(ctx, artifact)
		content.MediaAvailable = hasAudio
		if hasAudio && matchingAudio.DurationSeconds > 0 {
			durationSeconds := matchingAudio.DurationSeconds
			content.AudioDurationSeconds = &durationSeconds
		}
		if !hasAudio && artifact.IsCurrent && s.audioPreparer != nil {
			if _, err := monoLink(s.db.WithContext(ctx), artifact.EpisodeID, artifact.AudioSHA256); err == nil {
				content.AudioRecovery = s.sourceDownloadStatus(ctx, artifact)
				return content, nil
			}
		}
		if s.audioRecovery != nil {
			recovery, recoveryErr := s.audioRecovery.Summary(ctx, artifact)
			if recoveryErr != nil {
				// Recovery state is supplementary to the immutable transcript. A
				// transient state-store failure must not make an already readable
				// document disappear from the API.
				content.AudioRecovery = &AudioRecoverySummary{
					ErrorCode:    AudioRecoveryErrorUnavailable,
					ErrorMessage: "音频恢复状态暂时不可用",
				}
			} else {
				content.AudioRecovery = &recovery
			}
		}
	}
	return content, nil
}

func (s *Service) GetArtifactMedia(
	ctx context.Context,
	artifactSetID uint,
	mediaID string,
) (ArtifactMedia, error) {
	if artifactSetID == 0 || !mediaIDPattern.MatchString(mediaID) {
		return ArtifactMedia{}, ErrInvalidArtifact
	}
	reader, ok := s.artifactReader.(ArtifactMediaReader)
	if !ok || s.artifactReader == nil {
		return ArtifactMedia{}, ErrInvalidArtifact
	}
	var artifact models.EpisodeArtifactSet
	if err := s.db.WithContext(ctx).First(&artifact, artifactSetID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ArtifactMedia{}, ErrArtifactNotFound
		}
		return ArtifactMedia{}, fmt.Errorf("read artifact set for media: %w", err)
	}
	return reader.ReadMedia(ctx, artifact, mediaID)
}

func (s *Service) RequestArtifactAudioRecovery(
	ctx context.Context,
	artifactSetID uint,
) (AudioRecoveryEnqueueResult, error) {
	if artifactSetID == 0 {
		return AudioRecoveryEnqueueResult{}, ErrInvalidArtifact
	}
	if s.audioRecovery == nil {
		return AudioRecoveryEnqueueResult{}, ErrAudioRecoveryUnavailable
	}
	var artifact models.EpisodeArtifactSet
	if err := s.db.WithContext(ctx).First(&artifact, artifactSetID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AudioRecoveryEnqueueResult{}, ErrArtifactNotFound
		}
		return AudioRecoveryEnqueueResult{}, fmt.Errorf("read artifact for audio recovery: %w", err)
	}
	return s.audioRecovery.Enqueue(ctx, artifact.ID)
}

func (s *Service) GetArtifactAudio(
	ctx context.Context,
	artifactSetID uint,
) (ReadyAudio, error) {
	if artifactSetID == 0 {
		return ReadyAudio{}, ErrInvalidArtifact
	}
	var artifact models.EpisodeArtifactSet
	if err := s.db.WithContext(ctx).First(&artifact, artifactSetID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ReadyAudio{}, ErrArtifactNotFound
		}
		return ReadyAudio{}, fmt.Errorf("read artifact set for audio: %w", err)
	}
	if !sha256Pattern.MatchString(artifact.AudioSHA256) {
		return ReadyAudio{}, ErrInvalidArtifact
	}
	if s.audioPreparer == nil {
		return ReadyAudio{}, ErrArtifactAudioUnavailable
	}
	audio, err := s.artifactRecording(ctx, artifact)
	if err != nil {
		var audioErr *AudioStoreError
		if errors.As(err, &audioErr) &&
			audioErr.Code == AudioErrorReadyFileMismatch {
			return ReadyAudio{}, ErrArtifactAudioMismatch
		}
		currentAudio, currentErr := s.audioPreparer.ResolveReadyAudio(
			ctx,
			artifact.EpisodeID,
		)
		if errors.As(currentErr, &audioErr) &&
			audioErr.Code == AudioErrorReadyFileMismatch {
			return ReadyAudio{}, ErrArtifactAudioMismatch
		}
		if currentErr == nil && currentAudio.SHA256 != artifact.AudioSHA256 {
			return ReadyAudio{}, ErrArtifactAudioMismatch
		}
		return ReadyAudio{}, fmt.Errorf("%w: managed audio could not be resolved", ErrArtifactAudioUnavailable)
	}
	if !isBrowserPlayableMediaType(audio.MediaType) {
		return ReadyAudio{}, ErrArtifactAudioUnavailable
	}
	return audio, nil
}

func (s *Service) hydrateArtifactCapabilities(
	ctx context.Context,
	artifact *models.EpisodeArtifactSet,
) error {
	if artifact == nil {
		return nil
	}
	artifact.Capabilities = models.EpisodeArtifactCapabilities{
		MinutesSummary:     sha256Pattern.MatchString(artifact.MinutesSummarySHA256),
		Transcript:         artifact.HasTranscript(),
		StructuredTimeline: sha256Pattern.MatchString(artifact.TranscriptTimelineSHA256),
		LegacyEpisodeNotes: sha256Pattern.MatchString(artifact.NotesSHA256),
	}
	if !sha256Pattern.MatchString(artifact.AudioSHA256) {
		return nil
	}
	_, artifact.Capabilities.MatchingAudio = s.matchingManagedAudio(ctx, *artifact)
	return nil
}

func (s *Service) matchingManagedAudio(
	ctx context.Context,
	artifact models.EpisodeArtifactSet,
) (ReadyAudio, bool) {
	if s.audioPreparer == nil ||
		!sha256Pattern.MatchString(artifact.AudioSHA256) {
		return ReadyAudio{}, false
	}
	audio, err := s.artifactRecording(ctx, artifact)
	if err != nil || !isBrowserPlayableMediaType(audio.MediaType) {
		return ReadyAudio{}, false
	}
	return audio, true
}

func isBrowserPlayableMediaType(mediaType string) bool {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "audio/aac",
		"audio/mp3",
		"audio/mp4",
		"audio/mpeg",
		"audio/ogg",
		"audio/vnd.wave",
		"audio/wav",
		"audio/wave",
		"audio/x-aac",
		"audio/x-m4a",
		"audio/x-mp3",
		"audio/x-wav",
		"application/ogg":
		return true
	default:
		return false
	}
}

func (s *Service) ListEpisodeProcessingRuns(
	ctx context.Context,
	episodeID uint,
) ([]models.EpisodeProcessingRun, error) {
	var episodeCount int64
	if err := s.db.WithContext(ctx).Model(&models.Episode{}).
		Where("id = ?", episodeID).
		Count(&episodeCount).Error; err != nil {
		return nil, fmt.Errorf("check processing episode: %w", err)
	}
	if episodeCount == 0 {
		return nil, ErrEpisodeNotFound
	}
	runs := make([]models.EpisodeProcessingRun, 0)
	if err := s.db.WithContext(ctx).
		Where("episode_id = ?", episodeID).
		Order("created_at DESC, id DESC").
		Find(&runs).Error; err != nil {
		return nil, fmt.Errorf("list episode processing runs: %w", err)
	}
	return runs, nil
}

func (s *Service) listRunnableRunIDs(
	ctx context.Context,
	now time.Time,
	externalPollInterval time.Duration,
	limit int,
) ([]uint, error) {
	if limit < 1 {
		limit = 1
	}
	pollBefore := now.Add(-externalPollInterval)
	var runIDs []uint
	err := s.db.WithContext(ctx).
		Model(&models.EpisodeProcessingRun{}).
		Select("id").
		Where(
			`(status = ? AND current_step <> ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?))
			 OR
			 (status = ? AND (
			   (next_attempt_at IS NOT NULL AND next_attempt_at <= ?)
			   OR
			   (next_attempt_at IS NULL AND updated_at <= ?)
			))`,
			models.ProcessingRunStatusQueued,
			StepAudioPreparation,
			now,
			models.ProcessingRunStatusWaitingExternal,
			now,
			pollBefore,
		).
		Order("created_at ASC, id ASC").
		Limit(limit).
		Pluck("id", &runIDs).Error
	if err != nil {
		return nil, fmt.Errorf("list runnable processing runs: %w", err)
	}
	return runIDs, nil
}

// cancelQueuedScheduledRunOutsideFocus closes a scheduled run only while it
// is still queued. Once a run has started, moving the episode out of Focus
// must not implicitly cancel its in-flight work.
func (s *Service) cancelQueuedScheduledRunOutsideFocus(
	ctx context.Context,
	runID uint,
) (models.EpisodeProcessingRun, error) {
	var run models.EpisodeProcessingRun
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := loadProcessingRun(tx, runID, &run); err != nil {
			return err
		}
		return s.cancelQueuedScheduledRunOutsideFocusTx(tx, &run)
	})
	return run, err
}

// cancelQueuedScheduledRunOutsideFocusTx is deliberately called from the
// queued-run claim transaction as well as the preflight path. The preflight
// check improves observability, but only this transaction closes the race
// between the final Focus check and changing queued into running.
func (s *Service) cancelQueuedScheduledRunOutsideFocusTx(
	tx *gorm.DB,
	run *models.EpisodeProcessingRun,
) error {
	if run.Status != models.ProcessingRunStatusQueued ||
		run.TriggerSource != models.ProcessingTriggerScheduled {
		return nil
	}
	var focusCount int64
	if err := tx.Model(&models.EpisodeTriageDecision{}).
		Where("episode_id = ? AND queue_state = ?", run.EpisodeID, models.QueueStateFocus).
		Count(&focusCount).Error; err != nil {
		return fmt.Errorf("recheck scheduled Focus eligibility: %w", err)
	}
	if focusCount > 0 {
		return nil
	}
	now := s.now().UTC()
	update := tx.Model(&models.EpisodeProcessingRun{}).
		Where("id = ? AND status = ?", run.ID, models.ProcessingRunStatusQueued).
		Updates(map[string]any{
			"status":          models.ProcessingRunStatusCancelled,
			"current_step":    "",
			"cancelled_at":    now,
			"finished_at":     now,
			"next_attempt_at": nil,
			"error_code":      scheduledRunCancelledOutsideFocusCode,
			"error_message":   "episode left Focus before scheduled processing began",
			"error_retryable": false,
			"updated_at":      now,
		})
	if update.Error != nil {
		return fmt.Errorf("cancel queued scheduled processing run: %w", update.Error)
	}
	if update.RowsAffected == 0 {
		return loadProcessingRun(tx, run.ID, run)
	}
	if run.ScheduleRunID != nil {
		itemUpdate := tx.Model(&models.ProcessingScheduleItem{}).
			Where(
				"schedule_run_id = ? AND episode_id = ? AND processing_run_id = ? AND outcome = ?",
				*run.ScheduleRunID,
				run.EpisodeID,
				run.ID,
				models.ProcessingScheduleItemOutcomeStarted,
			).
			Updates(map[string]any{
				"outcome":    models.ProcessingScheduleItemOutcomeSkipped,
				"reason":     scheduleSkipNotFocused,
				"updated_at": now,
			})
		if itemUpdate.Error != nil {
			return fmt.Errorf("record skipped scheduled processing item: %w", itemUpdate.Error)
		}
		if itemUpdate.RowsAffected > 0 {
			if err := tx.Model(&models.ProcessingScheduleRun{}).
				Where("id = ?", *run.ScheduleRunID).
				Updates(map[string]any{
					"started_count": gorm.Expr("CASE WHEN started_count > 0 THEN started_count - 1 ELSE 0 END"),
					"skipped_count": gorm.Expr("skipped_count + 1"),
					"updated_at":    now,
				}).Error; err != nil {
				return fmt.Errorf("update scheduled processing counts: %w", err)
			}
		}
	}
	return loadProcessingRun(tx, run.ID, run)
}

func (s *Service) CancelProcessingRun(
	ctx context.Context,
	runID uint,
) (models.EpisodeProcessingRun, error) {
	now := s.now().UTC()
	var run models.EpisodeProcessingRun
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := loadProcessingRun(tx, runID, &run); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRunNotFound
			}
			return fmt.Errorf("read processing run: %w", err)
		}
		if models.IsProcessingRunTerminal(run.Status) {
			return nil
		}
		update := tx.Model(&models.EpisodeProcessingRun{}).
			Where("id = ? AND status IN ?", runID, models.ProcessingRunActiveStatuses).
			Updates(map[string]any{
				"status":          models.ProcessingRunStatusCancelled,
				"current_step":    "",
				"cancelled_at":    now,
				"finished_at":     now,
				"next_attempt_at": nil,
				"error_code":      "",
				"error_message":   "",
				"error_retryable": false,
				"updated_at":      now,
			})
		if update.Error != nil {
			return fmt.Errorf("cancel processing run: %w", update.Error)
		}
		if run.CurrentStep == StepAudioPreparation && run.NextAttemptAt != nil {
			if err := tx.Model(&models.EpisodeAudioAsset{}).
				Where("episode_id = ? AND status = ?", run.EpisodeID, models.EpisodeAudioAssetStatusQueued).
				Updates(map[string]any{
					"status":     models.EpisodeAudioAssetStatusFailed,
					"updated_at": now,
				}).Error; err != nil {
				return fmt.Errorf("cancel pending audio download: %w", err)
			}
		}
		if err := loadProcessingRun(tx, runID, &run); err != nil {
			return fmt.Errorf("reload cancelled processing run: %w", err)
		}
		return nil
	})
	return run, err
}

func (s *Service) recordCancellationNotice(
	ctx context.Context,
	runID uint,
	code string,
	message string,
) (models.EpisodeProcessingRun, error) {
	code = strings.TrimSpace(code)
	message = strings.TrimSpace(message)
	if code == "" || message == "" {
		return models.EpisodeProcessingRun{}, fmt.Errorf("cancellation notice is incomplete")
	}
	update := s.db.WithContext(ctx).
		Model(&models.EpisodeProcessingRun{}).
		Where("id = ? AND status = ?", runID, models.ProcessingRunStatusCancelled).
		Updates(map[string]any{
			"error_code":      code,
			"error_message":   message,
			"error_retryable": false,
			"updated_at":      s.now().UTC(),
		})
	if update.Error != nil {
		return models.EpisodeProcessingRun{}, fmt.Errorf("record cancellation notice: %w", update.Error)
	}
	run, err := s.getRunModel(ctx, runID)
	if err != nil {
		return models.EpisodeProcessingRun{}, err
	}
	if run.Status != models.ProcessingRunStatusCancelled {
		return run, fmt.Errorf("processing run %d is no longer cancelled", runID)
	}
	return run, nil
}

func needsMinuteReread(code string) bool {
	switch code {
	case transcriptTimelineInvalidCode, "stored_transcript_unavailable", "stored_summary_unavailable":
		return true
	default:
		return false
	}
}

func shouldRestartTranscriptionOnRetry(
	run models.EpisodeProcessingRun,
	checkpoint models.ProcessingCheckpoint,
) (bool, error) {
	if !usesNativeMinutesPipeline(run.PipelineVersion) {
		return false, nil
	}
	if needsMinuteReread(run.ErrorCode) {
		state, err := decodeFeishuCheckpoint(json.RawMessage(checkpoint.StateJSON))
		if checkpoint.Adapter != feishuMinutesAdapterName || checkpoint.AdapterVersion != feishuMinutesAdapterVersion {
			// 旧格式不一定能恢复，但已有外部凭据时不能把它当成从未发送。
			if state.MinuteToken != "" || state.FileToken != "" || len(state.Parts) > 0 {
				return false, ErrRetryUnsafe
			}
			return true, nil
		}
		if !checkpointIsValid(checkpoint) || err != nil || state.AudioDigest != run.AudioDigest {
			return false, ErrRetryUnsafe
		}
		if len(state.Parts) > 0 {
			return false, nil
		}
		// 只允许重读原音频已创建的妙记，本地副本丢失不能触发重新上传。
		minuteExists := larkTokenPattern.MatchString(state.MinuteToken) &&
			(state.Phase == feishuPhaseMinutesCreated ||
				state.Phase == feishuPhaseMinutesEnrichment ||
				state.Phase == feishuPhaseTranscriptStored)
		if !minuteExists {
			return false, ErrRetryUnsafe
		}
		return false, nil
	}
	switch run.ErrorCode {
	case artifactPublicReadLimitExceededCode, artifactTextInvalidCode:
		if checkpoint.Adapter == feishuMinutesAdapterName {
			if c, err := decodeFeishuCheckpoint([]byte(checkpoint.StateJSON)); err == nil && len(c.Parts) > 0 {
				return false, nil
			}
		}
		return true, nil
	default:
		return false, nil
	}
}

func shouldResetFeishuEnrichmentOnRetry(
	run models.EpisodeProcessingRun,
	checkpoint models.ProcessingCheckpoint,
) (bool, error) {
	if needsMinuteReread(run.ErrorCode) || isMinutesEnrichmentResyncError(run.ErrorCode) {
		return true, nil
	}
	if !isMinutesEnrichmentCredentialError(run.ErrorCode) ||
		checkpoint.Adapter != feishuMinutesAdapterName {
		return false, nil
	}
	state, err := decodeFeishuCheckpoint(json.RawMessage(checkpoint.StateJSON))
	if err != nil {
		return false, err
	}
	return state.Phase == feishuPhaseMinutesEnrichment, nil
}

// All launch paths must return the existing unresolved run, including
// stale manual pages and requests with a different pipeline or force flag.
// The checked recovery path can reconcile its own source in the same transaction.
func unresolvedUpload(db *gorm.DB, episodeID uint) (*models.EpisodeProcessingRun, error) {
	var candidates []models.EpisodeProcessingRun
	err := db.Where("episode_id = ? AND status IN ? AND (error_code IN ? OR error_code = ?)", episodeID,
		[]string{models.ProcessingRunStatusFailed, models.ProcessingRunStatusCancelled}, unresolvedExternalResultCodes(), "interrupted_by_restart").
		Order("finished_at DESC, id DESC").Find(&candidates).Error
	if err != nil {
		return nil, fmt.Errorf("read unresolved processing result: %w", err)
	}
	for _, candidate := range candidates {
		if err := classifyInterruptedUpload(db, &candidate); err != nil {
			return nil, err
		}
		unknown, err := externalResultUnresolved(db, candidate)
		if err != nil {
			return nil, fmt.Errorf("check unresolved processing result: %w", err)
		}
		if unknown {
			return &candidate, nil
		}
	}
	return nil, nil
}

func unresolvedExternalResultCodes() []string {
	return []string{
		"lark_result_unknown",
		"lark_drive_result_unknown",
		"lark_minutes_result_unknown",
		"external_result_unknown",
		cancellationExternalResultUnknown,
	}
}

func externalResultUnresolved(
	db *gorm.DB,
	run models.EpisodeProcessingRun,
) (bool, error) {
	isExternalResultCode := false
	for _, code := range unresolvedExternalResultCodes() {
		if run.ErrorCode == code {
			isExternalResultCode = true
			break
		}
	}
	if !isExternalResultCode {
		return false, nil
	}
	if run.ErrorCode != cancellationExternalResultUnknown {
		_, state, err := feishuRetryState(db, run)
		if errors.Is(err, ErrRetryUnsafe) {
			return true, nil
		}
		return !state.RemoteResultReconciled, err
	}

	var checkpoint models.ProcessingCheckpoint
	err := db.
		Where("run_id = ? AND step = ?", run.ID, StepTranscription).
		First(&checkpoint).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return true, nil
	case err != nil:
		return false, err
	default:
		return !checkpointIsValid(checkpoint) ||
			checkpoint.Status != ExternalProgressCompleted, nil
	}
}

func (s *Service) RetryProcessingRun(
	ctx context.Context,
	sourceRunID uint,
) (StartResult, error) {
	return s.RetryProcessingRunWithResolution(ctx, sourceRunID, nil)
}

func (s *Service) RetryProcessingRunWithResolution(
	ctx context.Context,
	sourceRunID uint,
	resolution *FeishuRetryResolution,
) (StartResult, error) {
	source, err := s.getRunModel(ctx, sourceRunID)
	if err != nil {
		return StartResult{}, err
	}
	if source.Status != models.ProcessingRunStatusFailed &&
		source.Status != models.ProcessingRunStatusCancelled {
		return StartResult{}, ErrRetryUnsafe
	}
	if resolution == nil && strings.Contains(source.ErrorCode, "result_unknown") {
		if source.ErrorCode != cancellationExternalResultUnknown {
			return StartResult{}, ErrRetryUnsafe
		}
		unresolved, unresolvedErr := externalResultUnresolved(
			s.db.WithContext(ctx),
			source,
		)
		if unresolvedErr != nil {
			return StartResult{}, unresolvedErr
		}
		if unresolved {
			return StartResult{}, ErrRetryUnsafe
		}
	}
	if active, found, err := s.findActiveRun(ctx, source.EpisodeID); err != nil {
		return StartResult{}, err
	} else if found {
		return StartResult{Run: active, ReusedActive: true}, nil
	}
	if err := requireProcessingEpisode(s.db.WithContext(ctx), source.EpisodeID, models.ProcessingTriggerManual); err != nil {
		return StartResult{}, err
	}
	if s.inputResolver == nil {
		return StartResult{}, ErrProcessingInputUnavailable
	}
	input, err := s.inputResolver.ResolveProcessingInput(ctx, source.EpisodeID)
	if err != nil {
		if s.audioPreparer != nil && strings.HasPrefix(source.ErrorCode, "audio_") {
			queued, queueErr := s.audioPreparer.Enqueue(ctx, source.EpisodeID)
			if queueErr != nil {
				return StartResult{}, queueErr
			}
			if !queued.ReusedReady {
				retryRequest := StartRequest{
					EpisodeID:     source.EpisodeID,
					TriggerSource: models.ProcessingTriggerManual,
				}
				return s.startAudioPreparationRun(
					ctx,
					retryRequest,
					queued,
					&source.ID,
				)
			}
		}
		return StartResult{}, ErrProcessingInputUnavailable
	}
	input, err = normalizeProcessingInput(input)
	if err != nil {
		return StartResult{}, err
	}
	key := processingKey(source.EpisodeID, input.AudioDigest, input.PipelineVersion)
	if input.AudioDigest != source.AudioDigest || (resolution == nil && key != source.ProcessingKey) {
		return StartResult{}, ErrRetryUnsafe
	}

	var checkedCheckpoint models.ProcessingCheckpoint
	var reconciledSourceState []byte
	var resolvedState []byte
	if resolution != nil {
		if s.feishuRetry == nil {
			return StartResult{}, ErrRetryUnsafe
		}
		stored, state, err := feishuRetryState(s.db.WithContext(ctx), source)
		if err != nil {
			return StartResult{}, err
		}
		sourceState := state
		sourceState.RemoteResultReconciled = true
		reconciledSourceState, err = encodeFeishuCheckpoint(sourceState)
		if err != nil {
			return StartResult{}, err
		}
		state.RemoteResultReconciled = false
		state, err = s.feishuRetry.resolveRetry(ctx, source.EpisodeID, state, *resolution)
		if err != nil {
			return StartResult{}, err
		}
		resolvedState, err = encodeFeishuCheckpoint(state)
		if err != nil {
			return StartResult{}, err
		}
		checkedCheckpoint = stored
	}

	now := s.now().UTC()
	var result StartResult
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := loadProcessingRun(tx, sourceRunID, &source); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRunNotFound
			}
			return err
		}
		if source.Status != models.ProcessingRunStatusFailed &&
			source.Status != models.ProcessingRunStatusCancelled {
			return ErrRetryUnsafe
		}
		var active models.EpisodeProcessingRun
		activeErr := tx.
			Where("episode_id = ? AND status IN ?", source.EpisodeID, models.ProcessingRunActiveStatuses).
			Order("created_at DESC, id DESC").
			First(&active).Error
		switch {
		case activeErr == nil:
			result = StartResult{Run: active, ReusedActive: true}
			return nil
		case !errors.Is(activeErr, gorm.ErrRecordNotFound):
			return activeErr
		}
		if err := requireProcessingQueue(tx, source.EpisodeID, models.ProcessingTriggerManual); err != nil {
			return err
		}
		if resolution != nil {
			var latest models.EpisodeProcessingRun
			if err := tx.Where("episode_id = ?", source.EpisodeID).Order("created_at DESC, id DESC").First(&latest).Error; err != nil {
				return err
			}
			if latest.ID != source.ID {
				if latest.Status == models.ProcessingRunStatusCompleted && latest.PreviousRunID != nil && *latest.PreviousRunID == source.ID {
					result = StartResult{Run: latest, ReusedSuccessful: true}
					return nil
				}
				return ErrRetryUnsafe
			}
		}

		var checkpoint models.ProcessingCheckpoint
		checkpointErr := tx.
			Where("run_id = ? AND step = ?", sourceRunID, StepTranscription).
			First(&checkpoint).Error
		restartTranscription, restartErr := shouldRestartTranscriptionOnRetry(source, checkpoint)
		if restartErr != nil {
			return restartErr
		}
		switch {
		case checkpointErr == nil:
			if !restartTranscription && !checkpointIsValid(checkpoint) {
				return ErrRetryUnsafe
			}
			if resolution != nil {
				if checkpoint.ID != checkedCheckpoint.ID || checkpoint.StateHash != checkedCheckpoint.StateHash {
					return ErrRetryUnsafe
				}
				// Reconciliation and the successor are committed together. Keep
				// the original phase and error for the failed run's history.
				sourceHash := sha256.Sum256(reconciledSourceState)
				marked := tx.Model(&models.ProcessingCheckpoint{}).
					Where("id = ? AND state_hash = ?", checkpoint.ID, checkpoint.StateHash).
					Updates(map[string]any{
						"state_json": string(reconciledSourceState),
						"state_hash": hex.EncodeToString(sourceHash[:]),
						"updated_at": now,
					})
				if marked.Error != nil {
					return marked.Error
				}
				if marked.RowsAffected != 1 {
					return ErrRetryUnsafe
				}
				hash := sha256.Sum256(resolvedState)
				checkpoint.StateJSON = string(resolvedState)
				checkpoint.StateHash = hex.EncodeToString(hash[:])
			}
		case errors.Is(checkpointErr, gorm.ErrRecordNotFound):
			if resolution != nil || (!restartTranscription &&
				!source.ErrorRetryable &&
				source.Status != models.ProcessingRunStatusCancelled) {
				return ErrRetryUnsafe
			}
		default:
			return checkpointErr
		}

		if pending, err := unresolvedUpload(tx, source.EpisodeID); err != nil {
			return err
		} else if pending != nil {
			return ErrRetryUnsafe
		}

		retry := models.EpisodeProcessingRun{
			EpisodeID:       source.EpisodeID,
			ProcessingKey:   key,
			AudioDigest:     input.AudioDigest,
			PipelineVersion: input.PipelineVersion,
			TriggerSource:   models.ProcessingTriggerManual,
			Status:          models.ProcessingRunStatusQueued,
			PreviousRunID:   &source.ID,
			MaxAttempts:     s.retryPolicy.MaxAttempts,
			RetryDeadlineAt: now.Add(s.retryPolicy.MaxElapsed),
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if err := tx.Create(&retry).Error; err != nil {
			return fmt.Errorf("create processing retry: %w", err)
		}
		if checkpointErr == nil && !restartTranscription {
			resetEnrichment, resetErr := shouldResetFeishuEnrichmentOnRetry(
				source,
				checkpoint,
			)
			if resetErr != nil {
				return ErrRetryUnsafe
			}
			if resetEnrichment {
				var reset models.ProcessingCheckpoint
				var resetErr error
				if needsMinuteReread(source.ErrorCode) {
					// 重新读取原来的妙记，不进入上传阶段。
					reset, resetErr = resetCopiedFeishuCheckpointForReparse(checkpoint, now)
				} else {
					reset, resetErr = resetCopiedFeishuCheckpoint(checkpoint, now)
				}
				if resetErr != nil {
					return ErrRetryUnsafe
				}
				checkpoint = reset
			}
			checkpoint.ID = 0
			checkpoint.RunID = retry.ID
			checkpoint.Run = models.EpisodeProcessingRun{}
			checkpoint.CreatedAt = now
			checkpoint.UpdatedAt = now
			if err := tx.Create(&checkpoint).Error; err != nil {
				return fmt.Errorf("copy processing checkpoint: %w", err)
			}
		}
		result = StartResult{Run: retry}
		return nil
	})
	return result, err
}

type RecoveryResult struct {
	RecoverableRunIDs []uint `json:"recoverable_run_ids"`
	FailedRunIDs      []uint `json:"failed_run_ids"`
	FailedDeliveryIDs []uint `json:"failed_delivery_ids"`
}

// RecoverNonTerminalRuns is called by an explicitly started processing worker
// after a service restart. Normal API setup must remain read-only. Queued work
// and external waits with durable checkpoints remain recoverable. Local work
// and in-flight deliveries cannot survive the process boundary, so they are
// closed explicitly instead of appearing active forever.
func (s *Service) RecoverNonTerminalRuns(
	ctx context.Context,
	recoveredAt time.Time,
) (RecoveryResult, error) {
	var runs []models.EpisodeProcessingRun
	if err := s.db.WithContext(ctx).
		Where("status IN ?", models.ProcessingRunActiveStatuses).
		Order("id ASC").
		Find(&runs).Error; err != nil {
		return RecoveryResult{}, fmt.Errorf("list recoverable processing runs: %w", err)
	}

	result := RecoveryResult{
		RecoverableRunIDs: []uint{},
		FailedRunIDs:      []uint{},
		FailedDeliveryIDs: []uint{},
	}
	for _, run := range runs {
		switch run.Status {
		case models.ProcessingRunStatusQueued:
			result.RecoverableRunIDs = append(result.RecoverableRunIDs, run.ID)
		case models.ProcessingRunStatusWaitingExternal:
			var checkpoint models.ProcessingCheckpoint
			checkpointErr := s.db.WithContext(ctx).
				Where("run_id = ? AND step = ?", run.ID, StepTranscription).
				First(&checkpoint).Error
			if checkpointErr != nil && !errors.Is(checkpointErr, gorm.ErrRecordNotFound) {
				return RecoveryResult{}, fmt.Errorf("check processing checkpoint: %w", checkpointErr)
			}
			if checkpointErr == nil && checkpointIsValid(checkpoint) {
				result.RecoverableRunIDs = append(result.RecoverableRunIDs, run.ID)
				continue
			}
			code := "missing_external_checkpoint"
			message := "external processing state cannot be recovered"
			if checkpointErr == nil {
				code = "invalid_external_checkpoint"
				message = "external processing checkpoint failed integrity validation"
			}
			if err := s.failRun(
				ctx,
				run.ID,
				code,
				message,
				false,
				recoveredAt.UTC(),
			); err != nil {
				return RecoveryResult{}, err
			}
			result.FailedRunIDs = append(result.FailedRunIDs, run.ID)
		case models.ProcessingRunStatusRunning:
			code := "interrupted_by_restart"
			message := "local processing step was interrupted by service restart"
			retryable := true
			// A part may have finished uploading or entered synthesis when
			// the worker exited. Resume its durable phase; write intents still
			// require reconciliation and must never repeat a remote write.
			if run.CurrentStep == StepTranscription || run.CurrentStep == StepMinutesEnrichment {
				var cp models.ProcessingCheckpoint
				if err := s.db.WithContext(ctx).Where("run_id=? AND step=?", run.ID, StepTranscription).Limit(1).Find(&cp).Error; err != nil {
					return result, err
				}
				if cp.Adapter == feishuMinutesAdapterName && cp.AdapterVersion == feishuMinutesAdapterVersion && checkpointIsValid(cp) {
					if c, err := decodeFeishuCheckpoint([]byte(cp.StateJSON)); err == nil && len(c.Parts) > 0 && c.AudioDigest == run.AudioDigest {
						update := s.db.WithContext(ctx).Model(&models.EpisodeProcessingRun{}).Where("id=? AND status=?", run.ID, run.Status).Updates(map[string]any{"status": models.ProcessingRunStatusWaitingExternal, "updated_at": recoveredAt.UTC()})
						if update.Error != nil {
							return result, update.Error
						}
						if update.RowsAffected == 1 {
							result.RecoverableRunIDs = append(result.RecoverableRunIDs, run.ID)
						}
						continue
					}
				}
				if intent := interruptedUploadCode(cp); intent != "" {
					code, message, retryable = intent, interruptedUploadMessage, false
				}
			}
			if err := s.failRun(ctx, run.ID, code, message, retryable, recoveredAt.UTC()); err != nil {
				return RecoveryResult{}, err
			}
			result.FailedRunIDs = append(result.FailedRunIDs, run.ID)
		}
	}
	var deliveries []models.KnowledgeDelivery
	if err := s.db.WithContext(ctx).
		Where("status = ?", models.DeliveryStatusDelivering).
		Order("id ASC").
		Find(&deliveries).Error; err != nil {
		return RecoveryResult{}, fmt.Errorf("list interrupted knowledge deliveries: %w", err)
	}
	if len(deliveries) > 0 {
		deliveryIDs := make([]uint, 0, len(deliveries))
		for _, delivery := range deliveries {
			deliveryIDs = append(deliveryIDs, delivery.ID)
		}
		update := s.db.WithContext(ctx).Model(&models.KnowledgeDelivery{}).
			Where("id IN ? AND status = ?", deliveryIDs, models.DeliveryStatusDelivering).
			Updates(map[string]any{
				"status":          models.DeliveryStatusFailed,
				"error_code":      "external_result_unknown",
				"error_message":   "knowledge delivery was interrupted before its result was recorded",
				"error_retryable": false,
				"updated_at":      recoveredAt.UTC(),
			})
		if update.Error != nil {
			return RecoveryResult{}, fmt.Errorf("close interrupted knowledge deliveries: %w", update.Error)
		}
		result.FailedDeliveryIDs = deliveryIDs
	}
	return result, nil
}

func (s *Service) getRunModel(
	ctx context.Context,
	runID uint,
) (models.EpisodeProcessingRun, error) {
	var run models.EpisodeProcessingRun
	if err := loadProcessingRun(s.db.WithContext(ctx), runID, &run); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.EpisodeProcessingRun{}, ErrRunNotFound
		}
		return models.EpisodeProcessingRun{}, fmt.Errorf("read processing run: %w", err)
	}
	return run, nil
}

func loadProcessingRun(
	db *gorm.DB,
	runID uint,
	run *models.EpisodeProcessingRun,
) error {
	*run = models.EpisodeProcessingRun{}
	if err := db.First(run, runID).Error; err != nil {
		return err
	}
	return classifyInterruptedUpload(db, run)
}

// Older versions marked an interrupted upload as a retryable local failure.
// Interpret its durable intent on read, without rewriting historical records.
func classifyInterruptedUpload(db *gorm.DB, run *models.EpisodeProcessingRun) error {
	if run.Status != models.ProcessingRunStatusFailed || run.ErrorCode != "interrupted_by_restart" {
		return nil
	}
	var cp models.ProcessingCheckpoint
	if err := db.Where("run_id = ? AND step = ?", run.ID, StepTranscription).Limit(1).Find(&cp).Error; err != nil {
		return fmt.Errorf("check interrupted upload: %w", err)
	}
	if code := interruptedUploadCode(cp); code != "" {
		run.ErrorCode = code
		run.ErrorRetryable = false
		run.ErrorMessage = interruptedUploadMessage
	}
	return nil
}

const interruptedUploadMessage = "service restarted before the upload result was recorded"

func interruptedUploadCode(cp models.ProcessingCheckpoint) string {
	if cp.Adapter != feishuMinutesAdapterName {
		return ""
	}
	// Only identify the write here. Reconciliation still validates the entire
	// checkpoint, including its hash, version and audio digest.
	var state struct {
		Phase string `json:"phase"`
	}
	if err := json.Unmarshal([]byte(cp.StateJSON), &state); err != nil {
		return ""
	}
	switch state.Phase {
	case feishuPhaseDriveIntent:
		return "lark_drive_result_unknown"
	case feishuPhaseMinutesIntent:
		return "lark_minutes_result_unknown"
	}
	return ""
}

func (s *Service) failRun(
	ctx context.Context,
	runID uint,
	code string,
	message string,
	retryable bool,
	now time.Time,
) error {
	update := s.db.WithContext(ctx).Model(&models.EpisodeProcessingRun{}).
		Where("id = ? AND status IN ?", runID, models.ProcessingRunActiveStatuses).
		Updates(map[string]any{
			"status":          models.ProcessingRunStatusFailed,
			"current_step":    "",
			"finished_at":     now,
			"next_attempt_at": nil,
			"error_code":      code,
			"error_message":   message,
			"error_retryable": retryable,
			"updated_at":      now,
		})
	if update.Error != nil {
		return fmt.Errorf("fail processing run: %w", update.Error)
	}
	return nil
}

func normalizeStartRequest(request StartRequest) (StartRequest, error) {
	request.TriggerSource = strings.TrimSpace(request.TriggerSource)
	if request.EpisodeID == 0 {
		return StartRequest{}, fmt.Errorf("%w: episode id is required", ErrInvalidStart)
	}
	switch request.TriggerSource {
	case models.ProcessingTriggerManual, models.ProcessingTriggerScheduled:
	default:
		return StartRequest{}, fmt.Errorf("%w: invalid trigger source", ErrInvalidStart)
	}
	if request.RequireReadyAudio && request.TriggerSource != models.ProcessingTriggerScheduled {
		return StartRequest{}, fmt.Errorf("%w: ready-audio requirement is scheduled-only", ErrInvalidStart)
	}
	if request.ScheduleRunID != nil {
		if *request.ScheduleRunID == 0 || request.TriggerSource != models.ProcessingTriggerScheduled {
			return StartRequest{}, fmt.Errorf("%w: invalid schedule run", ErrInvalidStart)
		}
	}
	if request.ScheduleQueuePosition != nil && request.ScheduleRunID == nil {
		return StartRequest{}, fmt.Errorf("%w: schedule queue position requires schedule run", ErrInvalidStart)
	}
	return request, nil
}

func createScheduledProcessingItem(
	tx *gorm.DB,
	request StartRequest,
	run models.EpisodeProcessingRun,
	now time.Time,
) error {
	if request.ScheduleRunID == nil {
		return nil
	}
	queuePosition := int64(-1)
	if request.ScheduleQueuePosition != nil {
		queuePosition = *request.ScheduleQueuePosition
	}
	processingRunID := run.ID
	reserved := tx.Model(&models.ProcessingScheduleItem{}).
		Where(
			"schedule_run_id = ? AND episode_id = ? AND outcome = ? AND reason = ? AND processing_run_id IS NULL",
			*request.ScheduleRunID,
			run.EpisodeID,
			models.ProcessingScheduleItemOutcomeSkipped,
			scheduleSelectionPending,
		).
		Updates(map[string]any{
			"outcome":           models.ProcessingScheduleItemOutcomeStarted,
			"reason":            "",
			"processing_run_id": processingRunID,
			"updated_at":        now,
		})
	if reserved.Error != nil {
		return fmt.Errorf("promote scheduled processing candidate: %w", reserved.Error)
	}
	if reserved.RowsAffected > 0 {
		return nil
	}
	item := models.ProcessingScheduleItem{
		ScheduleRunID:   *request.ScheduleRunID,
		EpisodeID:       run.EpisodeID,
		QueuePosition:   queuePosition,
		Outcome:         models.ProcessingScheduleItemOutcomeStarted,
		ProcessingRunID: &processingRunID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := tx.Create(&item).Error; err != nil {
		return fmt.Errorf("create scheduled processing item: %w", err)
	}
	return nil
}

func normalizeProcessingInput(input ProcessingInput) (ProcessingInput, error) {
	input.AudioDigest = strings.ToLower(strings.TrimSpace(input.AudioDigest))
	input.PipelineVersion = strings.TrimSpace(input.PipelineVersion)
	if !sha256Pattern.MatchString(input.AudioDigest) {
		return ProcessingInput{}, ErrProcessingInputUnavailable
	}
	if input.PipelineVersion == "" || len(input.PipelineVersion) > 100 {
		return ProcessingInput{}, ErrProcessingInputUnavailable
	}
	return input, nil
}

func processingKey(episodeID uint, audioDigest, pipelineVersion string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"%d\x00%s\x00%s",
		episodeID,
		audioDigest,
		pipelineVersion,
	)))
	return hex.EncodeToString(sum[:])
}

func audioPreparationKey(
	episodeID uint,
	sourceDigest string,
	pipelineVersion string,
) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"audio-prepare\x00%d\x00%s\x00%s",
		episodeID,
		sourceDigest,
		pipelineVersion,
	)))
	return hex.EncodeToString(sum[:])
}

func checkpointIsValid(checkpoint models.ProcessingCheckpoint) bool {
	if strings.TrimSpace(checkpoint.Adapter) == "" ||
		strings.TrimSpace(checkpoint.AdapterVersion) == "" {
		return false
	}
	switch checkpoint.Status {
	case ExternalProgressWaiting, ExternalProgressCompleted:
	default:
		return false
	}
	state := []byte(checkpoint.StateJSON)
	if len(state) == 0 || !json.Valid(state) {
		return false
	}
	sum := sha256.Sum256(state)
	return checkpoint.StateHash == hex.EncodeToString(sum[:])
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique constraint") ||
		strings.Contains(message, "is not unique")
}

// GetEpisodeArtifact resolves an immutable version only within its owning episode.
func (s *Service) GetEpisodeArtifact(ctx context.Context, episodeID, artifactID uint) (models.EpisodeArtifactSet, error) {
	var artifact models.EpisodeArtifactSet
	err := s.db.WithContext(ctx).Where("id = ? AND episode_id = ?", artifactID, episodeID).First(&artifact).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return artifact, ErrArtifactNotFound
	}
	if err != nil {
		return artifact, err
	}
	if err := s.hydrateArtifactCapabilities(ctx, &artifact); err != nil {
		return artifact, err
	}
	return artifact, nil
}
