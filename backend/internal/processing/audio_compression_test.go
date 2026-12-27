package processing

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"
)

func TestEncodeMono(t *testing.T) {
	for _, ext := range []string{".mp3", ".m4a"} {
		t.Run(ext, func(t *testing.T) {
			if _, err := exec.LookPath("ffmpeg"); err != nil {
				t.Skip("requires ffmpeg")
			}
			path := filepath.Join(t.TempDir(), "speech"+ext)
			input := "sine=frequency=500:duration=60"
			if ext == ".m4a" {
				input = "aevalsrc=0.4*sin(2*PI*440*t)|0.4*sin(2*PI*880*t):d=60"
			}
			out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", input, "-b:a", "160k", path).CombinedOutput()
			require.NoError(t, err, string(out))
			payload, err := os.ReadFile(path)
			require.NoError(t, err)

			original := ReadyAudio{Path: path, SizeBytes: int64(len(payload))}
			ctx := context.Background()
			_, err = encodeMono(ctx, original, func(string, int64) bool { return false })
			require.ErrorIs(t, err, errCompressionSpace)
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			_, err = encodeMono(cancelled, original, compressionFits)
			require.Error(t, err)
			copy, err := encodeMono(ctx, original, compressionFits)
			require.NoError(t, err)
			require.Equal(t, 60, copy.DurationSeconds)
			require.Less(t, copy.SizeBytes, original.SizeBytes*4/5)
			require.Regexp(t, sha256Pattern, copy.SHA256)
			require.Equal(t, "audio/mp4", copy.MediaType)
			_, err = encodeMono(ctx, copy, compressionFits)
			require.ErrorIs(t, err, errCompressionSkipped)
			saved, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, payload, saved)
			require.NoError(t, os.Remove(copy.Path))
			require.NoError(t, os.WriteFile(path, []byte("corrupt"), 0600))
			_, err = encodeMono(ctx, original, compressionFits)
			require.Error(t, err)
			entries, err := os.ReadDir(filepath.Dir(path))
			require.NoError(t, err)
			require.Len(t, entries, 1)
		})
	}
}
func TestPlaybackSavings(t *testing.T) {
	_, reason := playbackSavings(8250, 1000)
	require.Contains(t, reason, "码率")
	saving, reason := playbackSavings(8251, 1000)
	require.Empty(t, reason)
	require.Equal(t, int64(2066), saving)
	_, reason = playbackSavings(10000, 0)
	require.NotEmpty(t, reason)
}

func TestCompressionMidWriteStorageFailure(t *testing.T) {
	for _, err := range []error{sqlite3.Error{Code: sqlite3.ErrFull}, &os.PathError{Op: "write", Err: syscall.ENOSPC}, syscall.EDQUOT, &exec.ExitError{Stderr: []byte("Error writing trailer: No space left on device")}} {
		require.ErrorIs(t, storageFailure(err, "写入失败"), errCompressionSpace)
	}
	require.False(t, mediaStorageFull(&exec.ExitError{Stderr: []byte("Invalid data")}))
}
