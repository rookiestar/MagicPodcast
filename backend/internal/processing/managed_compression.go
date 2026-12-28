package processing

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gorm.io/gorm"
	"magicpodcast/internal/models"
)

// Store the input digest in the managed path so published transcripts stay
// immutable. The asset row always identifies the bytes used for the next upload.
func monoFolder(episodeID uint, digest string) string {
	return fmt.Sprintf("episodes/%d/mono-%s", episodeID, digest)
}

func monoOrigin(asset models.EpisodeAudioAsset) (string, string, bool) {
	dir := filepath.Dir(asset.RelativePath)
	digest := strings.TrimPrefix(filepath.Base(dir), "mono-")
	name := strings.TrimSuffix(filepath.Base(asset.RelativePath), ".m4a")
	if !sha256Pattern.MatchString(digest) || dir != monoFolder(asset.EpisodeID, digest) ||
		name == "" || name == "." || name == ".." || asset.RelativePath != filepath.Join(dir, name+".m4a") {
		return "", "", false
	}
	return digest, filepath.Join(filepath.Dir(dir), name), true
}

// Retain the source relationship even if the file goes missing and the
// downloader invalidates its row. Never serve a failed row as playable audio.
func monoLink(db *gorm.DB, episodeID uint, digest string) (models.EpisodeAudioAsset, error) {
	var asset models.EpisodeAudioAsset
	if !sha256Pattern.MatchString(digest) {
		return asset, ErrInvalidArtifact
	}
	err := db.Where("episode_id = ? AND ((sha256 = ? AND relative_path LIKE ?) OR relative_path LIKE ?)", episodeID, digest, fmt.Sprintf("episodes/%d/mono-%%/%%", episodeID), monoFolder(episodeID, digest)+"/%").Order("id DESC").First(&asset).Error
	if err == nil {
		if _, _, ok := monoOrigin(asset); !ok {
			return asset, ErrArtifactAudioMismatch
		}
	}
	return asset, err
}

// A ready row can outlive its file. Try all recordings linked to this
// exact content before reporting a missing file or a changed enclosure.
func (store *DiskAudioStore) matchingRecording(db *gorm.DB, episodeID uint, digest string) (models.EpisodeAudioAsset, ReadyAudio, error) {
	var empty models.EpisodeAudioAsset
	if episodeID == 0 || !sha256Pattern.MatchString(digest) {
		return empty, ReadyAudio{}, ErrInvalidArtifact
	}
	var invalid error
	for attempt := 0; attempt < 2; attempt++ {
		var candidates []models.EpisodeAudioAsset
		if err := db.Where("episode_id = ? AND status = ? AND (sha256 = ? OR relative_path LIKE ?)",
			episodeID, models.EpisodeAudioAssetStatusReady, digest, monoFolder(episodeID, digest)+"/%").
			Order("id DESC").Find(&candidates).Error; err != nil {
			return empty, ReadyAudio{}, err
		}
		for _, a := range candidates {
			if a.SHA256 != digest {
				if origin, _, ok := monoOrigin(a); !ok || origin != digest {
					continue
				}
			}
			audio, err := store.resolveReadyAsset(a)
			if err == nil {
				return a, audio, nil
			}
			invalid = err
		}
		if attempt != 0 {
			break
		}
		previous, err := monoLink(db, episodeID, digest)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			break
		}
		if err != nil {
			return empty, ReadyAudio{}, err
		}
		origin, _, _ := monoOrigin(previous)
		if origin == digest {
			break
		}
		digest = origin
	}
	if invalid != nil {
		return empty, ReadyAudio{}, invalid
	}
	return empty, ReadyAudio{}, gorm.ErrRecordNotFound
}

func (s *Service) artifactRecording(ctx context.Context, art models.EpisodeArtifactSet) (ReadyAudio, error) {
	if store, ok := s.audioPreparer.(*DiskAudioStore); ok {
		_, audio, err := store.matchingRecording(s.db.WithContext(ctx), art.EpisodeID, art.AudioSHA256)
		return audio, err
	}
	return s.audioPreparer.ResolveReadyAudioByDigest(ctx, art.EpisodeID, art.AudioSHA256)
}

