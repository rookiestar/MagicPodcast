package handlers

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/experts"
	"magicpodcast/internal/models"
)

func TestPublicSourceScopeAndReadOnlyWhenDisabled(t *testing.T) {
	env := setupExpertAPI(t)
	svc, err := experts.NewService(env.db, env.people)
	require.NoError(t, err)
	h := NewExpertHandler(svc)
	env.router.GET("/test/:id/public", h.Public)
	env.router.POST("/test/:id/public/refresh", h.RefreshPublic)
	env.router.POST("/test/:id/public/:source/exclude", h.ExcludePublic)
	for _, name := range []string{"林澄", "另一位林澄"} {
		require.NoError(t, env.db.Create(&models.Expert{DisplayName: name}).Error)
	}
	require.NoError(t, env.db.Create(&models.ExpertPublicSource{ExpertID: 1, URL: "https://example.org/test", Status: "active", CheckedAt: time.Now()}).Error)
	code, body := doExpertJSON(t, env.router, http.MethodGet, "/test/1/public", nil)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "disabled", body["data"].(map[string]any)["check"].(map[string]any)["status"])
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/test/2/public/1/exclude", http.StatusNotFound},
		{"/test/1/public/bad/exclude", http.StatusBadRequest},
		{"/test/1/public/refresh", http.StatusConflict},
		{"/test/1/public/1/exclude", http.StatusOK},
	} {
		code, _ := doExpertJSON(t, env.router, http.MethodPost, tc.path, nil)
		require.Equal(t, tc.status, code, tc.path)
	}
	var source models.ExpertPublicSource
	require.NoError(t, env.db.First(&source, 1).Error)
	require.Equal(t, "excluded", source.Status)
}
