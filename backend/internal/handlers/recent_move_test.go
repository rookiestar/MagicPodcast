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

func TestDiscoveryHandler_EditEarlierRow820(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, database.ApplyMigrations(db))
	podcast := models.Podcast{Title: "隔离边界", Author: "甲", FeedURL: "https://demo.invalid/test.xml", XYZID: "fence820", IsSubscribed: true}
	require.NoError(t, db.Create(&podcast).Error)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	api := handlers.NewDiscoveryHandler(services.NewDiscoveryService(db), services.NewTriageService(db))
	router.GET("/items", api.ListCandidates)
	type result struct {
		Until   int64                 `json:"until"`
		Through string                `json:"through_id"`
		Counts  services.RecentCounts `json:"counts"`
		Data    []struct {
			ID      uint   `json:"episode_id"`
			NextKey string `json:"recent_after"`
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
	insert := func(j int, stamp time.Time) {
		require.NoError(t, db.Exec("insert into episodes(id,podcast_id,title,guid,created_at,fetched_at)values(?,?,?,?,?,?)", j, podcast.ID, "占位", strconv.Itoa(j), stamp, stamp).Error)
	}
	pin := func(b result) string { return "&until=" + strconv.FormatInt(b.Until, 10) + "&through_id=" + b.Through }

	now := time.Now().Add(-time.Minute).UTC().Truncate(time.Millisecond).Add(800 * time.Microsecond)
	for k := 1; k <= 41; k++ {
		insert(k, now)
	}
	pageOne := read("view=summary&limit=20", 200)
	require.Len(t, pageOne.Data, 20)
	require.Equal(t, uint(22), pageOne.Data[19].ID)
	// Change the previously visible first row and the old tail. Both move past the cutoff.
	future := time.UnixMilli(pageOne.Until + 500).UTC()
	require.NoError(t, db.Exec("UPDATE episodes set title='标题已更新',discovery_recent_ms=? where id in (41,22)", future.UnixMilli()).Error)
	addr := "view=summary&limit=20&offset=20" + pin(pageOne)
	if pageOne.Data[19].NextKey != "" {
		addr += "&after=" + pageOne.Data[19].NextKey
	}
	next := read(addr, 200)
	require.NotEmpty(t, next.Data)
	t.Logf("move old tail=22 first expected=21 actual=%d", next.Data[0].ID)
	require.Equal(t, uint(21), next.Data[0].ID)
	require.Len(t, next.Data, 20)
	for idx, rec := range next.Data {
		require.Equal(t, uint(21-idx), rec.ID)
	}
	third := read("view=summary&limit=20&offset=40"+pin(pageOne)+"&after="+next.Data[19].NextKey, 200)
	require.Len(t, third.Data, 1)
	require.Equal(t, uint(1), third.Data[0].ID)

	// Back from the second page after both the first and last visible
	// records from the first page have left the window.
	reversePath := "view=summary&limit=20&offset=0" + pin(pageOne) + "&before=" + next.Data[0].NextKey
	previous := read(reversePath, 200)
	var keys []uint
	for _, row := range previous.Data {
		keys = append(keys, row.ID)
	}
	t.Logf("REVERSE820 from=%d returned=%v", next.Data[0].ID, keys)
	require.Len(t, keys, 18)
	for i, v := range keys {
		require.Equal(t, uint(40-i), v)
	}
	again := read("view=summary&limit=20&offset=20"+pin(pageOne)+"&before="+third.Data[0].NextKey, 200)
	require.Len(t, again.Data, 20)
	for i, v := range again.Data {
		require.Equal(t, uint(21-i), v.ID)
	}
	read(reversePath+"&after="+next.Data[19].NextKey, 400)
	read("view=summary&limit=20&offset=0"+pin(pageOne)+"&before=", 400)
	read("view=counts"+pin(pageOne)+"&before="+next.Data[0].NextKey, 400)
	read("view=summary&limit=20&offset=0"+pin(pageOne)+"&before=12:42", 400)
}
