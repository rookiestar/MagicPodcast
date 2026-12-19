package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"magicpodcast/internal/cache"
	"magicpodcast/internal/database"
	"magicpodcast/internal/handlers"
	"magicpodcast/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newRecentRunsEnv 注入隔离的内存库并挂上工作流列表路由（#698）。
func newRecentRunsEnv(t *testing.T) *gin.Engine {
	t.Helper()
	// 列表响应写全局内存缓存，先清空避免跨用例串读。
	cache.GetCache().Clear()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "workflow_runs.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Workflow{}, &models.Job{}))
	database.SetTestDB(db)
	t.Cleanup(func() { database.SetTestDB(nil) })

	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := handlers.NewWorkflowHandler(nil, nil, nil)
	router.GET("/api/v1/workflows", handler.List)
	return router
}

type recentRunsWorkflow struct {
	ID         int             `json:"id"`
	Name       string          `json:"name"`
	RecentRuns []recentRunsRun `json:"recent_runs"`
	Stats      struct {
		TotalJobs int64 `json:"total_jobs"`
	} `json:"stats"`
}

type recentRunsRun struct {
	ID          int    `json:"id"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at"`
	TriggeredBy string `json:"triggered_by"`
	ErrorCount  int    `json:"error_count"`
}

type recentRunsListResponse struct {
	Success bool `json:"success"`
	Data    struct {
		Workflows       []recentRunsWorkflow `json:"workflows"`
		RecentRunsError bool                 `json:"recent_runs_error"`
		Pagination      struct {
			Page       int   `json:"page"`
			PageSize   int   `json:"page_size"`
			Total      int64 `json:"total"`
			TotalPages int64 `json:"total_pages"`
		} `json:"pagination"`
	} `json:"data"`
}

func getWorkflowList(t *testing.T, router *gin.Engine, query string) recentRunsListResponse {
	t.Helper()
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/workflows"+query, nil))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var body recentRunsListResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	return body
}

// cacheControlOf 请求一次并返回 Cache-Control 头，用于核对降级响应禁缓存（#698）。
func cacheControlOf(t *testing.T, router *gin.Engine, query string) string {
	t.Helper()
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/workflows"+query, nil))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	return response.Header().Get("Cache-Control")
}

func seedWorkflow(t *testing.T, db *gorm.DB, name string, enabled bool) uint {
	t.Helper()
	workflow := models.Workflow{Name: name, Schedule: "0 0 7 * * *", ScopeType: models.ScopeTypeAllSubscribed, IsEnabled: enabled}
	require.NoError(t, db.Create(&workflow).Error)
	return workflow.ID
}

func seedJob(t *testing.T, db *gorm.DB, workflowID uint, status models.JobStatus, createdAt time.Time) uint {
	t.Helper()
	job := models.Job{
		BaseModel:   models.BaseModel{CreatedAt: createdAt, UpdatedAt: createdAt},
		WorkflowID:  workflowID,
		Status:      status,
		TriggeredBy: "cron",
	}
	require.NoError(t, db.Create(&job).Error)
	// GORM 钩子会用 now 覆盖，显式固定时间以便构造相同时间戳场景。
	require.NoError(t, db.Model(&models.Job{}).Where("id = ?", job.ID).
		Updates(map[string]any{"created_at": createdAt, "updated_at": createdAt}).Error)
	return job.ID
}

// #698：summary 列表批量附带 recent_runs；7 条截断、不足按实际条数、
// 停用工作流保留历史、不同工作流互不串数据。
func TestWorkflowListSummaryAttachesRecentRuns(t *testing.T) {
	router := newRecentRunsEnv(t)
	db := database.GetDB()

	// 9 条执行：只返回最近 7 条（新→旧），不得复制最近一次填满七格。
	// i=8 最后构造、时间最新，状态 partial（作为最近一次文字结果）。
	nine := seedWorkflow(t, db, "九条历史", true)
	base := time.Date(2026, 12, 10, 7, 0, 0, 0, time.UTC)
	for i := 0; i < 9; i++ {
		status := models.JobStatusCompleted
		if i == 8 {
			status = models.JobStatusPartial
		}
		seedJob(t, db, nine, status, base.Add(time.Duration(i)*time.Hour))
	}
	// 3 条执行：按实际条数返回。
	three := seedWorkflow(t, db, "三条历史", true)
	for i := 0; i < 3; i++ {
		seedJob(t, db, three, models.JobStatusCompleted, base.Add(time.Duration(i)*time.Hour))
	}
	// 0 条执行：不出现 recent_runs 字段。
	seedWorkflow(t, db, "无历史", true)
	// 停用工作流：历史 bars 保留，不被停用状态改写。
	seedWorkflow(t, db, "停用有历史", false)
	disabled := uint(0)
	require.NoError(t, db.Model(&models.Workflow{}).Where("name = ?", "停用有历史").Limit(1).Pluck("id", &disabled).Error)
	for i := 0; i < 2; i++ {
		seedJob(t, db, disabled, models.JobStatusFailed, base.Add(time.Duration(i)*time.Hour))
	}

	body := getWorkflowList(t, router, "?view=summary&sort_by=updated")
	assert.False(t, body.Data.RecentRunsError, "正常读取不应出现 recent_runs_error")
	assert.EqualValues(t, 4, body.Data.Pagination.Total)
	assert.Equal(t, "private, max-age=60, stale-while-revalidate=300", cacheControlOf(t, router, "?view=summary&sort_by=updated"),
		"成功响应沿用短窗私有缓存")

	byName := map[string]recentRunsWorkflow{}
	for _, workflow := range body.Data.Workflows {
		byName[workflow.Name] = workflow
	}

	nineRuns := byName["九条历史"].RecentRuns
	require.Len(t, nineRuns, 7, "9 条执行应截断为最近 7 条")
	assert.EqualValues(t, 9, byName["九条历史"].Stats.TotalJobs, "总执行数仍为 9，可核对截断")
	// 新→旧：最近一次（partial，1 小时前推算的最早构造序）在最前。
	assert.Equal(t, "partial", nineRuns[0].Status)
	for i := 1; i < len(nineRuns); i++ {
		assert.GreaterOrEqual(t, nineRuns[i-1].CreatedAt, nineRuns[i].CreatedAt, "recent_runs 应按新→旧排序")
	}

	threeRuns := byName["三条历史"].RecentRuns
	require.Len(t, threeRuns, 3, "不足七条按实际条数")

	zero := byName["无历史"]
	assert.Nil(t, zero.RecentRuns, "无记录不得伪造 recent_runs")

	disabledRuns := byName["停用有历史"].RecentRuns
	require.Len(t, disabledRuns, 2, "停用工作流的历史保留")
	assert.Equal(t, "failed", disabledRuns[0].Status)

	// 互不串数据：每个工作流的 runs 只含自己的 job。
	// 9 条只返回最近 7 条，因此总可见 job 数为 7+3+2。
	seen := map[int]bool{}
	for _, workflow := range body.Data.Workflows {
		for _, run := range workflow.RecentRuns {
			assert.False(t, seen[run.ID], "同一 job 不得出现在多条工作流下")
			seen[run.ID] = true
		}
	}
	assert.Len(t, seen, 7+3+2)
}

