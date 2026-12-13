package processing

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWorkerPreparesAudioStartsRunAndCompletesPipeline(t *testing.T) {
	db := openProcessingTestDB(t)
	now := time.Date(2026, 8, 24, 14, 0, 0, 0, time.UTC)
	episode := createProcessingEpisode(t, db, true, "worker-audio")
	asset := models.EpisodeAudioAsset{
		EpisodeID:       episode.ID,
		SourceDigest:    strings.Repeat("b", 64),
		Status:          models.EpisodeAudioAssetStatusQueued,
		DurationSeconds: 60,
		QueuedAt:        now,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	require.NoError(t, db.Create(&asset).Error)
	audio := &workerFakeAudio{
		assetIDs: []uint{asset.ID},
		claim: AudioClaim{
			AssetID:   asset.ID,
			EpisodeID: episode.ID,
			Token:     strings.Repeat("a", 64),
		},
		enqueueResult: AudioEnqueueResult{Asset: asset},
	}
	resolver := &staticProcessingInputResolver{
		input: ProcessingInput{PipelineVersion: "pipeline-v1"},
		err:   errors.New("audio not ready"),
	}
	service := NewService(
		db,
		WithClock(func() time.Time { return now }),
		WithProcessingInputResolver(resolver),
		WithAudioPreparer(audio),
	)
	started, err := service.StartEpisodeProcessing(
		context.Background(),
		processingStartRequest(episode.ID),
	)
	require.NoError(t, err)
	require.Equal(t, StepAudioPreparation, started.Run.CurrentStep)
	store, err := NewDiskArtifactStore(t.TempDir())
	require.NoError(t, err)
	engine, err := NewEngine(
		service,
		&fakeTranscriber{beginProgress: []TranscriptionProgress{{
			Status:        ExternalProgressCompleted,
			Checkpoint:    []byte(`{"state":"complete"}`),
			Transcript:    "# Transcript\n\n00:00 worker\n",
			SkillVersions: map[string]string{},
		}}},
		&fakeRuntime{result: RuntimeResult{
			EpisodeNotes:   "# Episode notes\n\nworker\n",
			RuntimeVersion: "fake-runtime-v1",
			PromptVersion:  "notes-v1",
			SkillVersions:  map[string]string{},
		}},
		store,
		nil,
	)
	require.NoError(t, err)
	worker, err := NewWorker(service, engine, audio, WorkerConfig{
		ScanInterval:         time.Second,
		ExternalPollInterval: 10 * time.Second,
		BatchSize:            4,
	})
	require.NoError(t, err)

	require.NoError(t, worker.RunOnce(context.Background()))
	require.Equal(t, 1, audio.claimCalls)
	require.Equal(t, 1, audio.prepareCalls)
	runs, err := service.ListEpisodeProcessingRuns(context.Background(), episode.ID)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Equal(t, models.ProcessingRunStatusCompleted, runs[0].Status)
}

func TestWorkerRetriesAudioFromOriginalURLBeforeStartingTranscription(t *testing.T) {
	for _, scenario := range []struct {
		name           string
		failedRequests int32
		httpStatus     int
		retryDelays    []time.Duration
		cancel         bool
		wantRequests   int32
		wantStatus     string
		wantError      string
		wantBeginCalls int
	}{
		{name: "healthy source", wantRequests: 1, wantStatus: "completed", wantBeginCalls: 1},
		{name: "redirect node drops connection", failedRequests: 1, retryDelays: []time.Duration{2 * time.Second},
			wantRequests: 2, wantStatus: "completed", wantBeginCalls: 1},
		{name: "recovers on final try", failedRequests: 2, httpStatus: http.StatusServiceUnavailable,
			retryDelays: []time.Duration{2 * time.Second, 8 * time.Second}, wantRequests: 3, wantStatus: "completed", wantBeginCalls: 1},
		{name: "transient failures exhausted", failedRequests: 3, httpStatus: http.StatusTooManyRequests,
			retryDelays: []time.Duration{2 * time.Second, 8 * time.Second}, wantRequests: 3, wantStatus: "failed", wantError: AudioErrorHTTPTemporary},
		{name: "missing audio", failedRequests: 1, httpStatus: http.StatusNotFound,
			wantRequests: 1, wantStatus: "failed", wantError: AudioErrorHTTPStatus},
		{name: "cancel during backoff", failedRequests: 1, retryDelays: []time.Duration{2 * time.Second},
			cancel: true, wantRequests: 1, wantStatus: "cancelled"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Date(2026, 12, 12, 14, 20, 48, 0, time.UTC)
			db := openProcessingTestDB(t)
			episode := createProcessingEpisode(t, db, true, "worker-audio-retry")
			require.NoError(t, db.Model(&episode).Updates(map[string]any{
				"medium_url": "http://source.example/episode.mp3",
				"duration":   60,
			}).Error)

			var originalRequests atomic.Int32
			var failedNodeRequests atomic.Int32
			var readyNodeRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Host {
				case "source.example":
					if originalRequests.Add(1) <= scenario.failedRequests {
						http.Redirect(w, r, "http://failed.example/episode.mp3?token=secret", http.StatusFound)
						return
					}
					http.Redirect(w, r, "http://ready.example/episode.mp3", http.StatusFound)
				case "failed.example":
					failedNodeRequests.Add(1)
					if scenario.httpStatus != 0 {
						w.WriteHeader(scenario.httpStatus)
						return
					}
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
				case "ready.example":
					readyNodeRequests.Add(1)
					w.Header().Set("Content-Type", "audio/mpeg")
					_, _ = w.Write([]byte("ID3 complete audio"))
				}
			}))
			t.Cleanup(server.Close)
			audio := newHTTPAudioStoreWithOptions(t, db, t.TempDir(), server, newMapAudioResolver(map[string][]net.IP{
				"source.example": {net.ParseIP("8.8.8.8")},
				"failed.example": {net.ParseIP("8.8.8.8")},
				"ready.example":  {net.ParseIP("8.8.8.8")},
			}), withAudioClock(func() time.Time { return now }))
			resolver, err := NewManagedAudioInputResolver(audio, "pipeline-v1")
			require.NoError(t, err)
			service := NewService(db, WithClock(func() time.Time { return now }),
				WithProcessingInputResolver(resolver), WithAudioPreparer(audio))
			store, err := NewDiskArtifactStore(t.TempDir())
			require.NoError(t, err)
			transcriber := &fakeTranscriber{beginProgress: []TranscriptionProgress{{
				Status: ExternalProgressCompleted, Checkpoint: []byte(`{"state":"complete"}`),
				Transcript: "# Transcript\n\n00:00 worker\n", SkillVersions: map[string]string{},
			}}}
			engine, err := NewEngine(service, transcriber, &fakeRuntime{result: RuntimeResult{
				EpisodeNotes: "# Episode notes\n\nworker\n", RuntimeVersion: "fake-runtime-v1",
				PromptVersion: "notes-v1", SkillVersions: map[string]string{},
			}}, store, nil)
			require.NoError(t, err)
			worker, err := NewWorker(service, engine, audio, DefaultWorkerConfig())
			require.NoError(t, err)
			started, err := service.StartEpisodeProcessing(ctx, processingStartRequest(episode.ID))
			require.NoError(t, err)
			require.NoError(t, worker.RunOnce(ctx))
			for attempt, delay := range scenario.retryDelays {
				detail, err := service.GetProcessingRun(ctx, started.Run.ID)
				require.NoError(t, err)
				require.Equal(t, models.ProcessingRunStatusQueued, detail.Run.Status)
				require.Equal(t, StepAudioPreparation, detail.Run.CurrentStep)
				require.NotNil(t, detail.Run.NextAttemptAt)
				require.Equal(t, now.Add(delay), *detail.Run.NextAttemptAt)
				require.Equal(t, "retry_scheduled", detail.Events[0].Kind)
				require.Equal(t, StepAudioPreparation, detail.Events[0].Step)
				require.Zero(t, transcriber.BeginCallCount())
				require.Equal(t, int32(attempt+1), originalRequests.Load())

				// Recovery keeps the schedule and retry count from the original run.
				recovery, err := service.RecoverNonTerminalRuns(ctx, now)
				require.NoError(t, err)
				require.Contains(t, recovery.RecoverableRunIDs, started.Run.ID)
				worker, err = NewWorker(service, engine, audio, DefaultWorkerConfig())
				require.NoError(t, err)
				now = now.Add(delay - time.Millisecond)
				require.NoError(t, worker.RunOnce(ctx))
				require.Equal(t, int32(attempt+1), originalRequests.Load())

				if scenario.cancel {
					_, err := worker.Canceler().Cancel(ctx, started.Run.ID)
					require.NoError(t, err)
				}
				now = now.Add(time.Millisecond)
				require.NoError(t, worker.RunOnce(ctx))
			}
			now = now.Add(time.Minute)
			require.NoError(t, worker.RunOnce(ctx))
			detail, err := service.GetProcessingRun(ctx, started.Run.ID)
			require.NoError(t, err)
			require.Equal(t, scenario.wantStatus, detail.Run.Status)
			require.Equal(t, scenario.wantError, detail.Run.ErrorCode)
			require.Nil(t, detail.Run.NextAttemptAt)
			require.Equal(t, scenario.wantBeginCalls, transcriber.BeginCallCount())
			require.Equal(t, scenario.wantRequests, originalRequests.Load())
			require.Equal(t, int32(scenario.wantBeginCalls), readyNodeRequests.Load())
			require.Equal(t, scenario.wantRequests-int32(scenario.wantBeginCalls), failedNodeRequests.Load())
			runs, err := service.ListEpisodeProcessingRuns(ctx, episode.ID)
			require.NoError(t, err)
			require.Len(t, runs, 1)
		})
	}
}