// A historical replacement must not turn the next scheduler tick into a new upload.
func (s *Service) reusableKeys(tx *gorm.DB, episodeID uint, input ProcessingInput) ([]string, error) {
	keys := []string{processingKey(episodeID, input.AudioDigest, input.PipelineVersion)}
	if _, ok := s.audioPreparer.(*DiskAudioStore); !ok {
		return keys, nil
	}
	asset, err := monoLink(tx, episodeID, input.AudioDigest)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return keys, nil
	}
	if err != nil {
		return nil, err
	}
	if digest, _, ok := monoOrigin(asset); ok {
		if digest == input.AudioDigest {
			digest = asset.SHA256
		}
		keys = append(keys, processingKey(episodeID, digest, input.PipelineVersion))
	}
	return keys, nil
}

// The asset ID survives in-place conversion. Bind confirmation to the exact
// file that was previewed so it cannot later authorize a different operation.
func recordingVersion(id uint, digest string) string {
	return digestBytes([]byte(fmt.Sprintf("%d/%s", id, digest)))[:32]
}

func (a ReadyAudio) MediaETag(id uint) string { return `"` + recordingVersion(id, a.SHA256) + `"` }

type CompressionItem struct {
	EpisodeID  uint   `json:"episodeId"`
	Version    string `json:"version,omitempty"`
	Cleanup    bool   `json:"cleanup,omitempty"`
	outOfSpace bool
	ID         uint   `json:"id"`
	AssetID    uint   `json:"assetId"`
	Title      string `json:"title"`
	Bytes      int64  `json:"bytes"`
	Estimated  int64  `json:"estimated"`
	Saved      int64  `json:"saved"`
	Reason     string `json:"reason,omitempty"`
	Failure    string `json:"failure,omitempty"`
}

func (s *Service) PlaybackCandidates(ctx context.Context) ([]CompressionItem, error) {
	rows := make([]CompressionItem, 0)
	err := s.db.WithContext(ctx).Model(&models.EpisodeArtifactSet{}).Joins("JOIN episodes ON episodes.id = episode_artifact_sets.episode_id").
		Select("episode_artifact_sets.id, episode_artifact_sets.episode_id, episodes.title").Where("is_current = ? AND episodes.deleted_at IS NULL", true).Order("episode_artifact_sets.id DESC").Scan(&rows).Error
	return rows, err
}

var errAudioChanged = errors.New("音频或发布版本已变化，请刷新")
var errAudioBusy = errors.New("音频正在使用或由其他记录共享")

func (store *DiskAudioStore) checkCompression(db *gorm.DB, a models.EpisodeAudioAsset, artifactID, runID uint) error {
	var count int64
	if artifactID != 0 {
		var art models.EpisodeArtifactSet
		err := db.Where("id = ? AND episode_id = ? AND is_current = ? AND episode_id IN (?)", artifactID, a.EpisodeID, true, db.Model(&models.Episode{}).Select("id")).First(&art).Error
		if err != nil {
			return errAudioChanged
		}
		asset, _, err := store.matchingRecording(db, a.EpisodeID, art.AudioSHA256)
		if err != nil || asset.ID != a.ID || asset.SHA256 != a.SHA256 {
			return errAudioChanged
		}
	}
	if err := db.Model(&models.EpisodeAudioAsset{}).Where("relative_path = ? AND id <> ?", a.RelativePath, a.ID).Count(&count).Error; err != nil || count != 0 {
		return errAudioBusy
	}
	if err := db.Model(&models.EpisodeProcessingRun{}).Where("episode_id = ? AND status IN ? AND id <> ?", a.EpisodeID, models.ProcessingRunActiveStatuses, runID).Count(&count).Error; err != nil || count != 0 {
		return errAudioBusy
	}
	if pending, err := unresolvedUpload(db, a.EpisodeID); err != nil || pending != nil {
		return errors.New("上传结果待确认")
	}
	if err := db.Model(&models.EpisodeArtifactAudioRecovery{}).Where("episode_id = ? AND status IN ?", a.EpisodeID, []string{models.EpisodeArtifactAudioRecoveryStatusQueued, models.EpisodeArtifactAudioRecoveryStatusDownloading}).Count(&count).Error; err != nil || count != 0 {
		return errors.New("音频正在恢复")
	}
	return nil
}