// #698：相同时间戳的执行按 id 倒序稳定排列，不串序、不重复。
func TestWorkflowListRecentRunsStableOrderForIdenticalTimestamps(t *testing.T) {
	router := newRecentRunsEnv(t)
	db := database.GetDB()

	id := seedWorkflow(t, db, "同秒执行", true)
	same := time.Date(2026, 12, 19, 7, 30, 0, 0, time.UTC)
	first := seedJob(t, db, id, models.JobStatusCompleted, same)
	second := seedJob(t, db, id, models.JobStatusFailed, same)
	third := seedJob(t, db, id, models.JobStatusCompleted, same.Add(time.Minute))

	body := getWorkflowList(t, router, "?view=summary")
	var workflow recentRunsWorkflow
	for _, item := range body.Data.Workflows {
		if item.ID == int(id) {
			workflow = item
		}
	}
	require.Len(t, workflow.RecentRuns, 3)
	runs := workflow.RecentRuns
	assert.Equal(t, third, uint(runs[0].ID), "更新的时间排最前")
	assert.Equal(t, second, uint(runs[1].ID), "相同时间戳按 id 倒序")
	assert.Equal(t, first, uint(runs[2].ID))
}

// #698：兼容旧响应——view=full 不附带 recent_runs，字段层面保持旧形态。
func TestWorkflowListFullViewKeepsLegacyShape(t *testing.T) {
	router := newRecentRunsEnv(t)
	db := database.GetDB()

	id := seedWorkflow(t, db, "全量视图", true)
	jobID := seedJob(t, db, id, models.JobStatusCompleted, time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC))
	require.NoError(t, db.Model(&models.Workflow{}).Where("id = ?", id).
		Update("last_job_id", jobID).Error)

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/workflows", nil))
	require.Equal(t, http.StatusOK, response.Code)

	var raw struct {
		Data struct {
			Workflows []map[string]json.RawMessage `json:"workflows"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &raw))
	require.Len(t, raw.Data.Workflows, 1)
	assert.NotContains(t, raw.Data.Workflows[0], "recent_runs", "full 视图保持旧响应形态")
	assert.Contains(t, raw.Data.Workflows[0], "last_job", "full 视图仍包含 last_job")
}

// #698：批量读取失败不阻塞列表——返回 200 + recent_runs_error，且错误响应
// 不写缓存，修复后重试能真正重新读取。
func TestWorkflowListSurvivesRecentRunsReadFailure(t *testing.T) {
	router := newRecentRunsEnv(t)
	db := database.GetDB()

	id := seedWorkflow(t, db, "读取失败降级", true)
	seedJob(t, db, id, models.JobStatusCompleted, time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC))

	require.NoError(t, db.Migrator().DropTable("jobs"))
	body := getWorkflowList(t, router, "?view=summary")
	assert.True(t, body.Data.RecentRunsError, "读取失败应标记 recent_runs_error")
	assert.Len(t, body.Data.Workflows, 1, "列表本身仍可用")
	assert.Nil(t, body.Data.Workflows[0].RecentRuns)
	// 降级响应禁用 HTTP 缓存：前端局部重试同 URL 必须真正回源（#698 评审 P2）。
	assert.Equal(t, "no-store", cacheControlOf(t, router, "?view=summary"),
		"recent_runs_error 响应必须 no-store")

	// 修复表结构后重试：因为失败响应未缓存，重试不应再命中缓存的失败响应
	// （表重建后历史数据已清空，recent_runs 为空但读取成功）。
	require.NoError(t, db.AutoMigrate(&models.Job{}))
	retried := getWorkflowList(t, router, "?view=summary")
	assert.False(t, retried.Data.RecentRunsError, "重试不应再命中缓存的失败响应")
	require.Len(t, retried.Data.Workflows, 1)
	assert.Nil(t, retried.Data.Workflows[0].RecentRuns)
}
