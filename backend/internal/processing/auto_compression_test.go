package processing

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
)

type inspectAutoUpload struct {
	*fakeTranscriber
	inspect func(TranscriptionRequest)
}

func (a inspectAutoUpload) Begin(ctx context.Context, r TranscriptionRequest) (TranscriptionProgress, error) {
	a.inspect(r)
	return a.fakeTranscriber.Begin(ctx, r)
}

func compressedTranscript() TranscriptionProgress {
	return TranscriptionProgress{
		Status:         ExternalProgressCompleted,
		Checkpoint:     []byte(`{"state":"complete"}`),
		MinutesSummary: "# 纪要\n测试",
		Transcript:     "# 逐字稿\n测试",
		Segments:       []TranscriptSegment{{Order: 1, Speaker: "主播", StartMS: 100, Text: "测试"}},
	}
}

func TestAutoCompressionBeforeUpload(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	ctx := context.Background()
	fixture := func(rate string) []byte {
		path := filepath.Join(t.TempDir(), "source.mp3")
		require.NoError(t, exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=510:duration=10", "-b:a", rate, path).Run())
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return data
	}
	normal, low := fixture("160k"), fixture("48k")
	for _, tc := range []struct {
		name                               string
		enabled, done, scheduled, compress bool
		data                               []byte
	}{
		{"manual focus new download", true, false, false, true, normal},
		{"manual done new download", true, true, false, true, normal},
		{"scheduled focus ready", true, false, true, true, normal},
		{"low bitrate", true, false, false, false, low},
		{"disabled", false, false, false, false, normal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openProcessingTestDB(t)
			episode := createProcessingEpisode(t, db, true, "auto")
			require.NoError(t, db.Model(&episode).Update("medium_url", "http://source.example/show.mp3").Error)
			if tc.done {
				require.NoError(t, db.Model(&models.EpisodeTriageDecision{}).Where("episode_id = ?", episode.ID).Update("queue_state", models.QueueStateDone).Error)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "audio/mpeg")
				if r.URL.Path == "/mismatch.mp3" {
					_, _ = w.Write(low)
					return
				}
				_, _ = w.Write(tc.data)
			}))
			t.Cleanup(server.Close)
			store := newHTTPAudioStoreWithOptions(t, db, t.TempDir(), server, newMapAudioResolver(map[string][]net.IP{"source.example": {net.ParseIP("8.8.8.8")}}))
			resolver, err := NewManagedAudioInputResolver(store, NativeMinutesPipelineVersion)
			require.NoError(t, err)
			service := NewService(db, WithProcessingInputResolver(resolver), WithAudioPreparer(store))
			require.NoError(t, service.SetAutoCompression(tc.enabled))
			artifacts, err := NewDiskArtifactStore(t.TempDir())
			require.NoError(t, err)
			var uploaded ReadyAudio
			var original string
			tr := inspectAutoUpload{fakeTranscriber: &fakeTranscriber{beginProgress: []TranscriptionProgress{compressedTranscript()}}, inspect: func(req TranscriptionRequest) {
				uploaded, err = store.ResolveReadyAudio(ctx, episode.ID)
				require.NoError(t, err)
				data, err := os.ReadFile(uploaded.Path)
				require.NoError(t, err)
				require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(data)), req.AudioDigest)
				require.Equal(t, req.AudioDigest, uploaded.SHA256)
				run, err := service.getRunModel(ctx, req.RunID)
				require.NoError(t, err)
				require.Equal(t, req.AudioDigest, run.AudioDigest)
				require.Equal(t, processingKey(episode.ID, req.AudioDigest, NativeMinutesPipelineVersion), run.ProcessingKey)
				asset, err := store.GetReady(ctx, episode.ID)
				require.NoError(t, err)
				_, rel, compressed := monoOrigin(asset)
				require.Equal(t, tc.compress, compressed)
				detail, err := service.GetProcessingRun(ctx, req.RunID)
				require.NoError(t, err)
				want := "audio_compression_disabled"
				if tc.compress {
					want = fmt.Sprintf("audio_compression_completed:%d:%d", len(tc.data), len(data))
				} else if tc.enabled {
					want = "audio_compression_low_bitrate"
				}
				require.NotEmpty(t, detail.Events)
				require.Equal(t, want, detail.Events[0].Step)
				original = uploaded.Path
				if compressed {
					original = filepath.Join(store.root, rel)
					require.Less(t, len(data), len(tc.data)*4/5)
				}
				old, err := os.ReadFile(original)
				require.NoError(t, err)
				require.Equal(t, tc.data, old)
				_, err = store.PlanAudioParts(ctx, uploaded.Path)
				require.NoError(t, err)
			}}
			engine, err := NewEngine(service, tr, &fakeRuntime{}, artifacts, nil)
			require.NoError(t, err)
			worker, err := NewWorker(service, engine, store, DefaultWorkerConfig())
			require.NoError(t, err)
			request := processingStartRequest(episode.ID)
			if tc.scheduled {
				_, err := store.Enqueue(ctx, episode.ID)
				require.NoError(t, err)
				require.NoError(t, worker.RunOnce(ctx))
				request.TriggerSource = models.ProcessingTriggerScheduled
				request.RequireReadyAudio = true
			}
			start, err := service.StartEpisodeProcessing(ctx, request)
			require.NoError(t, err)
			require.Equal(t, !tc.scheduled, start.PreparingAudio)
			require.NoError(t, worker.RunOnce(ctx))
			detail, err := service.GetProcessingRun(ctx, start.Run.ID)
			require.NoError(t, err)
			require.Equal(t, models.ProcessingRunStatusCompleted, detail.Run.Status, detail.Run.ErrorMessage)
			require.NotNil(t, detail.Artifact)
			require.Equal(t, uploaded.SHA256, detail.Artifact.AudioSHA256)
			got, err := service.GetArtifactAudio(ctx, detail.Artifact.ID)
			require.NoError(t, err)
			require.Equal(t, uploaded.Path, got.Path)
			if tc.compress {
				require.NoFileExists(t, original)
			} else {
				require.FileExists(t, original)
			}
			reused, err := service.StartEpisodeProcessing(ctx, request)
			require.NoError(t, err)
			require.True(t, reused.ReusedSuccessful)
			if tc.name == "manual focus new download" {
				require.NoError(t, os.Remove(uploaded.Path))
				require.NoError(t, db.Model(&episode).Update("medium_url", "http://source.example/mismatch.mp3").Error)
				require.NoError(t, service.RequestSourceDownload(ctx, detail.Artifact.ID))
				require.NoError(t, worker.RunOnce(ctx))
				_, err = service.GetArtifactAudio(ctx, detail.Artifact.ID)
				require.Error(t, err)
				require.Equal(t, "source_audio_mismatch", service.sourceDownloadStatus(ctx, *detail.Artifact).ErrorCode)

				require.NoError(t, db.Model(&episode).Update("medium_url", "http://source.example/new-enclosure.mp3").Error)
				require.NoError(t, service.RequestSourceDownload(ctx, detail.Artifact.ID))
				require.Equal(t, "queued", service.sourceDownloadStatus(ctx, *detail.Artifact).Status)
				require.NoError(t, worker.RunOnce(ctx))
				downloaded, err := service.GetArtifactAudio(ctx, detail.Artifact.ID)
				require.NoError(t, err)
				require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(tc.data)), downloaded.SHA256)
				reused, err = service.StartEpisodeProcessing(ctx, request)
				require.NoError(t, err)
				require.True(t, reused.ReusedSuccessful)
			}
			if tc.name == "manual done new download" {
				require.NoError(t, db.Model(&episode).Update("medium_url", "http://source.example/changed.mp3").Error)
				started, err := service.StartEpisodeProcessing(ctx, request)
				require.NoError(t, err)
				require.True(t, started.PreparingAudio)
				require.NoError(t, worker.RunOnce(ctx))
				run, err := service.getRunModel(ctx, started.Run.ID)
				require.NoError(t, err)
				require.Equal(t, AudioReusedExistingArtifactCode, run.ErrorCode)
			}
			require.Equal(t, 1, tr.BeginCallCount())
		})
	}
}

