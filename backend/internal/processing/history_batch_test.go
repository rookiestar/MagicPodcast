package processing

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
)

// Use the same MP3 under a different episode so selection and deduplication
// must honor each artifact's identity even when the bytes match.
func historyEpisode(t *testing.T, f recoveryFixture, name string) (HistorySelection, string) {
	t.Helper()
	episode := createProcessingEpisode(t, f.db, false, name)
	original, err := os.ReadFile(f.target)
	require.NoError(t, err)
	a := f.asset
	a.ID, a.EpisodeID = 0, episode.ID
	a.RelativePath = fmt.Sprintf("episodes/%d/managed.mp3", episode.ID)
	path := filepath.Join(f.audio.root, a.RelativePath)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, original, 0600))
	require.NoError(t, f.db.Create(&a).Error)
	var run models.EpisodeProcessingRun
	require.NoError(t, f.db.First(&run, f.artifact.RunID).Error)
	run.ID, run.EpisodeID = 0, episode.ID
	run.ProcessingKey = processingKey(episode.ID, a.SHA256, run.PipelineVersion)
	require.NoError(t, f.db.Create(&run).Error)
	art := f.artifact
	art.ID, art.EpisodeID, art.RunID = 0, episode.ID, run.ID
	art.RootPath = t.TempDir()
	require.NoError(t, f.db.Create(&art).Error)
	return HistorySelection{ID: art.ID, AssetID: a.ID, Version: recordingVersion(art.ID, a.SHA256)}, path
}

func waitHistoryBatch(t *testing.T, s *Service) HistoryReport {
	t.Helper()
	var report HistoryReport
	require.Eventually(t, func() bool {
		var err error
		report, err = s.HistoryBatch()
		return err == nil && !report.Running
	}, 15*time.Second, 10*time.Millisecond)
	return report
}

func TestHistoryBatchSelectedOnly(t *testing.T) {
	f, s := monoFixture(t)
	ctx := context.Background()
	first := s.PlaybackPreview(context.Background(), f.artifact.ID).Selection()
	second, path := historyEpisode(t, f, "other")
	_, untouched := historyEpisode(t, f, "untouched")
	before, err := os.ReadFile(untouched)
	require.NoError(t, err)
	items, err := s.PlaybackCandidates(ctx)
	require.NoError(t, err)
	require.Len(t, items, 3)
	require.Positive(t, s.PlaybackPreview(ctx, first.ID).Estimated)
	empty, err := s.HistoryBatch()
	require.NoError(t, err)
	require.Empty(t, empty.Items)
	_, err = s.StartHistoryBatch(ctx, []HistorySelection{first, first})
	require.ErrorIs(t, err, ErrHistorySelection)
	require.NoFileExists(t, filepath.Join(f.audio.root, historyReportFile))

	// The first encode cannot be committed. The next selection still succeeds.
	require.NoError(t, os.WriteFile(filepath.Join(f.audio.root, monoFolder(f.asset.EpisodeID, f.asset.SHA256)), []byte("blocked"), 0600))
	scheduled, err := s.StartHistoryBatch(ctx, []HistorySelection{first, second})
	require.NoError(t, err)
	require.True(t, scheduled.Running)
	report := waitHistoryBatch(t, s)
	require.Len(t, report.Items, 2)
	require.Equal(t, historyFailed, report.Items[0].Status)
	require.Zero(t, report.Items[0].Saved)
	require.FileExists(t, f.target)
	require.Equal(t, historyDone, report.Items[1].Status)
	require.NotEmpty(t, report.Items[1].Title)
	require.NoFileExists(t, path)
	played, err := s.GetArtifactAudio(ctx, second.ID)
	require.NoError(t, err)
	require.Equal(t, int64(len(before))-played.SizeBytes, report.Items[1].Saved)
	require.Equal(t, historyPending, scheduled.Items[1].Status)
	fresh := NewService(f.db, WithAudioPreparer(f.audio))
	reloaded, err := fresh.HistoryBatch()
	require.NoError(t, err)
	require.Equal(t, report, reloaded)
	_, err = fresh.StartHistoryBatch(ctx, []HistorySelection{second})
	require.NoError(t, err)
	again := waitHistoryBatch(t, fresh)
	require.Equal(t, historySkipped, again.Items[0].Status)
	require.Zero(t, again.Items[0].Saved)
	after, err := os.ReadFile(untouched)
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.Zero(t, f.downloader.Calls())
}

