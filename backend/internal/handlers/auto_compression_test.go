package handlers

import (
	"net/http/httptest"
	"strings"
	"testing"

	"magicpodcast/internal/processing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAutoCompressionAdmin(t *testing.T) {
	db := grantDB(t)
	root := t.TempDir()
	const secret = "isolated-auto-compression-admin"
	t.Setenv("MAGICPODCAST_GRANT_ADMIN_TOKEN", secret)
	setup := func() *gin.Engine {
		disk, err := processing.NewDiskAudioStore(db, root)
		require.NoError(t, err)
		service := processing.NewService(db, processing.WithAudioPreparer(disk))
		r := gin.New()
		RegisterPlaybackAdmin(r.Group("/api/v1"), service, false)
		return r
	}
	r := setup()
	call := func(method, token, body string, code int) string {
		req := httptest.NewRequest(method, "/api/v1/admin/playback/auto", strings.NewReader(body))
		req.Header.Set("X-MagicPodcast-Admin", token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, code, w.Code)
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		return w.Body.String()
	}
	call("GET", "", "", 403)
	call("POST", "wrong", `{"enabled":true}`, 403)
	require.JSONEq(t, `{"enabled":false}`, call("GET", secret, "", 200))
	for _, body := range []string{`{}`, `{"enabled":null}`, `{"enabled":true}{}`, `{"enabled":true,"extra":"x"}`} {
		call("POST", secret, body, 400)
	}
	require.JSONEq(t, `{"enabled":true}`, call("POST", secret, `{"enabled":true}`, 200))
	r = setup()
	require.JSONEq(t, `{"enabled":true}`, call("GET", secret, "", 200))
	call("POST", secret, `{"enabled":false}`, 200)
	r = setup()
	require.JSONEq(t, `{"enabled":false}`, call("GET", secret, "", 200))
}
