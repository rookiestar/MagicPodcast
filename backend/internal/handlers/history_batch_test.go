package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/processing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHistoryBatchAdmin(t *testing.T) {
	db := grantDB(t)
	audio, err := processing.NewDiskAudioStore(db, t.TempDir())
	require.NoError(t, err)
	service := processing.NewService(db, processing.WithAudioPreparer(audio))
	secret := strings.Repeat("m", 32)
	t.Setenv("MAGICPODCAST_GRANT_ADMIN_TOKEN", secret)
	r := gin.New()
	RegisterPlaybackAdmin(r.Group("/api/v1"), service, false)
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/admin/playback"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-MagicPodcast-Admin", token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	for _, path := range []string{"", "/batch", "/1"} {
		require.Equal(t, 403, request("GET", path, "", "").Code)
		ok := request("GET", path, secret, "")
		require.Equal(t, 200, ok.Code, ok.Body.String())
		require.Equal(t, "private, no-store", ok.Header().Get("Cache-Control"))
	}
	const valid = `{"items":[{"id":1,"assetId":2,"version":"abcdef0123456789abcdef0123456789"}]}`
	require.Equal(t, 403, request("POST", "/batch", "wrong", valid).Code)
	require.Equal(t, 403, request("POST", "/batch/stop", "", "").Code)
	for _, bad := range []string{"{}", valid + "{}", `{"items":[{"id":1}]}`, `{"items":[{"id":1,"assetId":2,"title":"untrusted"}]}`} {
		require.Equal(t, 400, request("POST", "/batch", secret, bad).Code)
	}
	started := request("POST", "/batch", secret, valid)
	require.Equal(t, http.StatusAccepted, started.Code, started.Body.String())
	var report processing.HistoryReport
	require.Eventually(t, func() bool {
		status := request("GET", "/batch", secret, "")
		return json.Unmarshal(status.Body.Bytes(), &report) == nil && !report.Running
	}, time.Second, 10*time.Millisecond)
	require.Len(t, report.Items, 1)
	require.Equal(t, "skipped", string(report.Items[0].Status))
	require.Equal(t, 200, request("POST", "/batch/stop", secret, "").Code)
}
