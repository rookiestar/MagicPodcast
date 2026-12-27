package processing

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
)

func monoFixture(t *testing.T) (recoveryFixture, *Service) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	path := filepath.Join(t.TempDir(), "sample.mp3")
	require.NoError(t, exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=425:duration=10", "-b:a", "160k", path).Run())
	payload, err := os.ReadFile(path)
	require.NoError(t, err)
	f := newRecoveryFixture(t, payload)
	require.NoError(t, os.WriteFile(f.target, payload, 0600))
	_, src, err := f.audio.loadAndValidateEpisode(context.Background(), f.asset.EpisodeID)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&f.asset).Update("source_digest", src).Error)
	require.NoError(t, f.db.Model(&models.EpisodeProcessingRun{}).Where("id = ?", f.artifact.RunID).Update("processing_key", processingKey(f.asset.EpisodeID, f.asset.SHA256, f.artifact.PipelineVersion)).Error)
	focus := models.QueueStateFocus
	require.NoError(t, f.db.Create(&models.EpisodeTriageDecision{EpisodeID: f.asset.EpisodeID, State: models.TriageStateShortlisted, DecidedAt: f.now, QueueState: &focus, QueueUpdatedAt: &f.now}).Error)
	resolver, err := NewManagedAudioInputResolver(f.audio, f.artifact.PipelineVersion)
	require.NoError(t, err)
	return f, NewService(f.db, WithAudioPreparer(f.audio), WithAudioRecovery(f.recovery), WithProcessingInputResolver(resolver))
}

func TestManagedCompression(t *testing.T) {
	ctx := context.Background()
	f, s := monoFixture(t)
	id := f.artifact.ID
	require.NoError(t, f.db.Where("run_id = ?", f.artifact.RunID).Delete(&models.ProcessingCheckpoint{}).Error)
	item := s.PlaybackPreview(ctx, id)
	require.Positive(t, item.Estimated, item.Reason)
	require.NotEmpty(t, s.CompressHistory(ctx, HistorySelection{ID: id, AssetID: 999, Version: item.Version}).Reason)
	require.FileExists(t, f.target)
	link := f.target + ".shared"
	require.NoError(t, os.Link(f.target, link))
	require.NotEmpty(t, s.CompressHistory(ctx, item.Selection()).Reason)
	require.NoError(t, os.Remove(link))
	playing, err := os.Open(f.target)
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(playing.Fd()), syscall.LOCK_SH))
	require.Contains(t, s.CompressHistory(ctx, item.Selection()).Reason, "正在使用")
	require.NoError(t, playing.Close())
	require.FileExists(t, f.target)
	done := s.CompressHistory(ctx, item.Selection())
	require.Empty(t, done.Failure)
	require.Positive(t, done.Saved, done.Reason)
	require.NoFileExists(t, f.target)
	fresh := NewService(f.db, WithAudioPreparer(f.audio), WithAudioRecovery(f.recovery))
	played, err := fresh.GetArtifactAudio(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "audio/mp4", played.MediaType)
	require.Equal(t, item.Bytes-played.SizeBytes, done.Saved)
	require.Equal(t, 10, played.DurationSeconds)
	again := fresh.CompressHistory(ctx, item.Selection())
	require.Zero(t, again.Saved)
	require.Equal(t, "已压缩", again.Reason)
	var old models.EpisodeArtifactSet
	require.NoError(t, f.db.First(&old, id).Error)
	require.Equal(t, f.artifact.AudioSHA256, old.AudioSHA256)
	r := processingStartRequest(f.asset.EpisodeID)
	reused, err := s.StartEpisodeProcessing(ctx, r)
	require.NoError(t, err)
	require.True(t, reused.ReusedSuccessful)
	r.Force = true
	forced, err := s.StartEpisodeProcessing(ctx, r)
	require.NoError(t, err)
	require.Equal(t, played.SHA256, forced.Run.AudioDigest)
	require.NoError(t, os.WriteFile(played.Path, make([]byte, played.SizeBytes), 0600))
	_, err = fresh.GetArtifactAudio(ctx, id)
	require.Error(t, err)
	summary, err := f.recovery.Summary(ctx, f.artifact)
	require.NoError(t, err)
	require.False(t, summary.Recoverable)
	require.Contains(t, summary.ErrorMessage, "重新下载")
	_, err = f.recovery.Enqueue(ctx, id)
	require.Error(t, err)
	require.Zero(t, f.downloader.Calls())
}