func TestHistoryBatchStopAndRestart(t *testing.T) {
	f, s := monoFixture(t)
	s.history.allowSecond = func(string) bool { return false }
	first := s.PlaybackPreview(context.Background(), f.artifact.ID).Selection()
	second, path := historyEpisode(t, f, "pending")
	selected := []HistorySelection{first, second}
	_, err := s.StartHistoryBatch(context.Background(), selected)
	require.NoError(t, err)
	var inProgress HistoryReport
	require.Eventually(t, func() bool {
		var err error
		inProgress, err = s.HistoryBatch()
		return err == nil && inProgress.Items[0].Status == "running"
	}, 5*time.Second, time.Millisecond)
	_, err = s.StartHistoryBatch(context.Background(), selected)
	require.ErrorIs(t, err, ErrHistoryBusy)
	stopping, err := s.StopHistoryBatch()
	require.NoError(t, err)
	require.True(t, stopping.Stopping)
	stopped := waitHistoryBatch(t, s)
	require.Equal(t, historyDone, stopped.Items[0].Status)
	require.Equal(t, historyPending, stopped.Items[1].Status)
	require.FileExists(t, path)

	// Crash after removing the old file, before saving the next progress report.
	require.NoError(t, saveHistoryReport(f.audio.root, inProgress))
	fresh := NewService(f.db, WithAudioPreparer(f.audio))
	recovered, err := fresh.HistoryBatch()
	require.NoError(t, err)
	require.False(t, recovered.Running)
	require.Equal(t, historyDone, recovered.Items[0].Status)
	require.Equal(t, stopped.Items[0].Saved, recovered.Items[0].Saved)
	require.Equal(t, historyPending, recovered.Items[1].Status)
	require.FileExists(t, path)

	// A crash while the original remains does not count projected savings.
	inProgress.Items[0] = stopped.Items[0]
	inProgress.Items[1].Status = "running"
	require.NoError(t, saveHistoryReport(f.audio.root, inProgress))
	fresh = NewService(f.db, WithAudioPreparer(f.audio))
	recovered, err = fresh.HistoryBatch()
	require.NoError(t, err)
	require.Equal(t, historyFailed, recovered.Items[1].Status)
	require.Zero(t, recovered.Items[1].Saved)
	require.FileExists(t, path)

	// A stale selection cannot be silently rebound to the actual asset ID.
	second.AssetID += 100
	_, err = fresh.StartHistoryBatch(context.Background(), []HistorySelection{second})
	require.NoError(t, err)
	changed := waitHistoryBatch(t, fresh)
	require.Equal(t, historySkipped, changed.Items[0].Status)
	require.Equal(t, second.AssetID, changed.Items[0].AssetID)
	require.FileExists(t, path)
}

func TestHistoryBatchPausesForDiskSpace(t *testing.T) {
	f, s := monoFixture(t)
	s.history.allowSecond = func(string) bool { return false }
	ctx := context.Background()
	first := s.PlaybackPreview(ctx, f.artifact.ID).Selection()
	second, untouched := historyEpisode(t, f, "pending")
	// Keep decoding and probing real, then simulate an encoder running out
	// of space after opening the temporary file. Never fill the actual disk.
	tool, err := exec.LookPath("ffmpeg")
	require.NoError(t, err)
	dir := t.TempDir()
	script := `#!/bin/sh
for arg do
 case "$arg" in
 */.encoding-*.m4a)
   printf partial > "$arg"
   echo 'Error writing trailer: No space left on device' >&2
   exit 1;;
 esac
done
exec "` + tool + `" "$@"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(script), 0700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err = s.StartHistoryBatch(ctx, []HistorySelection{first, second})
	require.NoError(t, err)
	report := waitHistoryBatch(t, s)
	require.FileExists(t, f.target)
	require.FileExists(t, untouched)
	staging, err := filepath.Glob(filepath.Join(filepath.Dir(f.target), ".encoding-*"))
	require.NoError(t, err)
	require.Empty(t, staging)
	require.Contains(t, report.Message, "空间不足")
	require.Equal(t, historyFailed, report.Items[0].Status)
	require.Equal(t, historyPending, report.Items[1].Status)
	require.Zero(t, report.Items[0].Saved)
}

func TestHistoryBatchCleanupRestart(t *testing.T) {
	for _, published := range []bool{false, true} {
		t.Run(fmt.Sprintf("published=%t", published), func(t *testing.T) {
			f, s := monoFixture(t)
			ctx := context.Background()
			old := s.PlaybackPreview(ctx, f.artifact.ID).Selection()
			installed, err := s.compressManaged(ctx, f.asset, f.artifact.ID, 0)
			require.NoError(t, err)
			if published {
				require.NoError(t, f.db.Model(&f.artifact).Update("audio_sha256", installed.SHA256).Error)
			}
			preview := s.PlaybackPreview(ctx, f.artifact.ID)
			require.True(t, preview.Cleanup, "%+v", preview)
			require.Equal(t, old.AssetID, preview.AssetID)
			_, err = s.StartHistoryBatch(ctx, []HistorySelection{old})
			require.NoError(t, err)
			require.Equal(t, historySkipped, waitHistoryBatch(t, s).Items[0].Status)
			require.FileExists(t, f.target)
			inProgress := HistoryReport{Running: true, Items: []HistoryBatchItem{{CompressionItem: preview, Status: historyRunning}}}
			_, err = s.StartHistoryBatch(ctx, []HistorySelection{preview.Selection()})
			require.NoError(t, err)
			done := waitHistoryBatch(t, s).Items[0]
			require.Equal(t, historyDone, done.Status, "%+v", done)
			require.Equal(t, f.asset.SizeBytes-installed.SizeBytes, done.Saved)
			require.NoFileExists(t, f.target)
			require.NoError(t, saveHistoryReport(f.audio.root, inProgress))
			fresh := NewService(f.db, WithAudioPreparer(f.audio))
			recovered, err := fresh.HistoryBatch()
			require.NoError(t, err)
			require.Equal(t, historyDone, recovered.Items[0].Status)
			require.Equal(t, done.Saved, recovered.Items[0].Saved)
		})
	}
}

func TestHistoryBatchParallelStop(t *testing.T) {
	f, s := monoFixture(t)
	ctx := context.Background()
	first := s.PlaybackPreview(ctx, f.artifact.ID).Selection()
	second, _ := historyEpisode(t, f, "second")
	third, _ := historyEpisode(t, f, "third")
	fourth, _ := historyEpisode(t, f, "fourth")
	fifth, untouched := historyEpisode(t, f, "fifth")
	tool, err := exec.LookPath("ffmpeg")
	require.NoError(t, err)
	dir := t.TempDir()
	// Gate each encoder independently to force out-of-order completion.
	gate := filepath.Join(dir, "release")
	script := `#!/bin/sh
for arg do
 case "$arg" in
 */.encoding-*.m4a)
    episode=$(basename "$(dirname "$arg")")
    touch "` + dir + `/started-$episode"
    n=0
    while [ ! -f "` + gate + `-$episode" ] && [ "$n" -lt 200 ]; do
      sleep 0.05
      n=$((n+1))
    done;;
 esac
