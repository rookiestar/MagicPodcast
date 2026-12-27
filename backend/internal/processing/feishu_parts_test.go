package processing

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/airouting"
	"magicpodcast/internal/models"
)

func TestSegmentedRunResumesSecondUploadAndPublishesOnce(t *testing.T) {
	testSegmentedPublish(t, false, false)
}

func TestSegmentedRunWithoutEitherChannelDoesNotPublish(t *testing.T) {
	testSegmentedPublish(t, true, false)
}

func TestSegmentedCompressedUploadAndRetry(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	testSegmentedPublish(t, false, true)
}

func testSegmentedPublish(t *testing.T, paused, compress bool) {
	ctx := context.Background()
	db := openProcessingTestDB(t)
	service, resolver := newProcessingServiceWithResolver(db)
	digest := strings.Repeat("a", 64)
	resolver.Set(ProcessingInput{AudioDigest: digest, PipelineVersion: NativeMinutesPipelineVersion})
	episode := createProcessingEpisode(t, db, true, "long")

	store, err := NewDiskArtifactStore(t.TempDir())
	require.NoError(t, err)
	audio := filepath.Join(mustCanonicalPath(t, t.TempDir()), "source.mp3")
	var disk *DiskAudioStore
	if compress {
		disk, err = NewDiskAudioStore(db, t.TempDir())
		require.NoError(t, err)
		_, source, err := disk.loadAndValidateEpisode(ctx, episode.ID)
		require.NoError(t, err)
		relative := fmt.Sprintf("episodes/%d/source.mp3", episode.ID)
		audio = filepath.Join(disk.root, relative)
		require.NoError(t, os.MkdirAll(filepath.Dir(audio), 0700))
		require.NoError(t, exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=410:duration=30", "-b:a", "160k", audio).Run())
		require.NoError(t, os.Chmod(audio, 0600))
		data, err := os.ReadFile(audio)
		require.NoError(t, err)
		require.NoError(t, db.Create(&models.EpisodeAudioAsset{EpisodeID: episode.ID, SourceDigest: source, SHA256: digestBytes(data), SizeBytes: int64(len(data)), Status: models.EpisodeAudioAssetStatusReady, RelativePath: relative, MediaType: "audio/mpeg", Extension: "mp3", DurationSeconds: 30}).Error)
		managed, err := NewManagedAudioInputResolver(disk, NativeMinutesPipelineVersion)
		require.NoError(t, err)
		service = NewService(db, WithAudioPreparer(disk), WithProcessingInputResolver(managed))
		require.NoError(t, service.SetAutoCompression(true))
	} else {
		require.NoError(t, os.WriteFile(audio, []byte("fixture"), 0600))
	}
	run := startProcessingRun(t, service, episode.ID)
	var uploaded os.FileInfo
	runner := &scriptedLarkRunner{}
	for i := 1; i <= 2; i++ {
		section := i
		runner.steps = append(runner.steps,
			scriptedLarkStep{output: []byte(verifiedFeishuDriveUser)},
			scriptedLarkStep{output: []byte(fmt.Sprintf(`{"file_token":"boxcn_file_%d"}`, i))},
			scriptedLarkStep{output: []byte(fmt.Sprintf(`{"minute_url":"https://example.feishu.cn/minutes/obcn_minute_%d"}`, i))},
			scriptedLarkStep{output: []byte(fmt.Sprintf(`{"minutes":[{"minute_token":"obcn_minute_%d","note_id":"note_abc_123","artifacts":{"summary":"原始纪要","chapters":[],"keywords":[],"transcript_file":"detail/transcript.txt"}}]}`, i)), beforeReturn: func(cwd string) {
				require.NoError(t, os.WriteFile(filepath.Join(cwd, "detail", "transcript.txt"), []byte(fmt.Sprintf("说话人 1 00:00:01.500\n观点%d\n", section)), 0600))
			}},
			scriptedLarkStep{output: []byte(`{"note_doc_token":"docx_note_123"}`)},
			scriptedLarkStep{output: []byte(`{"data":{"document":{"content":"<h1>总结</h1><p>说明</p><h1>关键决策</h1><ul><li>采用方案</li></ul>"}}}`)},
		)
	}
	reads := append([]scriptedLarkStep(nil), runner.steps[3:6]...)
	reads = append(reads, runner.steps[9:12]...)
	root := t.TempDir()
	runtime := &fakeRuntime{result: RuntimeResult{EpisodeNotes: `{"summary":"整集总结","topics":[{"title":"议题","body":"观点","order":1}]}`}}
	planned := 0
	failSecond := true
	newEngine := func() *Engine {
		adapter, err := newFeishuMinutesAdapterWithRunner(runner, root, func(ctx context.Context, id uint) (string, string, error) {
			if !compress {
				return audio, digest, nil
			}
			source, err := disk.ResolveReadyAudio(ctx, id)
			require.NoError(t, err)
			info, err := os.Stat(source.Path)
			require.NoError(t, err)
			require.True(t, isMonoPath(source.Path))
			if uploaded != nil {
				require.True(t, os.SameFile(uploaded, info))
			} else {
				uploaded = info
			}
			return source.Path, source.SHA256, nil
		})
		require.NoError(t, err)
		adapter.SetSynthesis(runtime)
		adapter.SetAudioPlanner(func(context.Context, string) ([]audioPart, error) {
			planned++
			if compress {
				return []audioPart{{0, 16000}, {15000, 30000}}, nil
			}
			return []audioPart{{0, 12158000}, {12143000, 24300000}}, nil
		})
		adapter.renderPart = func(_ context.Context, src, dst string, p audioPart) error {
			if p.StartMS > 0 && failSecond {
				failSecond = false
				return NewAdapterError("audio_render_failed", "磁盘空间不足", false)
			}
			if compress {
				require.FileExists(t, audio)
				require.NoError(t, renderAudioPart(ctx, src, dst, p))
				probe, err := runMedia(ctx, "ffprobe", "-select_streams", "a:0", "-show_entries", "stream=codec_name,profile,sample_rate,channels", "-of", "csv=p=0", dst)
				require.NoError(t, err)
				require.Equal(t, "aac,LC,32000,1", strings.TrimSpace(probe))
				return nil
			}
			return os.WriteFile(dst, []byte("part"), 0600)
		}
		engine, err := NewEngine(service, adapter, runtime, store, nil)
		require.NoError(t, err)
		return engine
	}
	advance := func(id uint) models.EpisodeProcessingRun {
		next, err := newEngine().Advance(ctx, id)
		require.NoError(t, err)
		return next
	}
	for i := 0; i < 3; i++ {
		step := advance(run.ID)
		require.Equal(t, models.ProcessingRunStatusWaitingExternal, step.Status, step.ErrorMessage)
	}
	detail, err := service.GetProcessingRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, 2, detail.Run.PartIndex)
	require.Equal(t, 1, detail.Run.CompletedParts)
	require.Nil(t, detail.CurrentArtifact)
	require.NotContains(t, string(mustJSON(t, detail)), "obcn_minute")
	// Simulate a lost worker after claiming the next segment.
	_, err = newEngine().claimExternalWait(ctx, run.ID)
	require.NoError(t, err)
	recovered, err := service.RecoverNonTerminalRuns(ctx, time.Now())
	require.NoError(t, err)
	require.Contains(t, recovered.RecoverableRunIDs, run.ID)
	failed := advance(run.ID)
	require.Equal(t, "audio_render_failed", failed.ErrorCode)
	retry, err := service.RetryProcessingRun(ctx, run.ID)
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		require.Equal(t, models.ProcessingRunStatusWaitingExternal, advance(retry.Run.ID).Status)
	}
	if paused {
		previous := artifactTestRequest(900)
		previous.EpisodeID = episode.ID
		original, err := store.Publish(ctx, previous)
		require.NoError(t, err)
		calls := 0
		ctx = airouting.WithTask(ctx, airouting.Task{ID: "synthesis", Authorized: func() bool { return true }, Dispatch: func(context.Context, airouting.Step) (airouting.Outcome, error) {
			calls++
			return airouting.Outcome{}, airouting.ErrPaused
		}})
		state := advance(retry.Run.ID)
		require.Equal(t, "episode_synthesis_paused", state.ErrorCode)
		require.Equal(t, 1, calls)
		require.Zero(t, runtime.ExecuteCallCount())
		require.Len(t, runner.calls, 12)
		var published int64
		require.NoError(t, db.Model(&models.EpisodeArtifactSet{}).Count(&published).Error)
		require.Zero(t, published)
		notes, err := os.ReadFile(filepath.Join(original.RootPath, "episode-notes.md"))
		require.NoError(t, err)
		require.Equal(t, previous.EpisodeNotes, string(notes))
		return
	}
	runtime.err = fmt.Errorf("synthesis offline")
	waiting := advance(retry.Run.ID)
	require.Equal(t, "episode_synthesis_failed", waiting.ErrorCode)
	require.NotNil(t, waiting.NextAttemptAt)
	runtime.err = nil
	service.now = func() time.Time { return waiting.NextAttemptAt.Add(time.Second) }
	// Both the current and a previously completed segment lose local
	// snapshots. Rebuild only those files through read-only remote calls.
	runner.steps = append(runner.steps, reads[3:]...)
	runner.steps = append(runner.steps, reads[:3]...)
	for _, idx := range []int{3, 9} {
		require.NoError(t, os.Remove(filepath.Join(runner.calls[idx].cwd, "detail", "transcript.txt")))
	}
	for i := 0; i < 3; i++ {
		state := advance(retry.Run.ID)
		require.Equal(t, models.ProcessingRunStatusWaitingExternal, state.Status, state.ErrorMessage)
	}
	completed := advance(retry.Run.ID)
	require.Equal(t, models.ProcessingRunStatusCompleted, completed.Status, completed.ErrorCode+" "+completed.ErrorMessage)
	if compress {
		require.NoFileExists(t, audio)
		source, err := disk.ResolveReadyAudio(ctx, episode.ID)
		require.NoError(t, err)
		require.Equal(t, completed.AudioDigest, source.SHA256)
		info, err := os.Stat(source.Path)
		require.NoError(t, err)
		require.True(t, os.SameFile(uploaded, info))
	}
	require.Equal(t, 1, planned)
	require.Len(t, runner.calls, 18)
	assertNoFeishuWriteCommands(t, runner.calls[12:])
	require.NotEqual(t, runner.calls[1].args[3], runner.calls[7].args[3])
	for _, idx := range []int{1, 7} {
		require.NoDirExists(t, runner.calls[idx].cwd)
	}
	require.Equal(t, 2, runtime.ExecuteCallCount())
	require.Equal(t, completed.ID, advance(completed.ID).ID)
	var count int64
	require.NoError(t, db.Model(&models.EpisodeArtifactSet{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