func TestWorkerClosesAudioPreparationFailureOnOriginalRun(t *testing.T) {
	db := openProcessingTestDB(t)
	now := time.Date(2026, 8, 24, 14, 30, 0, 0, time.UTC)
	episode := createProcessingEpisode(t, db, true, "worker-audio-failure")
	asset := models.EpisodeAudioAsset{
		EpisodeID:    episode.ID,
		SourceDigest: strings.Repeat("b", 64),
		Status:       models.EpisodeAudioAssetStatusQueued,
		QueuedAt:     now,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	require.NoError(t, db.Create(&asset).Error)
	audio := &workerFakeAudio{
		assetIDs: []uint{asset.ID},
		claim: AudioClaim{
			AssetID:   asset.ID,
			EpisodeID: episode.ID,
			Token:     strings.Repeat("a", 64),
		},
		enqueueResult: AudioEnqueueResult{Asset: asset},
		prepareErr: newAudioStoreError(
			AudioErrorTooLarge,
			"episode audio exceeds the managed size limit",
			false,
		),
	}
	service, worker := newAudioPreparationWorker(t, db, now, audio)

	started, err := service.StartEpisodeProcessing(
		context.Background(),
		processingStartRequest(episode.ID),
	)
	require.NoError(t, err)
	require.NoError(t, worker.RunOnce(context.Background()))

	detail, err := service.GetProcessingRun(context.Background(), started.Run.ID)
	require.NoError(t, err)
	require.Equal(t, models.ProcessingRunStatusFailed, detail.Run.Status)
	require.Equal(t, AudioErrorTooLarge, detail.Run.ErrorCode)
	require.False(t, detail.Run.ErrorRetryable)
	runs, err := service.ListEpisodeProcessingRuns(context.Background(), episode.ID)
	require.NoError(t, err)
	require.Len(t, runs, 1)
}

func TestWorkerReconcilesReadyAndFailedAudioAfterRestart(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		db := openProcessingTestDB(t)
		now := time.Date(2026, 8, 24, 15, 0, 0, 0, time.UTC)
		episode := createProcessingEpisode(t, db, true, "worker-restart-ready")
		asset := models.EpisodeAudioAsset{
			EpisodeID:    episode.ID,
			SourceDigest: strings.Repeat("b", 64),
			Status:       models.EpisodeAudioAssetStatusReady,
			QueuedAt:     now,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		require.NoError(t, db.Create(&asset).Error)
		audio := &workerFakeAudio{
			enqueueResult: AudioEnqueueResult{Asset: asset},
			ready:         true,
		}
		service, worker := newAudioPreparationWorker(t, db, now, audio)
		started, err := service.startAudioPreparationRun(
			context.Background(),
			processingStartRequest(episode.ID),
			audio.enqueueResult,
			nil,
		)
		require.NoError(t, err)

		require.NoError(t, worker.RunOnce(context.Background()))

		detail, err := service.GetProcessingRun(context.Background(), started.Run.ID)
		require.NoError(t, err)
		require.Equal(t, models.ProcessingRunStatusCompleted, detail.Run.Status)
		require.Equal(t, strings.Repeat("a", 64), detail.Run.AudioDigest)
		require.Zero(t, audio.prepareCalls)
	})

	t.Run("failed", func(t *testing.T) {
		db := openProcessingTestDB(t)
		now := time.Date(2026, 8, 24, 15, 30, 0, 0, time.UTC)
		episode := createProcessingEpisode(t, db, true, "worker-restart-failed")
		asset := models.EpisodeAudioAsset{
			EpisodeID:    episode.ID,
			SourceDigest: strings.Repeat("b", 64),
			Status:       models.EpisodeAudioAssetStatusFailed,
			ErrorCode:    AudioErrorTooLarge,
			ErrorMessage: "episode audio exceeds the managed size limit",
			QueuedAt:     now,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		require.NoError(t, db.Create(&asset).Error)
		audio := &workerFakeAudio{
			enqueueResult: AudioEnqueueResult{Asset: asset},
			resolveErr: newAudioStoreError(
				AudioErrorTooLarge,
				"episode audio exceeds the managed size limit",
				false,
			),
		}
		service, worker := newAudioPreparationWorker(t, db, now, audio)
		started, err := service.startAudioPreparationRun(
			context.Background(),
			processingStartRequest(episode.ID),
			audio.enqueueResult,
			nil,
		)
		require.NoError(t, err)

		require.NoError(t, worker.RunOnce(context.Background()))

		detail, err := service.GetProcessingRun(context.Background(), started.Run.ID)
		require.NoError(t, err)
		require.Equal(t, models.ProcessingRunStatusFailed, detail.Run.Status)
		require.Equal(t, AudioErrorTooLarge, detail.Run.ErrorCode)
		require.False(t, detail.Run.ErrorRetryable)
		require.Zero(t, audio.prepareCalls)
	})
}

func newAudioPreparationWorker(
	t *testing.T,
	db *gorm.DB,
	now time.Time,
	audio *workerFakeAudio,
) (*Service, *Worker) {
	t.Helper()
	resolver := &staticProcessingInputResolver{
		input: ProcessingInput{PipelineVersion: "pipeline-v1"},
		err:   errors.New("audio not ready"),
	}
	service := NewService(
		db,
		WithClock(func() time.Time { return now }),
		WithProcessingInputResolver(resolver),
		WithAudioPreparer(audio),
	)
	store, err := NewDiskArtifactStore(t.TempDir())
	require.NoError(t, err)
	engine, err := NewEngine(
		service,
		&fakeTranscriber{beginProgress: []TranscriptionProgress{{
			Status:        ExternalProgressCompleted,
			Checkpoint:    []byte(`{"state":"complete"}`),
			Transcript:    "# Transcript\n\n00:00 worker\n",
			SkillVersions: map[string]string{},
		}}},
		&fakeRuntime{result: RuntimeResult{
			EpisodeNotes:   "# Episode notes\n\nworker\n",
			RuntimeVersion: "fake-runtime-v1",
			PromptVersion:  "notes-v1",
			SkillVersions:  map[string]string{},
		}},
		store,
		nil,
	)
	require.NoError(t, err)
	worker, err := NewWorker(service, engine, audio, WorkerConfig{
		ScanInterval:         time.Second,
		ExternalPollInterval: 10 * time.Second,
		BatchSize:            4,
	})
	require.NoError(t, err)
	return service, worker
}

type workerFakeAudio struct {
	assetIDs      []uint
	claim         AudioClaim
	enqueueResult AudioEnqueueResult
	enqueueErr    error
	prepareErr    error
	resolveErr    error
	claimCalls    int
	prepareCalls  int
	ready         bool
}

func (f *workerFakeAudio) Enqueue(
	context.Context,
	uint,
) (AudioEnqueueResult, error) {
	return f.enqueueResult, f.enqueueErr
}

func (f *workerFakeAudio) ListClaimable(
	context.Context,
	int,
) ([]uint, error) {
	output := append([]uint(nil), f.assetIDs...)
	f.assetIDs = nil
	return output, nil
}

func (f *workerFakeAudio) Claim(
	context.Context,
	uint,
) (AudioClaim, bool, error) {
	f.claimCalls++
	return f.claim, true, nil
}

func (f *workerFakeAudio) Prepare(
	context.Context,
	AudioClaim,
) (ReadyAudio, error) {
	f.prepareCalls++
	if f.prepareErr != nil {
		return ReadyAudio{}, f.prepareErr
	}
	f.ready = true
	return ReadyAudio{
		Path:            "/managed/audio.mp3",
		SHA256:          strings.Repeat("a", 64),
		SizeBytes:       5,
		DurationSeconds: 60,
		MediaType:       "audio/mpeg",
	}, nil
}

func (f *workerFakeAudio) GetReady(
	context.Context,
	uint,
) (models.EpisodeAudioAsset, error) {
	return models.EpisodeAudioAsset{}, nil
}

func (f *workerFakeAudio) ResolveReadyAudio(
	context.Context,
	uint,
) (ReadyAudio, error) {
	if f.resolveErr != nil {
		return ReadyAudio{}, f.resolveErr
	}
	if !f.ready {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorNotReady,
			"managed episode audio is not ready",
			true,
		)
	}
	return ReadyAudio{
		Path:            "/managed/audio.mp3",
		SHA256:          strings.Repeat("a", 64),
		SizeBytes:       5,
		DurationSeconds: 60,
		MediaType:       "audio/mpeg",
	}, nil
}

func (f *workerFakeAudio) ResolveReadyAudioByDigest(
	ctx context.Context,
	episodeID uint,
	_ string,
) (ReadyAudio, error) {
	return f.ResolveReadyAudio(ctx, episodeID)
}