func TestCompressionWaitsForPublication(t *testing.T) {
	ctx := context.Background()
	f, s := monoFixture(t)
	require.NoError(t, f.db.Model(&f.artifact).Update("is_current", false).Error)
	request := processingStartRequest(f.asset.EpisodeID)
	request.Force = true
	started, err := s.StartEpisodeProcessing(ctx, request)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&started.Run).Update("status", models.ProcessingRunStatusRunning).Error)
	next, err := s.compressManaged(ctx, f.asset, 0, started.Run.ID)
	require.NoError(t, err)
	require.FileExists(t, f.target)
	_, err = s.releaseConfirmedSource(ctx, next, 0)
	require.Error(t, err)
	require.FileExists(t, f.target)
	var run models.EpisodeProcessingRun
	require.NoError(t, f.db.First(&run, started.Run.ID).Error)
	require.Equal(t, next.SHA256, run.AudioDigest)
	require.NoError(t, f.db.Model(&run).Update("status", models.ProcessingRunStatusCompleted).Error)
	require.NoError(t, f.db.Model(&f.artifact).Updates(map[string]any{"audio_sha256": next.SHA256, "is_current": true}).Error)
	saved, err := s.releaseConfirmedSource(ctx, next, 0)
	require.NoError(t, err)
	require.Equal(t, f.asset.SizeBytes-next.SizeBytes, saved)
	require.NoFileExists(t, f.target)
	saved, err = s.releaseConfirmedSource(ctx, next, 0)
	require.NoError(t, err)
	require.Zero(t, saved)
}

func TestResumeInterruptedHistoricalReplacement(t *testing.T) {
	ctx := context.Background()
	f, s := monoFixture(t)
	installed, err := s.compressManaged(ctx, f.asset, f.artifact.ID, 0)
	require.NoError(t, err)
	require.FileExists(t, f.target)
	fresh := NewService(f.db, WithAudioPreparer(f.audio))
	preview := fresh.PlaybackPreview(ctx, f.artifact.ID)
	require.True(t, preview.Cleanup, preview.Reason)
	require.FileExists(t, f.target)
	result := fresh.CompressHistory(ctx, preview.Selection())
	require.Equal(t, f.asset.SizeBytes-installed.SizeBytes, result.Saved, result.Failure)
	require.NoFileExists(t, f.target)
	require.Zero(t, fresh.CompressHistory(ctx, preview.Selection()).Saved)
}

func TestCompressedDecodeFailureDoesNotRedownload(t *testing.T) {
	ctx := context.Background()
	f, s := monoFixture(t)
	f.audio.autoRecovery = true
	result := s.CompressHistory(ctx, s.PlaybackPreview(ctx, f.artifact.ID).Selection())
	require.Positive(t, result.Saved)
	ready, err := s.GetArtifactAudio(ctx, f.artifact.ID)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ready.Path, []byte("corrupt"), 0600))
	_, err = f.audio.PlanAudioParts(ctx, ready.Path)
	var adapter *AdapterError
	require.ErrorAs(t, err, &adapter)
	require.Equal(t, "compressed_audio_unavailable", adapter.ErrorCode)
	require.False(t, adapter.CanRetry)
	link, err := monoLink(f.db, f.asset.EpisodeID, f.asset.SHA256)
	require.NoError(t, err)
	require.Equal(t, models.EpisodeAudioAssetStatusFailed, link.Status)
	require.Zero(t, f.downloader.Calls())
}
