package handlers_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"magicpodcast/internal/models"
	"magicpodcast/internal/processing"
)

func TestMonoMedia(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	path := filepath.Join(t.TempDir(), "source.mp3")
	require.NoError(t, exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=640:duration=60", "-b:a", "160k", path).Run())
	payload, err := os.ReadFile(path)
	require.NoError(t, err)
	testAudioContract(t, payload)
}

func exercisePlayback(t *testing.T, db *gorm.DB, svc *processing.Service, router *gin.Engine, artifact models.EpisodeArtifactSet, path string, original []byte) {
	require.NoError(t, os.WriteFile(path, original, 0600))
	media := fmt.Sprintf("/api/v1/artifact-sets/%d/audio", artifact.ID)
	call := func(method, url, token string, headers ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, nil)
		req.Header.Set("X-MagicPodcast-Admin", token)
		for j := 0; j < len(headers); j += 2 {
			req.Header.Set(headers[j], headers[j+1])
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	before := call("GET", media, "")
	require.Equal(t, original, before.Body.Bytes())
	item := svc.PlaybackPreview(context.Background(), artifact.ID)
	done := svc.CompressHistory(context.Background(), item.Selection())
	require.Positive(t, done.Saved, done.Reason+done.Failure)
	after := call("GET", media, "")
	require.Equal(t, 200, after.Code)
	require.Equal(t, "audio/mp4", after.Header().Get("Content-Type"))
	require.NotEqual(t, before.Header().Get("ETag"), after.Header().Get("ETag"))
	require.NotContains(t, before.Header().Get("ETag"), artifact.AudioSHA256)
	require.Less(t, after.Body.Len(), len(original)*4/5)
	head := call("HEAD", media, "")
	require.Equal(t, 200, head.Code)
	require.Empty(t, head.Body.Bytes())
	require.Equal(t, fmt.Sprint(after.Body.Len()), head.Header().Get("Content-Length"))
	partial := call("GET", media, "", "Range", "bytes=12-99")
	require.Equal(t, 206, partial.Code)
	require.Equal(t, after.Body.Bytes()[12:100], partial.Body.Bytes())
	changed := call("GET", media, "", "Range", "bytes=12-99", "If-Range", before.Header().Get("ETag"))
	require.Equal(t, 200, changed.Code)
	require.True(t, bytes.Equal(after.Body.Bytes(), changed.Body.Bytes()))
	transcript := call("GET", fmt.Sprintf("/api/v1/artifact-sets/%d/transcript", artifact.ID), "")
	require.Contains(t, transcript.Body.String(), `"media_available":true`)
	require.NotContains(t, transcript.Body.String(), `"recoverable":true`)
	ready, err := svc.GetArtifactAudio(context.Background(), artifact.ID)
	require.NoError(t, err)
	require.Equal(t, after.Body.Len(), int(ready.SizeBytes))
	require.NotContains(t, transcript.Body.String(), ready.SHA256)
	require.NoFileExists(t, path)
}
