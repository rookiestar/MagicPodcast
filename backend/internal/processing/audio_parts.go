package processing

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"
)

const (
	maxUploadDuration       = 6 * time.Hour
	maxUploadBytes    int64 = 6_000_000_000
	partOverlapMS     int64 = 15_000
	// Do not let a feed supply a playlist, network input or arbitrary demuxer.
	audioDemuxers = "wav,mp3,mov,mp4,m4a,3gp,3g2,mj2,aac,ogg,asf,amr,avi,mpeg,flv"
)

type audioPart struct {
	StartMS int64 `json:"start_ms"`
	EndMS   int64 `json:"end_ms"`
}

// PlanAudioParts also records the measured duration for playback. A replaced
// asset has a different immutable relative path, so it cannot inherit this value.
func (s *DiskAudioStore) PlanAudioParts(ctx context.Context, path string) ([]audioPart, error) {
	relative, err := filepath.Rel(s.root, path)
	if err != nil || pathEscapesRoot(relative) {
		return nil, NewAdapterError(AudioErrorReadyFileInvalid, "音频路径无效，请重新准备音频。", false)
	}
	parts, ms, err := inspectAudio(ctx, path)
	if err != nil {
		if isMonoPath(path) && isDecodeFailureClass(err) {
			// A compressed asset must never enter automatic download recovery.
			return nil, s.rejectCompressedAudio(ctx, relative, "压缩音频无法解码，请从节目源重新下载。")
		}
		// #669：坏缓存自动重取——解码失败的托管文件退出本次复用（保留内容
		// 校验值供「同内容停止」判定），允许既有 reconcile 重新下载并验证
		// 替代文件；关闭开关即保持旧行为（缓存原样保留）。
		if s.autoRecovery && isDecodeFailureClass(err) {
			if invalidateErr := s.invalidateReadyAssetForDecodeFailure(ctx, relative); invalidateErr != nil {
				return nil, invalidateErr
			}
		}
		return nil, err
	}
	result := s.db.WithContext(ctx).Model(&models.EpisodeAudioAsset{}).
		Where("relative_path = ? AND status = ?", filepath.ToSlash(relative), models.EpisodeAudioAssetStatusReady).
		UpdateColumn("duration_seconds", (ms+999)/1000)
	if result.Error != nil || result.RowsAffected != 1 {
		return nil, NewAdapterError(AudioErrorStorageFailed, "无法记录音频实际时长，请检查音频后重试。", true)
	}
	if err := s.enforceMeasuredDuration(ctx, relative, (ms+999)/1000); err != nil {
		return nil, err
	}
	return parts, nil
}

// enforceMeasuredDuration 落实 #670 的偏短分级：
//   - off：不判定；
//   - log（未校准前生产缺省）：只记录，不改变流程；
//   - block：可疑即退出缓存并复核一次（引擎交还音频准备重取）；两次均可疑
//     且无独立证据时以 audio_duration_unresolved 终止本次运行（手动重新
//     检查单独留痕，不自动放行）。
func (s *DiskAudioStore) enforceMeasuredDuration(ctx context.Context, relativePath string, measuredSeconds int64) error {
	mode := s.durationCheckMode
	if mode == "" || mode == DurationCheckOff {
		return nil
	}
	var asset models.EpisodeAudioAsset
	if err := s.db.WithContext(ctx).
		Where("relative_path = ? AND status = ?", filepath.ToSlash(relativePath), models.EpisodeAudioAssetStatusReady).
		First(&asset).Error; err != nil {
		return NewAdapterError(AudioErrorStorageFailed, "无法读取音频资产进行时长核对，请重试。", true)
	}
	var declared int64
	if err := s.db.WithContext(ctx).Model(&models.Episode{}).
		Select("duration").
		Where("id = ?", asset.EpisodeID).
		Scan(&declared).Error; err != nil {
		return NewAdapterError(AudioErrorStorageFailed, "无法读取节目标注时长，请重试。", true)
	}
	verdict := evaluateDurationSuspicion(measuredSeconds, declared)
	if !verdict.Suspicious {
		return nil
	}
	message := fmt.Sprintf("实测 %d 秒，节目标注 %d 秒：%s。", measuredSeconds, declared, verdict.Reason)
	if mode == DurationCheckLog {
		logger.Warnf("audio duration suspicious (log-only) episode=%d measured=%d declared=%d",
			asset.EpisodeID, measuredSeconds, declared)
		return nil
	}
	if isMonoPath(relativePath) {
		return NewAdapterError(AudioDurationUnresolvedCode, message+" 请核对节目源。", false)
	}
	// block 模式：两次均可疑即终止；首次可疑退出缓存并复核一次。
	if asset.DurationFlaggedAt != nil {
		return NewAdapterError(AudioDurationUnresolvedCode,
			message+" 两次获取均明显偏短且无独立证据，已暂停；请确认来源完整后重新检查。",
			false)
	}
	if invalidateErr := s.invalidateReadyAssetWithDurationFlag(ctx, relativePath, message); invalidateErr != nil {
		return invalidateErr
	}
	return NewAdapterError(AudioDurationSuspiciousCode, message+" 正在重新获取核对。", true)
}

