package handlers_test

import (
	"encoding/json"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/database"
	"magicpodcast/internal/handlers"
	"magicpodcast/internal/models"
	"magicpodcast/internal/services"
	"magicpodcast/internal/testdb"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestDiscoveryHandler_PageReadFence820(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, database.ApplyMigrations(db))
	podcast := models.Podcast{Title: "隔离边界", Author: "甲", FeedURL: "https://demo.invalid/test.xml", XYZID: "fence820", IsSubscribed: true}
	require.NoError(t, db.Create(&podcast).Error)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	api := handlers.NewDiscoveryHandler(services.NewDiscoveryService(db), services.NewTriageService(db))
	router.GET("/items", api.ListCandidates)
	type result struct {
		Position int64                 `json:"position"`
		Until    int64                 `json:"until"`
		Through  string                `json:"through_id"`
		Counts   services.RecentCounts `json:"counts"`
		Data     []struct {
			ID uint `json:"episode_id"`
		} `json:"data"`
	}
	read := func(query string, code int) result {
		req := httptest.NewRequest(http.MethodGet, "/items?paged=1&"+query, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, code, w.Code, "%s", query)
		var z result
		if code == 200 {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &z))
		}
		return z
	}
	zero := read("view=summary&limit=5", 200)
	require.Equal(t, "0", zero.Through)
	insert := func(j int, stamp time.Time) {
		require.NoError(t, db.Exec("insert into episodes(id,podcast_id,title,guid,created_at,fetched_at)values(?,?,?,?,?,?)", j, podcast.ID, "占位", strconv.Itoa(j), stamp, stamp).Error)
	}
	pin := func(b result) string { return "&until=" + strconv.FormatInt(b.Until, 10) + "&through_id=" + b.Through }
	for j := 1; j <= 41; j++ {
		insert(j, time.UnixMilli(zero.Until).UTC().Add(-time.Second))
	}
	require.Empty(t, read("view=summary&limit=5"+pin(zero), 200).Data)
	require.Zero(t, read("view=counts"+pin(zero), 200).Counts.All)
	first := read("view=summary&limit=20", 200)
	require.Equal(t, "41", first.Through)
	require.Len(t, first.Data, 20)
	require.Equal(t, uint(22), first.Data[19].ID)
	insert(42, time.UnixMilli(first.Until).UTC())
	insert(43, time.UnixMilli(first.Until).UTC().Add(-3*time.Hour))
	for _, filter := range []string{"all", "unread", "uncollected"} {
		later := read("view=summary&limit=20&offset=20&filter="+filter+pin(first), 200)
		require.Equal(t, first.Through, later.Through)
		require.Equal(t, uint(21), later.Data[0].ID)
		last := read("view=summary&limit=20&offset=40&filter="+filter+pin(first), 200)
		require.Len(t, last.Data, 1)
		require.Equal(t, uint(1), last.Data[0].ID)
	}
	stats := read("view=counts"+pin(first), 200)
	require.Equal(t, services.RecentCounts{All: 41, Unread: 41, Uncollected: 41}, stats.Counts)
	second := read("view=summary&limit=5", 200)
	require.Equal(t, "43", second.Through)
	require.Equal(t, uint(42), second.Data[0].ID)
	require.Equal(t, int64(43), read("view=counts"+pin(second), 200).Counts.All)
	for _, bad := range []string{"-1", "", "h", "9223372036854775808"} {
		read("view=counts&until="+strconv.FormatInt(first.Until, 10)+"&through_id="+bad, 400)
	}
	read("view=counts&through_id=41", 400)
	require.Equal(t, int64(43), read("view=counts&until="+strconv.FormatInt(first.Until, 10), 200).Counts.All)

	require.Equal(t, int64(41), read("view=counts&focus_id=1"+pin(first), 200).Position)
	require.Equal(t, int64(1), read("view=counts&focus_id=41"+pin(first), 200).Position)
	require.Zero(t, read("view=counts&focus_id=42"+pin(first), 200).Position)
	require.Zero(t, read("view=counts&focus_id=202101"+pin(second), 200).Position)
	require.NoError(t, db.Exec("insert into episode_triage_decisions(episode_id,state,decided_at,read_at,dismissed_at) values(41,'pending',?,?,?)", time.Now(), time.Now(), time.Now()).Error)
	for _, k := range []string{"unread", "uncollected"} {
		filtered := read("view=counts&focus_id=1&filter="+k+pin(first), 200)
		require.Equal(t, int64(40), filtered.Position)
		require.Equal(t, int64(41), filtered.Counts.All)
		require.Zero(t, read("view=counts&focus_id=41&filter="+k+pin(first), 200).Position)
	}
	for _, invalid := range []string{"-7", "0", "1.4", "", "9223372036854775808"} {
		read("view=counts&focus_id="+invalid+pin(first), 400)
	}
}
