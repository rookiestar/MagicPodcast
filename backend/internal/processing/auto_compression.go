package processing

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"
)

// An atomic private marker records when the current opt-in started. Enabling
// compression must not silently change work already queued by a user.
const autoCompressionMarker = ".auto-compress"

func (store *DiskAudioStore) enabledSince() (time.Time, error) {
	info, err := os.Lstat(filepath.Join(store.root, autoCompressionMarker))
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != 0 {
		return time.Time{}, errors.New("压缩设置无效")
	}
	return info.ModTime(), nil
}

func (s *Service) AutoCompressionEnabled() (bool, error) {
	store, ok := s.audioPreparer.(*DiskAudioStore)
	if !ok {
		return false, ErrProcessingInputUnavailable
	}
	since, err := store.enabledSince()
	return !since.IsZero(), err
}

func (s *Service) SetAutoCompression(enabled bool) error {
	current, err := s.AutoCompressionEnabled()
	if err != nil || current == enabled {
		return err
	}
	store := s.audioPreparer.(*DiskAudioStore)
	path := filepath.Join(store.root, autoCompressionMarker)
	if !enabled {
		return os.Remove(path)
	}
	marker, err := os.CreateTemp(store.root, autoCompressionMarker+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(marker.Name())
	if err := marker.Close(); err != nil {
		return err
	}
	now := s.now().UTC()
	if err := os.Chtimes(marker.Name(), now, now); err != nil {
		return err
	}
	return os.Rename(marker.Name(), path)
}

func (s *Service) prepareUploadAudio(ctx context.Context, run *models.EpisodeProcessingRun) error {
	store, ok := s.audioPreparer.(*DiskAudioStore)
	if !ok {
		return nil
	}
	since, err := store.enabledSince()
	if err != nil {
		return NewAdapterError("compression_setting_invalid", "读取压缩设置失败，尚未上传音频。", true)
	}
	if since.IsZero() || run.CreatedAt.Before(since) {
		return nil
	}

	original, err := store.GetReady(ctx, run.EpisodeID)
	if err != nil || original.SHA256 != run.AudioDigest {
		return NewAdapterError("compression_audio_unavailable", "转写音频已变化或不可用，尚未上传。", true)
	}
	if _, _, compressed := monoOrigin(original); compressed {
		return nil
	}
	_, err = s.compressManaged(ctx, original, 0, run.ID)
	if errors.Is(err, errCompressionSkipped) {
		return nil
	}
	if err != nil {
		return NewAdapterError("audio_compression_failed", err.Error()+"，尚未上传。", true)
	}
	refreshed, err := s.getRunModel(ctx, run.ID)
	if err != nil {
		return NewAdapterError("compression_state_unavailable", "无法核对压缩结果，尚未上传。", true)
	}
	*run = refreshed
	return nil
}

func (s *Service) releasePublishedSource(ctx context.Context, run models.EpisodeProcessingRun) {
	store, ok := s.audioPreparer.(*DiskAudioStore)
	if !ok || run.Status != models.ProcessingRunStatusCompleted {
		return
	}
	// Lookup by the uploaded bytes, even if the enclosure URL changed during polling.
	asset, _, err := store.matchingRecording(s.db.WithContext(ctx), run.EpisodeID, run.AudioDigest)
	if err != nil || asset.SHA256 != run.AudioDigest || !isMonoPath(asset.RelativePath) {
		return
	}
	if _, err := s.releaseConfirmedSource(ctx, asset, 0); err != nil {
		logger.Warnf("processing run=%d published; original audio retained: %v", run.ID, err)
	}
}
