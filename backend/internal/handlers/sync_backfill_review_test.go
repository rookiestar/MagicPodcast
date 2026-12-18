package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/models"
	syncpkg "magicpodcast/internal/sync"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newBackfillAPIRouter(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	t.Chdir(t.TempDir())
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}, &models.Workflow{},
		&models.PodcastHistorySyncTask{}, &models.SyncBatchTask{}))
	handler := &SyncHandler{db: db}
	router := gin.New()
	router.GET("/sync/backfill/preview", handler.GetBackfillPreview)
	router.POST("/sync/backfill", handler.StartBackfill)
	return router, db
}

func seedBackfillPodcast(t *testing.T, db *gorm.DB, title string, localEpisodes, external int) models.Podcast {
	t.Helper()
	podcast := models.Podcast{XYZID: "backfill-" + title, Title: title,
		FeedURL: "https://example.com/" + title + ".xml", IsSubscribed: true, FeedURLValid: true,
		ExternalEpisodeCount: external}
	require.NoError(t, db.Create(&podcast).Error)
	for i := 0; i < localEpisodes; i++ {
		require.NoError(t, db.Create(&models.Episode{PodcastID: podcast.ID, Title: fmt.Sprintf("%s-%d", title, i),
			GUID: fmt.Sprintf("%s-guid-%d", title, i), PublishedDate: time.Now()}).Error)
	}
	// 模拟同步后的状态：episode_count 已被改写为本地实际集数。
	require.NoError(t, db.Model(&podcast).Update("episode_count", localEpisodes).Error)
	return podcast
}

// 预览的「源站报告集数」不得取 episode_count（同步后等于本地集数），
// 否则缺历史的节目恒被判为「已完整」（#598 复核 P1）。
func TestBackfillPreviewUsesSourceReportedCount(t *testing.T) {
	router, db := newBackfillAPIRouter(t)
	seedBackfillPodcast(t, db, "unknown-total", 3, 0)
	seedBackfillPodcast(t, db, "reported-gap", 3, 10)
	seedBackfillPodcast(t, db, "reported-full", 2, 2)
	seedBackfillPodcast(t, db, "empty", 0, 0)

	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/sync/backfill/preview", nil))
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	var body struct {
		Data struct {
			Entries []BackfillPreviewEntry `json:"entries"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
	byTitle := map[string]BackfillPreviewEntry{}
	for _, entry := range body.Data.Entries {
		byTitle[entry.Title] = entry
	}
	require.Len(t, byTitle, 4)

	assert.Equal(t, "unknown", byTitle["unknown-total"].Bucket, "源站未报告总数时不得判为已完整")
	assert.Zero(t, byTitle["unknown-total"].Claimed)
	assert.Zero(t, byTitle["unknown-total"].EstimatedNew)

	assert.Equal(t, "partial", byTitle["reported-gap"].Bucket)
	assert.Equal(t, int64(10), byTitle["reported-gap"].Claimed)
	assert.Equal(t, int64(7), byTitle["reported-gap"].EstimatedNew)

	assert.Equal(t, "complete", byTitle["reported-full"].Bucket)
	assert.Equal(t, "missing", byTitle["empty"].Bucket)
}

// 补录多档节目只发一次请求，全部所选节目都登记历史任务；逐档请求会被
// sync 操作组限流（每分钟 2 次）拒绝（#598 复核 P1）。
func TestStartBackfillRegistersAllSelectedPodcasts(t *testing.T) {
	router, db := newBackfillAPIRouter(t)
	ids := make([]uint, 0, 6)
	for i := 0; i < 5; i++ {
		ids = append(ids, seedBackfillPodcast(t, db, fmt.Sprintf("pick-%d", i), 0, 0).ID)
	}
	unsubscribed := seedBackfillPodcast(t, db, "unfollowed", 0, 0)
	require.NoError(t, db.Model(&unsubscribed).Update("is_subscribed", false).Error)
	ids = append(ids, unsubscribed.ID, ids[0])

	// 缺少确认短语：拒绝且不写库。
	payload, _ := json.Marshal(map[string]interface{}{"podcast_ids": ids})
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/sync/backfill", bytes.NewReader(payload)))
	require.Equal(t, http.StatusPreconditionRequired, resp.Code)
	var count int64
	require.NoError(t, db.Model(&models.PodcastHistorySyncTask{}).Count(&count).Error)
	require.Zero(t, count)

	req := httptest.NewRequest(http.MethodPost, "/sync/backfill", bytes.NewReader(payload))
	req.Header.Set("X-MagicPodcast-Confirmation", "BACKFILL HISTORY")
	resp = httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	var body struct {
		Data struct {
			Created  int `json:"created"`
			Reused   int `json:"reused"`
			Rejected int `json:"rejected"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
	assert.Equal(t, 5, body.Data.Created, "全部 5 档已关注节目都应启动")
	assert.Equal(t, 1, body.Data.Rejected, "未关注节目不启动并如实计数")
	assert.Zero(t, body.Data.Reused, "重复 ID 去重")

	require.NoError(t, db.Model(&models.PodcastHistorySyncTask{}).
		Where("trigger = ?", models.HistorySyncTriggerManual).Count(&count).Error)
	assert.Equal(t, int64(5), count)
}

// SSE 入口结束时的汇总必须来自任务终态，而不是启动时的全零计数
// （轮询循环曾以 := 遮蔽外层 task，#598 复核 P1）。
func TestMetadataSSESummaryReflectsFinishedTask(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:sse_summary_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.SyncBatchTask{}))

	// 已有活动任务：SSE 入口复用它；随后模拟执行者把它收尾为部分完成。
	task := models.SyncBatchTask{Kind: models.SyncBatchKindSubscriptions, Status: models.SyncBatchStatusRunning,
		TotalPodcasts: 4, PendingPodcasts: 4, PodcastProgress: "[]"}
	require.NoError(t, db.Create(&task).Error)
	go func() {
		time.Sleep(300 * time.Millisecond)
		finished := time.Now()
		_ = db.Model(&models.SyncBatchTask{}).Where("id = ?", task.ID).Updates(map[string]interface{}{
			"status": models.SyncBatchStatusPartial, "success_podcasts": 3, "failed_podcasts": 1,
			"pending_podcasts": 0, "created_episodes": 42, "finished_at": &finished,
		}).Error
	}()

	handler := &SyncHandler{db: db, batchManager: syncpkg.NewSyncBatchManager(db, nil, "sse-test")}
	router := gin.New()
	router.POST("/sync/podcasts/metadata-sse", handler.SyncPodcastsMetadataSSE)
	req := httptest.NewRequest(http.MethodPost, "/sync/podcasts/metadata-sse",
		strings.NewReader(`{"confirmation_text":"SYNC ALL"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	var summary map[string]interface{}
	finalMessage := ""
	for _, line := range strings.Split(resp.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event map[string]interface{}
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event) != nil {
			continue
		}
		if event["type"] == "summary" {
			summary = event
		}
		if msg, ok := event["message"].(string); ok && strings.HasPrefix(msg, "同步") {
			finalMessage = msg
		}
	}
	require.NotNil(t, summary, resp.Body.String())
	assert.EqualValues(t, 4, summary["total_podcasts"])
	assert.EqualValues(t, 3, summary["success_podcasts"])
	assert.EqualValues(t, 1, summary["failed_podcasts"])
	assert.EqualValues(t, 42, summary["new_episodes"])
	assert.EqualValues(t, 42, summary["total_episodes"])
	assert.Contains(t, finalMessage, "部分完成", "部分完成不得报为同步完成")
}
