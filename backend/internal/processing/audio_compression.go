package processing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/mattn/go-sqlite3"
)

const (
	playbackBytesPerSecond = 6185 // 48 kbps plus measured M4A overhead
	lowBitrateKbps         = 66
)

func lowBitrate(size, ms int64) bool {
	return size*8 <= ms*lowBitrateKbps
}

func playbackSavings(size, ms int64) (int64, string) {
	if ms <= 0 {
		return 0, "音频时长无效"
	}
	if lowBitrate(size, ms) {
		return 0, "原件码率已较低"
	}
	saving := size - (ms*playbackBytesPerSecond+999)/1000
	if saving*5 < size {
		return 0, "预计节省不足 20%"
	}
	return saving, ""
}

func playbackDuration(ctx context.Context, path string) (int64, error) {
	value, err := runMedia(ctx, "ffprobe", "-select_streams", "a:0", "-show_entries", "stream=duration", "-of", "csv=p=0", path)
	if err != nil {
		return 0, err
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || seconds <= 0 || math.IsInf(seconds, 0) || math.IsNaN(seconds) || seconds > 1e9 {
		return decodedAudioMS(ctx, path)
	}
	return int64(math.Round(seconds * 1000)), nil
}

var errCompressionSkipped = errors.New("原件已足够小，保留原件")
var errLowBitrate = fmt.Errorf("%w: 原件码率已较低", errCompressionSkipped)
var errEstimatedSavings = fmt.Errorf("%w: 预计节省不足 20%%", errCompressionSkipped)
var errActualSavings = fmt.Errorf("%w: 实际节省不足 20%%", errCompressionSkipped)
var errCompressionSpace = errors.New("临时空间不足")

// runMedia fixes LC_ALL=C. ffmpeg reports write failures on stderr even
// though exec returns only an exit status. Never expose that output to users.
func mediaStorageFull(err error) bool {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return true
	}
	var dbErr sqlite3.Error
	if errors.As(err, &dbErr) && dbErr.Code == sqlite3.ErrFull {
		return true
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	message := string(exit.Stderr)
	return strings.Contains(message, "No space left on device") || strings.Contains(message, "Disk quota exceeded")
}

func storageFailure(err error, message string) error {
	if mediaStorageFull(err) || errors.Is(err, errCompressionSpace) {
		return errCompressionSpace
	}
	return errors.New(message)
}

func compressionFits(dir string, ms int64) bool {
	var stat syscall.Statfs_t
	return syscall.Statfs(dir, &stat) == nil && uint64(stat.Bavail)*uint64(stat.Bsize) >= uint64(ms)*7+(32<<20)
}

// encodeMono writes only a private staging file. The caller registers it or removes it.
func encodeMono(ctx context.Context, original ReadyAudio, fits func(string, int64) bool) (ReadyAudio, error) {
	var rec ReadyAudio
	if isMonoPath(original.Path) {
		return rec, errCompressionSkipped
	}
	dir := filepath.Dir(original.Path)
	ms, err := decodedAudioMS(ctx, original.Path)
	if err != nil || ms <= 0 {
		return rec, errors.New("原件解码失败")
	}
	if lowBitrate(original.SizeBytes, ms) {
		return rec, errLowBitrate
	}
	if _, reason := playbackSavings(original.SizeBytes, ms); reason != "" {
		return rec, errEstimatedSavings
	}

	if !fits(dir, ms) {
		return rec, errCompressionSpace
	}
	tmp, err := os.CreateTemp(dir, ".encoding-*.m4a")
	if err != nil {
		return rec, storageFailure(err, "无法创建临时文件")
	}
	path := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(path)
		}
	}()
	if err := tmp.Close(); err != nil {
		return rec, storageFailure(err, "无法创建临时文件")
	}
	_, err = runMedia(ctx, "ffmpeg", "-nostdin", "-xerror", "-y", "-i", original.Path, "-map", "0:a:0", "-map_metadata", "-1", "-map_chapters", "-1", "-ac", "1", "-ar", "32000", "-c:a", "aac", "-profile:a", "aac_low", "-b:a", "48k", "-movflags", "+faststart", path)
	if err != nil {
		return rec, storageFailure(err, "压缩失败，请检查音频工具和剩余空间")
	}
	probe, err := runMedia(ctx, "ffprobe", "-select_streams", "a:0", "-show_entries", "stream=codec_name,profile,sample_rate,channels", "-of", "csv=p=0", path)
	if err != nil || strings.TrimSpace(probe) != "aac,LC,32000,1" {
		return rec, errors.New("压缩音频格式校验失败")
	}
	duration, err := decodedAudioMS(ctx, path)
	if err != nil || duration < ms-100 || duration > ms+100 {
		return rec, errors.New("压缩音频时长或解码校验失败")
	}
	file, err := os.Open(path)
	if err != nil {
		return rec, errors.New("无法读取压缩音频")
	}
	defer file.Close()
	h := sha256.New()
	size, err := io.Copy(h, file)
	if err != nil || size <= 0 {
		return rec, errors.New("无法读取压缩音频")
	}
	if size*5 > original.SizeBytes*4 {
		return rec, errActualSavings
	}
	if err := file.Sync(); err != nil {
		return rec, storageFailure(err, "压缩文件写入失败")
	}
	if err := ctx.Err(); err != nil {
		return rec, err
	}
	keep = true
	return ReadyAudio{Path: path, SHA256: hex.EncodeToString(h.Sum(nil)), SizeBytes: size, DurationSeconds: max(1, int((duration+500)/1000)), MediaType: "audio/mp4"}, nil
}

func isMonoPath(path string) bool {
	return strings.HasPrefix(filepath.Base(filepath.Dir(path)), "mono-")
}