func TestAutoCompressionPendingAndRetry(t *testing.T) {
	ctx := context.Background()
	for _, scenario := range []string{"wait and resume", "cancel", "unknown", "publication rejected", "transcription failed", "compression failed", "already queued"} {
		t.Run(scenario, func(t *testing.T) {
			f, s := monoFixture(t)
			if scenario == "transcription failed" {
				s.retryPolicy.MaxAttempts = 1
			}
			if scenario != "already queued" {
				require.NoError(t, s.SetAutoCompression(true))
			}
			request := processingStartRequest(f.asset.EpisodeID)
			request.Force = true
			start, err := s.StartEpisodeProcessing(ctx, request)
			require.NoError(t, err)
			artifacts, err := NewDiskArtifactStore(t.TempDir())
			require.NoError(t, err)
			progress := TranscriptionProgress{Status: ExternalProgressWaiting, Checkpoint: []byte(`{"state":"waiting"}`)}
			tr := &fakeTranscriber{beginProgress: []TranscriptionProgress{progress, compressedTranscript()}, resumeProgress: []TranscriptionProgress{compressedTranscript()}}
			switch scenario {
			case "publication rejected":
				tr.beginProgress[0] = compressedTranscript()
				tr.beginProgress[0].Segments[0].StartMS = 3_600_000
			case "unknown":
				tr.beginProgress[0].Status = ExternalProgressUnknown
			case "transcription failed":
				tr.beginErrors = []error{NewAdapterError("rejected", "无法识别", true)}
			case "compression failed":
				require.NoError(t, os.Link(f.target, f.target+".other"))
			case "already queued":
				s.now = func() time.Time { return start.Run.CreatedAt.Add(time.Second) }
				require.NoError(t, s.SetAutoCompression(true))
			}
			engine, err := NewEngine(s, tr, &fakeRuntime{}, artifacts, nil)
			require.NoError(t, err)
			run, err := engine.Advance(ctx, start.Run.ID)
			require.NoError(t, err)
			require.FileExists(t, f.target)
			ready, err := f.audio.ResolveReadyAudio(ctx, run.EpisodeID)
			require.NoError(t, err)
			require.Equal(t, ready.SHA256, run.AudioDigest)
			var outcomes []string
			require.NoError(t, s.db.Model(&models.ProcessingRunEvent{}).Where("run_id = ? AND step LIKE ?", run.ID, "audio_compression_%").Order("id").Pluck("step", &outcomes).Error)
			switch scenario {
			case "compression failed":
				require.Equal(t, []string{"audio_compression_started", "audio_compression_failed"}, outcomes)
				require.Equal(t, "audio_compression_failed", run.ErrorCode)
				require.Equal(t, f.target, ready.Path)
				require.Zero(t, tr.BeginCallCount())
				return
			case "already queued":
				require.Equal(t, []string{"audio_compression_queued_before_enable"}, outcomes)
				require.Equal(t, f.target, ready.Path)
				require.Equal(t, 1, tr.BeginCallCount())
				return
			}
			require.NotEqual(t, f.target, ready.Path)
			info, err := os.Stat(ready.Path)
			require.NoError(t, err)
			switch scenario {
			case "wait and resume":
				require.Equal(t, models.ProcessingRunStatusWaitingExternal, run.Status)
				// Restart with a changed setting. The stored checkpoint binds the
				// submitted audio, and only the final publication permits deletion.
				require.NoError(t, s.SetAutoCompression(false))
				engine, err = NewEngine(s, tr, &fakeRuntime{}, artifacts, nil)
				require.NoError(t, err)
				run, err = engine.Advance(ctx, run.ID)
				require.NoError(t, err)
				require.Equal(t, 1, tr.BeginCallCount())
				require.Equal(t, 1, tr.ResumeCallCount())
			case "publication rejected":
				require.Equal(t, TranscriptTimelineOutOfRangeCode, run.ErrorCode)
				require.Equal(t, models.ProcessingRunStatusFailed, run.Status)
				require.FileExists(t, f.target)
				return
			case "cancel":
				run, err = engine.Cancel(ctx, run.ID)
				require.NoError(t, err)
				require.Equal(t, models.ProcessingRunStatusCancelled, run.Status)
				require.FileExists(t, f.target)
				return
			case "unknown":
				require.Equal(t, models.ProcessingRunStatusFailed, run.Status)
				require.Equal(t, "external_result_unknown", run.ErrorCode)
				again, err := s.StartEpisodeProcessing(ctx, request)
				require.NoError(t, err)
				require.True(t, again.ReusedTerminal)
				require.Equal(t, run.ID, again.Run.ID)
				require.FileExists(t, f.target)
				return
			case "transcription failed":
				require.Equal(t, models.ProcessingRunStatusFailed, run.Status)
				retry, err := s.RetryProcessingRun(ctx, run.ID)
				require.NoError(t, err)
				run, err = engine.Advance(ctx, retry.Run.ID)
				require.NoError(t, err)
			}
			require.Equal(t, models.ProcessingRunStatusCompleted, run.Status, run.ErrorMessage)
			require.Equal(t, ready.SHA256, run.AudioDigest)
			require.NoFileExists(t, f.target)
			after, err := os.Stat(ready.Path)
			require.NoError(t, err)
			require.True(t, os.SameFile(info, after))
		})
	}
}