func (s *Service) compressionInput(ctx context.Context, id uint) (CompressionItem, models.EpisodeAudioAsset) {
	item := CompressionItem{ID: id}
	db := s.db.WithContext(ctx)
	store, ok := s.audioPreparer.(*DiskAudioStore)
	var art models.EpisodeArtifactSet
	if !ok || id == 0 || db.Where("is_current = ?", true).First(&art, id).Error != nil {
		item.Reason = "当前转写不可用"
		return item, models.EpisodeAudioAsset{}
	}
	a, audio, err := store.matchingRecording(db, art.EpisodeID, art.AudioSHA256)
	if err != nil {
		item.Reason = "找不到匹配的本机音频"
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			item.Reason = "本机音频缺失或校验失败"
		}
		return item, a
	}
	item.AssetID = a.ID
	item.EpisodeID = art.EpisodeID
	item.Version = recordingVersion(id, a.SHA256)
	item.Bytes = audio.SizeBytes
	if digest, relative, compressed := monoOrigin(a); compressed {
		item.Reason = "已压缩"
		// A crash can leave a verified file registered but not yet reclaimed.
		// Retrying that confirmed historical item only removes its own original.
		path, err := store.managedPath(relative)
		if err != nil {
			return item, a
		}
		info, err := os.Lstat(path)
		if err != nil {
			return item, a
		}
		if !singleAudioFile(info) || store.verifyReadyAssetDigest(path, info, digest) != nil || info.Size() <= a.SizeBytes {
			item.Reason = "原件已变化，暂不清理"
			return item, a
		}
		if art.AudioSHA256 != a.SHA256 {
			var runs int64
			if db.Model(&models.EpisodeProcessingRun{}).Where("episode_id = ? AND audio_digest = ?", a.EpisodeID, a.SHA256).Count(&runs).Error != nil || runs != 0 {
				item.Reason = "等待转写成功，原件已保留"
				return item, a
			}
		}
		if err := store.checkCompression(db, a, 0, 0); err != nil {
			item.Reason = err.Error()
			return item, a
		}
		item.Bytes = info.Size()
		item.Estimated = info.Size() - a.SizeBytes
		item.Reason = ""
		item.Cleanup = true
		return item, a
	}
	ms, err := playbackDuration(ctx, audio.Path)
	if err != nil {
		item.Reason = "无法读取音频时长"
		return item, a
	}
	item.Estimated, item.Reason = playbackSavings(audio.SizeBytes, ms)
	if item.Reason == "" {
		if err := store.checkCompression(db, a, id, 0); err != nil {
			item.Reason = err.Error()
		}
	}
	return item, a
}

func (s *Service) PlaybackPreview(ctx context.Context, id uint) CompressionItem {
	item, _ := s.compressionInput(ctx, id)
	return item
}

func (item CompressionItem) Selection() HistorySelection {
	return HistorySelection{ID: item.ID, AssetID: item.AssetID, Version: item.Version}
}

func (s *Service) CompressHistory(ctx context.Context, selection HistorySelection) CompressionItem {
	item, a := s.compressionInput(ctx, selection.ID)
	return s.applyHistory(ctx, selection, item, a)
}

func (s *Service) applyHistory(ctx context.Context, selection HistorySelection, item CompressionItem, a models.EpisodeAudioAsset) CompressionItem {
	if item.Reason != "" {
		return item
	}
	if item.Selection() != selection {
		item.Reason = errAudioChanged.Error()
		return item
	}
	next := a
	var err error
	if !item.Cleanup {
		next, err = s.compressManaged(ctx, a, selection.ID, 0)
	}
	if err != nil {
		if errors.Is(err, errCompressionSkipped) || errors.Is(err, errAudioChanged) || errors.Is(err, errAudioBusy) {
			item.Reason = err.Error()
		} else {
			item.Failure = err.Error()
			item.outOfSpace = errors.Is(err, errCompressionSpace)
		}
		return item
	}
	item.Saved, err = s.releaseConfirmedSource(ctx, next, selection.ID)
	if err != nil {
		item.outOfSpace = errors.Is(err, errCompressionSpace)
		item.Failure = err.Error()
	}
	return item
}

