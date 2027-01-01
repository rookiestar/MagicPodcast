package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/testconfig"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func configureReviewRouter(t *testing.T) {
	t.Helper()
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	configPath := filepath.Join(filepath.Dir(sourceFile), "..", "..", "configs", "config.example.yaml")
	testconfig.Load(t, configPath)
	t.Setenv("MAGICPODCAST_DISABLE_SCHEDULER", "1")
}

func setupReviewRouterDB(t *testing.T, name string) *gorm.DB {
	t.Helper()
	configureReviewRouter(t)
	dsn := fmt.Sprintf("file:%s_%d?mode=memory&cache=shared", name, time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open router database: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get router database: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	if err := database.ApplyMigrations(db); err != nil {
		t.Fatalf("apply router schema: %v", err)
	}
	database.SetTestDB(db)
	t.Cleanup(func() {
		database.ResetDB()
		_ = sqlDB.Close()
	})
	return db
}

// 托管 Profile（MAGICPODCAST_DISABLE_SCHEDULER=1）下不得启动 Feed 复查：
// 它每 15 秒发起 PodcastIndex 发现与单集恢复等站外动作（#598 复核 P1）。
func TestDisabledSchedulerDoesNotStartFeedReviews(t *testing.T) {
	db := setupReviewRouterDB(t, "router_feed_review_gate")
	var mu stdsync.Mutex
	feedReviewQueries := 0
	if err := db.Callback().Query().After("gorm:query").Register("test:feed-review-probe", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "podcast_feed_reviews") {
			mu.Lock()
			feedReviewQueries++
			mu.Unlock()
		}
	}); err != nil {
		t.Fatalf("register probe: %v", err)
	}

	_ = SetupRouter()
	// Feed 复查循环启动后立即执行首轮单集恢复查询，无需等待 15 秒周期。
	time.Sleep(500 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if feedReviewQueries != 0 {
		t.Fatalf("feed review loop ran %d queries with the scheduler disabled", feedReviewQueries)
	}
}

// 批量任务的取消/重试走独立限流组：sync 组额度用尽或被长连接占用时，
// 取消仍须可达（#598 复核 P1）。
func TestSyncBatchCancelBypassesSyncOperationLimit(t *testing.T) {
	setupReviewRouterDB(t, "router_sync_control_limit")
	engine := SetupRouter()

	// sync 组每分钟 2 次：限流在确认校验之前计数，未确认的请求同样占额度。
	for i := 0; i < 2; i++ {
		resp := httptest.NewRecorder()
		engine.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/api/v1/sync/subscriptions", nil))
		if resp.Code == http.StatusTooManyRequests {
			t.Fatalf("sync request %d rate limited too early", i+1)
		}
	}
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/api/v1/sync/subscriptions", nil))
	if resp.Code != http.StatusTooManyRequests {
		t.Fatalf("third sync request status = %d, want 429 (precondition for this test)", resp.Code)
	}

	for _, path := range []string{"/api/v1/sync/batch/999/cancel", "/api/v1/sync/batch/999/retry"} {
		resp := httptest.NewRecorder()
		engine.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, path, nil))
		if resp.Code == http.StatusTooManyRequests || resp.Code == http.StatusConflict && strings.Contains(resp.Body.String(), "OPERATION_IN_PROGRESS") {
			t.Fatalf("%s blocked by the sync operation limiter: %d %s", path, resp.Code, resp.Body.String())
		}
		if resp.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404 for an unknown task: %s", path, resp.Code, resp.Body.String())
		}
	}
}
