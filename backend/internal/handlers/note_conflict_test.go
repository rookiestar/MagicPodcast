package handlers_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"magicpodcast/internal/handlers"
	"magicpodcast/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestNoteWriteNeedsExplicitText(t *testing.T) {
	db := setupPodcastTestDB(t)
	defer cleanupPodcastTestDB()
	podcast := createTestPodcasts(db, 1)[0]
	episode := models.Episode{PodcastID: podcast.ID, Title: "样例单集", GUID: "notes-payload"}
	require.NoError(t, db.Create(&episode).Error)

	router := setupPodcastTestRouter(db)
	h := handlers.NewNoteHandler()
	router.PUT("/podcasts/:id/notes", h.UpdatePodcastNotes)
	router.PUT("/episodes/:id/notes", h.UpdateEpisodeNotes)

	for _, scope := range []struct {
		kind     string
		id       uint
		target   any
		original string
	}{
		{"podcasts", podcast.ID, &podcast, `"original_notes":"原文"`},
		{"episodes", episode.ID, &episode, ""},
	} {
		t.Run(scope.kind, func(t *testing.T) {
			route := fmt.Sprintf("/%s/%d/notes", scope.kind, scope.id)
			put := func(payload string) int {
				r := httptest.NewRequest(http.MethodPut, route, strings.NewReader(payload))
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				return w.Code
			}
			for _, tc := range []struct {
				label, field, want string
				status             int
			}{
				{"漏传新值", "", "原文", http.StatusBadRequest},
				{"只传无关字段", `"unrelated":"另一个字段"`, "原文", http.StatusBadRequest},
				{"超过长度", `"notes":"` + strings.Repeat("字", 2001) + `"`, "原文", http.StatusBadRequest},
				{"显式空值", `"notes":null`, "原文", http.StatusBadRequest},
				{"主动清空", `"notes":""`, "", http.StatusOK},
				{"正常修改", `"notes":"保留这一行"`, "保留这一行", http.StatusOK},
			} {
				t.Run(tc.label, func(t *testing.T) {
					require.NoError(t, db.Model(scope.target).UpdateColumn("notes", "原文").Error)
					payload := strings.Trim(scope.original+","+tc.field, ",")
					status := put("{" + payload + "}")
					var saved string
					require.NoError(t, db.Model(scope.target).Where("id=?", scope.id).Select("notes").Row().Scan(&saved))
					assert.Equal(t, tc.status, status)
					assert.Equal(t, tc.want, saved)
				})
			}
		})
	}
}