// invalidateReadyAssetWithDurationFlag 让可疑文件退出复用并留下时长标记
// （sha256 保留；decode_failed_at 不动——两类历史互不覆盖）。
func (s *DiskAudioStore) invalidateReadyAssetWithDurationFlag(ctx context.Context, relativePath, message string) error {
	now := s.now().UTC()
	update := s.db.WithContext(ctx).
		Model(&models.EpisodeAudioAsset{}).
		Where("relative_path = ? AND status = ?", filepath.ToSlash(relativePath), models.EpisodeAudioAssetStatusReady).
		Updates(map[string]any{
			"status":              models.EpisodeAudioAssetStatusFailed,
			"relative_path":       "",
			"error_code":          AudioDurationSuspiciousCode,
			"error_message":       message,
			"duration_flagged_at": now,
			"failed_at":           now,
			"updated_at":          now,
		})
	if update.Error != nil {
		return NewAdapterError(AudioErrorStorageFailed, "无法记录音频可疑状态，请检查数据库后重试。", true)
	}
	return nil
}

func planAudioParts(ctx context.Context, path string) ([]audioPart, error) {
	parts, _, err := inspectAudio(ctx, path)
	return parts, err
}

func inspectAudio(ctx context.Context, path string) ([]audioPart, int64, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, 0, NewAdapterError(AudioErrorReadyFileInvalid, "音频不可用，请重新下载。", false)
	}
	if info.Size() > MaxManagedAudioBytes {
		return nil, 0, NewAdapterError(AudioErrorTooLarge, "原始音频超过 6 GiB，请更换音频来源。", false)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	ms, err := decodedAudioMS(ctx, path)
	if err != nil {
		return nil, 0, err
	}
	parts, err := splitAudio(ms, info.Size(), func(center int64) (int64, error) {
		return nearestPause(ctx, path, center, ms)
	})
	return parts, ms, err
}

// Measure decoded samples instead of trusting a feed, VBR estimate or the
// duration of the video track. No decoded PCM is written to disk.
func decodedAudioMS(ctx context.Context, path string) (int64, error) {
	out, err := runMedia(ctx, "ffmpeg", "-nostdin", "-xerror", "-stats_period", "60", "-progress", "pipe:1", "-i", path,
		"-map", "0:a:0", "-af", "asetpts=N/SR/TB", "-f", "null", "-")
	if err != nil {
		return 0, err
	}
	var us int64
	for line := range strings.SplitSeq(out, "\n") {
		if value, ok := strings.CutPrefix(line, "out_time_us="); ok {
			us, _ = strconv.ParseInt(value, 10, 64)
		}
	}
	// AAC may decode a final padded frame past the track edit. Honor
	// container trimming only within one frame, never a stale duration tag.
	switch strings.ToLower(filepath.Ext(path)) {
	case ".m4a", ".mp4", ".m4v", ".mov":
		track, err := runMedia(ctx, "ffprobe", "-select_streams", "a:0", "-show_entries", "stream=codec_name,sample_rate,duration", "-of", "csv=p=0", path)
		if err != nil {
			return 0, err
		}
		fields := strings.Split(strings.TrimSpace(track), ",")
		if len(fields) == 3 && fields[0] == "aac" {
			rate, _ := strconv.ParseInt(fields[1], 10, 64)
			sec, _ := strconv.ParseFloat(fields[2], 64)
			declared := int64(math.Round(sec * 1e6))
			if rate > 0 && declared > 0 && declared <= us && us-declared <= 1_024_000_000/rate+1 {
				us = declared
			}
		}
	}
	if us < 1_000_000 || us > math.MaxInt64-999 {
		return 0, NewAdapterError(AudioErrorDurationInvalid, "未检测到至少一秒的有效音频，请检查文件。", false)
	}
	return (us + 999) / 1000, nil
}

