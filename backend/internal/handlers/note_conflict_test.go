package handlers_test

import (
	"fmt"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/handlers"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPodcastNotesCompareOriginal(t *testing.T) {
	db := setupPodcastTestDB(t)
	defer cleanupPodcastTestDB()
	p := createTestPodcasts(db, 1)[0]
	router := setupPodcastTestRouter(db)
	router.PUT("/podcasts/:id/notes", handlers.NewNoteHandler().UpdatePodcastNotes)
	put := func(body string, status int) {
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/podcasts/%d/notes", p.ID), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, status, w.Code)
	}
	require.NoError(t, db.Model(&p).Update("notes", "已有内容").Error)
	put(`{"notes":"旧页面"}`, 409)
	put(`{"notes":"窗口一","original_notes":"已有内容"}`, 200)
	put(`{"notes":"窗口二","original_notes":"已有内容"}`, 409)
	require.NoError(t, db.First(&p, p.ID).Error)
	require.Equal(t, "窗口一", p.Notes)
	put(`{"notes":"","original_notes":"窗口一"}`, 200)
	put(`{"notes":"新备注","original_notes":""}`, 200)
}