// runID is set only before the first upload. Change the run and asset together,
// so a restart cannot send one file under the digest of another.
func (s *Service) compressManaged(ctx context.Context, a models.EpisodeAudioAsset, artifactID, runID uint) (models.EpisodeAudioAsset, error) {
	store, ok := s.audioPreparer.(*DiskAudioStore)
	if !ok || (artifactID == 0) == (runID == 0) || filepath.Dir(a.RelativePath) != fmt.Sprintf("episodes/%d", a.EpisodeID) {
		return a, errAudioChanged
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	db := s.db.WithContext(ctx)
	if err := store.checkCompression(db, a, artifactID, runID); err != nil {
		return a, err
	}
	original, err := store.resolveReadyAsset(a)
	if err != nil {
		return a, errAudioChanged
	}
	parent := filepath.Dir(original.Path)
	lock, err := os.Open(parent)
	if err != nil {
		return a, errAudioChanged
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return a, errAudioBusy
	}
	if info, err := os.Lstat(original.Path); err != nil || !singleAudioFile(info) {
		return a, errAudioBusy
	}
	// Only this episode's encoder owns these private staging files under the lock.
	entries, err := os.ReadDir(parent)
	if err != nil {
		return a, errAudioChanged
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".encoding-") && strings.HasSuffix(entry.Name(), ".m4a") && entry.Type().IsRegular() {
			_ = os.Remove(filepath.Join(parent, entry.Name()))
		}
	}
	encoded, err := encodeMono(ctx, original, compressionFits)
	if err != nil {
		return a, err
	}
	defer os.Remove(encoded.Path)
	next := a
	next.RelativePath = filepath.Join(monoFolder(a.EpisodeID, a.SHA256), filepath.Base(original.Path)+".m4a")
	next.SHA256, next.SizeBytes, next.DurationSeconds = encoded.SHA256, encoded.SizeBytes, encoded.DurationSeconds
	next.MediaType, next.Extension = encoded.MediaType, "m4a"
	dst, err := store.managedPath(next.RelativePath)
	if err != nil || store.validateRecoveryTarget(dst, true) != nil {
		if !compressionFits(parent, 0) {
			return a, errCompressionSpace
		}
		return a, errors.New("无法写入压缩目录")
	}
	if _, err = store.resolveReadyAsset(a); err != nil {
		return a, errAudioChanged
	}
	// A historical replacement must yield to in-flight media responses.
	source, err := os.OpenFile(original.Path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return a, errAudioChanged
	}
	defer source.Close()
	if err := syscall.Flock(int(source.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return a, errAudioBusy
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := store.checkCompression(tx, a, artifactID, runID); err != nil {
			return err
		}
		if runID != 0 {
			var run models.EpisodeProcessingRun
			if tx.Where("id = ? AND episode_id = ? AND audio_digest = ? AND status = ?", runID, a.EpisodeID, a.SHA256, models.ProcessingRunStatusRunning).First(&run).Error != nil {
				return errAudioChanged
			}
			if err := tx.Model(&run).Updates(map[string]any{"audio_digest": next.SHA256, "processing_key": processingKey(a.EpisodeID, next.SHA256, run.PipelineVersion)}).Error; err != nil {
				return errAudioChanged
			}
		}
		result := tx.Model(&models.EpisodeAudioAsset{}).
			Where("id = ? AND sha256 = ? AND relative_path = ? AND status = ?", a.ID, a.SHA256, a.RelativePath, models.EpisodeAudioAssetStatusReady).
			Updates(map[string]any{
				"sha256": next.SHA256, "relative_path": next.RelativePath,
				"media_type": next.MediaType, "extension": next.Extension,
				"size_bytes": next.SizeBytes, "duration_seconds": next.DurationSeconds,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errAudioChanged
		}
		if runID != 0 {
			outcome := fmt.Sprintf("completed:%d:%d", a.SizeBytes, next.SizeBytes)
			if err := s.compressionEvent(tx, runID, outcome); err != nil {
				return err
			}
		}
		if err := os.Rename(encoded.Path, dst); err != nil {
			return storageFailure(err, "压缩音频保存失败")
		}
		if _, err := store.resolveReadyAsset(next); err != nil {
			_ = os.Remove(dst)
			return errAudioChanged
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errCompressionSpace) || errors.Is(err, errAudioChanged) || errors.Is(err, errAudioBusy) {
			return a, err
		}
		return a, storageFailure(err, "压缩登记失败，已保留原件")
	}
	return next, nil
}

func singleAudioFile(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && stat.Nlink == 1
}

// Never delete by a supplied filename. Derive it from the registered file,
// then verify the published artifact, both files and other owners.
func (s *Service) releaseConfirmedSource(ctx context.Context, a models.EpisodeAudioAsset, artifactID uint) (int64, error) {
	digest, relative, ok := monoOrigin(a)
	store, managed := s.audioPreparer.(*DiskAudioStore)
	if !ok || !managed {
		return 0, errAudioChanged
	}
	db := s.db.WithContext(ctx)
	if _, err := store.resolveReadyAsset(a); err != nil {
		return 0, errAudioChanged
	}
	path, err := store.managedPath(relative)
	if err != nil {
		return 0, errAudioChanged
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil || !singleAudioFile(info) || info.Size() <= a.SizeBytes || store.verifyReadyAssetDigest(path, info, digest) != nil {
		return 0, errAudioChanged
	}
	var count int64
	published := db.Model(&models.EpisodeArtifactSet{}).Where("episode_id = ? AND is_current = ?", a.EpisodeID, true)
	if artifactID != 0 {
		published = published.Where("id = ? AND audio_sha256 IN ?", artifactID, []string{digest, a.SHA256})
	} else {
		published = published.Where("audio_sha256 = ?", a.SHA256)
	}
	if published.Count(&count).Error != nil || count != 1 {
		return 0, errAudioChanged
	}
	if db.Model(&models.EpisodeAudioAsset{}).Where("id = ? AND sha256 = ? AND relative_path = ? AND status = ?", a.ID, a.SHA256, a.RelativePath, models.EpisodeAudioAssetStatusReady).Count(&count).Error != nil || count != 1 {
		return 0, errAudioChanged
	}
	if db.Model(&models.EpisodeAudioAsset{}).Where("relative_path = ?", relative).Count(&count).Error != nil || count != 0 {
		return 0, errAudioBusy
	}
	if err := store.checkCompression(db, a, 0, 0); err != nil {
		return 0, err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) || !info.ModTime().Equal(current.ModTime()) || current.Size() != info.Size() || !singleAudioFile(current) {
		return 0, errAudioChanged
	}
	if err := os.Remove(path); err != nil {
		return 0, storageFailure(err, "压缩完成，原件移除失败")
	}
	return info.Size() - a.SizeBytes, nil
}

// Download only the enclosure. Never create a processing run or contact Drive.
func (s *Service) RequestSourceDownload(ctx context.Context, id uint) error {
	db := s.db.WithContext(ctx)
	var art models.EpisodeArtifactSet
	if id == 0 || db.Where("is_current = ?", true).First(&art, id).Error != nil {
		return ErrArtifactNotFound
	}
	if _, err := monoLink(db, art.EpisodeID, art.AudioSHA256); err != nil || s.audioPreparer == nil {
		return ErrInvalidArtifact
	}
	if _, ok := s.matchingManagedAudio(ctx, art); ok {
		return nil
	}
	if _, found, err := s.findActiveRun(ctx, art.EpisodeID); err != nil || found {
		return errAudioBusy
	}
	if pending, err := unresolvedUpload(db, art.EpisodeID); err != nil || pending != nil {
		return errAudioBusy
	}
	queued, err := s.audioPreparer.Enqueue(ctx, art.EpisodeID)
	if err != nil {
		return err
	}
	if queued.ReusedReady {
		return ErrArtifactAudioMismatch
	}
	return nil
}

func (s *Service) sourceDownloadStatus(ctx context.Context, art models.EpisodeArtifactSet) *AudioRecoverySummary {
	result := &AudioRecoverySummary{ErrorCode: "compressed_audio_unavailable", ErrorMessage: "可从节目源重新下载，仅在内容匹配时用于回听。"}
	latest, err := s.GetLatestEpisodeAudioAsset(ctx, art.EpisodeID)
	if err != nil {
		return result
	}
	switch latest.Status {
	case models.EpisodeAudioAssetStatusDownloading, models.EpisodeAudioAssetStatusQueued:
		result.Status = latest.Status
		result.ErrorMessage = "正在从节目源下载，逐字稿仍可阅读。"
	case models.EpisodeAudioAssetStatusReady:
		if _, err := s.audioPreparer.ResolveReadyAudio(ctx, art.EpisodeID); err == nil {
			result.ErrorCode = "source_audio_mismatch"
			result.ErrorMessage = "节目源的音频已变化，无法与这份逐字稿匹配。"
		}
	case models.EpisodeAudioAssetStatusFailed:
		result.ErrorMessage = "节目源下载失败，可稍后重试。"
	}
	return result
}

// Keep the path on the failed row so the original digest still binds the
// transcript to a user-requested source download.
func (store *DiskAudioStore) rejectCompressedAudio(ctx context.Context, relative, message string) error {
	result := store.db.WithContext(ctx).Model(&models.EpisodeAudioAsset{}).
		Where("relative_path = ? AND status = ?", relative, models.EpisodeAudioAssetStatusReady).
		Updates(map[string]any{"status": models.EpisodeAudioAssetStatusFailed, "error_code": "compressed_audio_unavailable", "error_message": message, "failed_at": store.now().UTC()})
	if result.Error != nil || result.RowsAffected != 1 {
		return NewAdapterError(AudioErrorStorageFailed, "无法登记压缩音频错误。", false)
	}
	return NewAdapterError("compressed_audio_unavailable", message, false)
}