func runMedia(ctx context.Context, tool string, args ...string) (string, error) {
	args = append([]string{"-v", "error", "-protocol_whitelist", "file", "-format_whitelist", audioDemuxers}, args...)
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	if err == nil {
		return string(out), nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return "", NewAdapterError("audio_tool_unavailable", "缺少 "+tool+"，请在转写设备安装 FFmpeg 后重试。", true)
	}
	if mediaStorageFull(err) {
		return "", errCompressionSpace
	}
	// #669：解码失败可重试（引擎在转写起步阶段会交还音频准备重取一次；
	// 同内容再次出现即停止），预算受 attempt 上限约束。
	return "", NewAdapterError("audio_decode_failed", "音频处理失败，请检查文件是否损坏及磁盘剩余空间后重试。", true)
}

func splitAudio(ms, size int64, pause func(int64) (int64, error)) ([]audioPart, error) {
	limit := maxUploadDuration.Milliseconds()
	if ms <= limit && size <= maxUploadBytes {
		return nil, nil
	}
	overlap := min(partOverlapMS, ms/4)
	// First and last parts use half an overlap. Leave room for packet alignment.
	count := max((ms-overlap-1)/(limit-overlap-1000)+1, (size-1)/maxUploadBytes+1)
	parts := make([]audioPart, 0, count)
	var start int64
	for i := int64(1); i < count; i++ {
		center := ms * i / count
		cut, err := pause(center)
		if err != nil {
			return nil, err
		}
		// Constrain silence choices so the current part and all remaining
		// parts still fit. This also rules out a tiny last part.
		maxLen := limit - 1000
		minEnd := ms - (count-i)*(maxLen-overlap)
		radius := min(int64(60_000), ms/count/4)
		end := max(minEnd, min(start+maxLen, max(center-radius, min(cut, center+radius))+overlap/2))
		parts = append(parts, audioPart{start, end})
		start = end - overlap
	}
	return append(parts, audioPart{start, ms}), nil
}

func mediaSeconds(ms int64) string { return fmt.Sprintf("%d.%03d", ms/1000, ms%1000) }

func nearestPause(ctx context.Context, path string, center, duration int64) (int64, error) {
	offset := max(0, center-60_000)
	window := min(duration, center+60_000) - offset
	out, err := runMedia(ctx, "ffmpeg", "-nostdin", "-ss", mediaSeconds(offset), "-i", path,
		"-map", "0:a:0", "-t", mediaSeconds(window), "-af", "asetpts=N/SR/TB,silencedetect=n=-35dB:d=0.3,ametadata=mode=print:file=-", "-f", "null", "-")
	if err != nil {
		return 0, err
	}
	best, distance := center, int64(60_001)
	var start int64 = -1
	for line := range strings.SplitSeq(out, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		seconds, err := strconv.ParseFloat(value, 64)
		if err != nil {
			continue
		}
		point := offset + int64(math.Round(seconds*1000))
		switch key {
		case "lavfi.silence_start":
			start = point
		case "lavfi.silence_end":
			if start >= offset && point > start {
				mid := (start + point) / 2
				if delta := max(center-mid, mid-center); delta < distance {
					best, distance = mid, delta
				}
			}
			start = -1
		}
	}
	return best, nil
}