done
exec "` + tool + `" "$@"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(script), 0700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	var enough atomic.Bool
	enough.Store(true)
	s.history.allowSecond = func(string) bool { return enough.Load() }
	_, err = s.StartHistoryBatch(ctx, []HistorySelection{first, second, third, fourth, fifth})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		files, _ := filepath.Glob(filepath.Join(dir, "started-*"))
		return len(files) >= 2
	}, 5*time.Second, 10*time.Millisecond)
	release := func(episode uint) {
		require.NoError(t, os.WriteFile(fmt.Sprintf("%s-%d", gate, episode), nil, 0600))
	}
	enough.Store(false)
	release(s.PlaybackPreview(ctx, second.ID).EpisodeID)
	// While the first encoder is still running, a drop below 2 GiB
	// prevents the scheduler from filling the vacant slot.
	require.Eventually(t, func() bool {
		r, err := s.HistoryBatch()
		return err == nil && r.Items[1].Status == historyDone
	}, 5*time.Second, 10*time.Millisecond)
	low, err := s.HistoryBatch()
	require.NoError(t, err)
	require.Equal(t, historyRunning, low.Items[0].Status)
	require.Equal(t, historyPending, low.Items[2].Status)
	enough.Store(true)
	release(f.asset.EpisodeID)
	require.Eventually(t, func() bool {
		files, _ := filepath.Glob(filepath.Join(dir, "started-*"))
		return len(files) == 4
	}, 5*time.Second, 10*time.Millisecond)
	stopping, err := s.StopHistoryBatch()
	require.NoError(t, err)
	require.True(t, stopping.Stopping)
	require.Equal(t, historyRunning, stopping.Items[2].Status)
	require.Equal(t, historyRunning, stopping.Items[3].Status)
	release(s.PlaybackPreview(ctx, third.ID).EpisodeID)
	release(s.PlaybackPreview(ctx, fourth.ID).EpisodeID)
	done := waitHistoryBatch(t, s)
	require.Equal(t, historyDone, done.Items[0].Status, "%+v", done.Items[0])
	require.Equal(t, historyDone, done.Items[1].Status, "%+v", done.Items[1])
	require.Equal(t, historyDone, done.Items[2].Status)
	require.Equal(t, historyDone, done.Items[3].Status)
	require.Equal(t, historyPending, done.Items[4].Status)
	require.FileExists(t, untouched)
	require.NoError(t, saveHistoryReport(f.audio.root, stopping))
	fresh := NewService(f.db, WithAudioPreparer(f.audio))
	recovered, err := fresh.HistoryBatch()
	require.NoError(t, err)
	require.False(t, recovered.Running)
	for i := range 4 {
		require.Equal(t, historyDone, recovered.Items[i].Status)
		require.Positive(t, recovered.Items[i].Saved)
		require.Equal(t, done.Items[i].Saved, recovered.Items[i].Saved)
	}
}