func renderAudioPart(ctx context.Context, src, dst string, part audioPart) error {
	length := part.EndMS - part.StartMS
	if part.StartMS < 0 || length < 1000 || length > maxUploadDuration.Milliseconds() || src == dst {
		return NewAdapterError(AudioErrorDurationInvalid, "音频分段范围无效，请重新准备音频。", false)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	dir := filepath.Dir(dst)
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return NewAdapterError(AudioErrorStorageFailed, "无法检查分段临时空间，请检查转写设备的存储权限。", true)
	}
	// Reserve a margin for the container and allow a 128 kbit/s budget
	// for the fallback encoder. Limit a large lossless remux to free space.
	available := int64(stat.Bavail)*int64(stat.Bsize) - (16 << 20)
	if available < length*16 {
		return NewAdapterError(AudioErrorStorageFailed, "分段临时空间不足，请清理转写设备磁盘后重试。", true)
	}
	ext := filepath.Ext(dst)
	if ext != ".mp3" && ext != ".m4a" {
		return NewAdapterError(AudioErrorFormatUnsupported, "音频分段格式不受支持。", false)
	}
	file, err := os.CreateTemp(dir, ".part-*"+ext)
	if err != nil {
		return NewAdapterError(AudioErrorStorageFailed, "无法创建分段文件，请检查存储权限后重试。", true)
	}
	path := file.Name()
	defer os.Remove(path)
	if err := file.Close(); err != nil {
		return NewAdapterError(AudioErrorStorageFailed, "无法保存分段文件，请检查磁盘后重试。", true)
	}
	codec, err := runMedia(ctx, "ffprobe", "-select_streams", "a:0", "-show_entries", "stream=codec_name", "-of", "csv=p=0", src)
	if err != nil {
		return err
	}
	codec = strings.TrimSpace(codec)
	// Prefer packet copy where the output container and the source codec agree.
	// Fall back to a bounded encode when remuxing is unsafe or inaccurate.
	encoder := "aac"
	compatible := codec == "aac" || codec == "alac"
	if ext == ".mp3" {
		compatible = codec == "mp3"
		encoder = "libmp3lame"
	}
	for _, copyAudio := range []bool{true, false} {
		// Never re-encode compressed segments as stereo.
		if !copyAudio && isMonoPath(src) {
			break
		}
		if copyAudio && !compatible {
			continue
		}
		args := []string{"-nostdin", "-y", "-xerror", "-i", src, "-map", "0:a:0", "-map_metadata", "-1", "-map_chapters", "-1"}
		if part.StartMS > 0 {
			args = append(args, "-ss", mediaSeconds(part.StartMS))
		}
		args = append(args, "-t", mediaSeconds(length), "-fs", strconv.FormatInt(min(available, maxUploadBytes), 10))
		if copyAudio {
			args = append(args, "-c:a", "copy")
		} else {
			args = append(args, "-af", "asetpts=N/SR/TB", "-c:a", encoder, "-ac", "2", "-ar", "44100", "-b:a", "96k")
		}
		_, err = runMedia(ctx, "ffmpeg", append(args, path)...)
		if err != nil {
			if copyAudio && ctx.Err() == nil && !isMonoPath(src) && !errors.Is(err, errCompressionSpace) {
				continue
			}
			return err
		}
		info, err := os.Stat(path)
		if err == nil && info.Size() > 0 && info.Size() <= maxUploadBytes {
			actual, err := decodedAudioMS(ctx, path)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err == nil && actual <= maxUploadDuration.Milliseconds() && max(actual-length, length-actual) <= 100 {
				if err := os.Rename(path, dst); err != nil {
					return NewAdapterError(AudioErrorStorageFailed, "无法保存分段文件，请检查磁盘后重试。", true)
				}
				return nil
			}
		}
	}
	return NewAdapterError("audio_part_invalid", "分段音频未通过大小或完整性检查，请核对音频后重试。", false)
}

// isDecodeFailureClass 判断错误是否属于「内容无法解码」类别。
func isDecodeFailureClass(err error) bool {
	var adapterErr *AdapterError
	if errors.As(err, &adapterErr) {
		return adapterErr.ErrorCode == "audio_decode_failed"
	}
	return false
}

// invalidateReadyAssetForDecodeFailure 让指定托管文件退出 ready 复用。
// 与通用失效不同：保留内容校验值（sha256）并把错误类别固定为解码失败，
// 供 Prepare 阶段的「同内容停止」判定与预算统计使用。
func (s *DiskAudioStore) invalidateReadyAssetForDecodeFailure(ctx context.Context, relativePath string) error {
	now := s.now().UTC()
	update := s.db.WithContext(ctx).
		Model(&models.EpisodeAudioAsset{}).
		Where("relative_path = ? AND status = ?", filepath.ToSlash(relativePath), models.EpisodeAudioAssetStatusReady).
		Updates(map[string]any{
			"status":           models.EpisodeAudioAssetStatusFailed,
			"relative_path":    "",
			"error_code":       "audio_decode_failed",
			"error_message":    "音频内容无法解码，已退出缓存复用。",
			"decode_failed_at": now,
			"failed_at":        now,
			"updated_at":       now,
		})
	if update.Error != nil {
		return NewAdapterError(AudioErrorStorageFailed, "无法记录音频失效状态，请检查数据库后重试。", true)
	}
	return nil
}
