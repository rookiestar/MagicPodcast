package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"magicpodcast/internal/models"
	syncsvc "magicpodcast/internal/sync"
	patrol "magicpodcast/internal/workflow"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestListPatrolFindingsAndRun 巡检结果 API：列表含影响/原因/最近动作与
// 跳转目标；立即巡检入口返回汇总。
func TestListPatrolFindingsAndRun(t *testing.T) {
	db, _ := setupReportAPI(t, nil)
	// 巡检各批次需要复用保存 SQLite 临时版本表的连接。
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&models.SyncConfig{}, &models.WorkflowPatrolFinding{}))
	gin.SetMode(gin.TestMode)
	router := gin.New()
	patrolHandler := NewWorkflowHandler(nil, nil, nil)
	router.GET("/api/v1/workflows/patrol/findings", patrolHandler.ListPatrolFindings)
	router.POST("/api/v1/workflows/patrol/run", patrolHandler.RunPatrolNow)
	workflow := models.Workflow{
		Name: "巡检日报", Schedule: "0 30 7 * * *", ScopeType: models.ScopeTypeAllSubscribed,
		IsEnabled: true, RulesConfig: models.RulesConfig{TimeRange: 1, LLMEnabled: true},
	}
	require.NoError(t, db.Create(&workflow).Error)
	require.NoError(t, db.Model(&workflow).Update("created_at", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)).Error)
	// 不建任务 → 当日 07:30 槽位漏跑。
	summary, err := patrol.RunDailyPatrol(context.Background(), db, time.Date(2026, 12, 20, 7, 45, 0, 0, time.UTC))
	require.NoError(t, err)
	require.Equal(t, 1, summary.ByKind[models.PatrolKindMissedRun])

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workflows/patrol/findings?status=open", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var envelope struct {
		Success bool `json:"success"`
		Data    struct {
			Items []struct {
				ID          uint   `json:"id"`
				WorkflowID  uint   `json:"workflow_id"`
				Kind        string `json:"kind"`
				KindLabel   string `json:"kind_label"`
				Impact      string `json:"impact"`
				Reason      string `json:"reason"`
				LastAction  string `json:"last_action"`
				Occurrences int    `json:"occurrences"`
			} `json:"items"`
			PatrolFailures int `json:"patrol_failures"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)
	require.Len(t, envelope.Data.Items, 1)
	item := envelope.Data.Items[0]
	require.Equal(t, models.PatrolKindMissedRun, item.Kind)
	require.Equal(t, "漏跑", item.KindLabel)
	require.Contains(t, item.Reason, "计划时刻")
	require.Equal(t, workflow.ID, item.WorkflowID)

	// 立即巡检入口：复核后任务仍缺失 → 维持 open。
	runRec := httptest.NewRecorder()
	runReq := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/patrol/run", nil)
	router.ServeHTTP(runRec, runReq)
	require.Equal(t, http.StatusOK, runRec.Code, runRec.Body.String())

	// 非法 status 直接拒绝。
	badRec := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/workflows/patrol/findings?status=bogus", nil)
	router.ServeHTTP(badRec, badReq)
	require.Equal(t, http.StatusBadRequest, badRec.Code)
}

func TestReviewPagesAndTotals(t *testing.T) {
	db, _ := setupReportAPI(t, nil)
	require.NoError(t, db.AutoMigrate(&models.SyncConfig{}, &models.WorkflowPatrolFinding{}, &models.FeedGap{}))
	now := time.Now().UTC()
	for i := 1; i <= 55; i++ {
		r := models.WorkflowPatrolFinding{WorkflowID: 1, Kind: models.PatrolKindFeedFailed, ObjectKey: fmt.Sprintf("podcast:%d/job:%d", i, i), CycleKey: fmt.Sprint(i), Status: models.PatrolStatusOpen, Occurrences: 3, FirstSeenAt: now, LastSeenAt: now}
		if i > 51 {
			r.ObjectKey = fmt.Sprintf("podcast:1/job:%d", i)
		}
		require.NoError(t, db.Create(&r).Error)
	}
	seen := map[uint]bool{}
	pages := 0
	after := ""
	for {
		data, err := patrolReview(db, after, 50, true)
		require.NoError(t, err)
		require.Equal(t, 55, data["counts"].(map[string]int)["open"])
		require.Equal(t, 51, data["groups"])
		for _, group := range data["items"].([]gin.H) {
			for _, r := range group["periods"].([]gin.H) {
				id := r["id"].(uint)
				require.False(t, seen[id])
				seen[id] = true
				require.NotNil(t, r["job_id"])
			}
		}
		pages++
		after = data["next"].(string)
		if after == "" {
			break
		}
		require.Less(t, pages, 3)
	}
	require.Len(t, seen, 55)
	require.Equal(t, 2, pages)
}

func TestPatrolReviewKeepsOriginalSelectionThroughCatchup(t *testing.T) {
	db, _ := setupReportAPI(t, nil)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&models.SyncConfig{}, &models.WorkflowPatrolFinding{}, &models.FeedGap{}))
	router := gin.New()
	router.GET("/api/v1/workflows/patrol/findings", NewWorkflowHandler(nil, nil, nil).ListPatrolFindings)
	now := time.Date(2024, 12, 20, 7, 45, 0, 0, time.Local)
	cut := now.Add(-15 * time.Minute)
	done := cut.Add(time.Minute)
	workflow := models.Workflow{Name: "规则已改", ScopeType: models.ScopeTypeAllSubscribed, IsEnabled: true, Schedule: "0 30 7 * * *", RulesConfig: models.RulesConfig{Keywords: "后来新设的条件"}}
	require.NoError(t, db.Create(&workflow).Error)
	require.NoError(t, db.Model(&workflow).Update("created_at", now.Add(-240*time.Hour)).Error)
	podcast := models.Podcast{Title: "核对", FeedURL: "https://fixture.invalid/check", XYZID: "example", IsSubscribed: true}
	require.NoError(t, db.Create(&podcast).Error)
	job := models.Job{WorkflowID: workflow.ID, TriggeredBy: "cron", StartTime: &cut, EndTime: &done, Status: models.JobStatusPartial}
	require.NoError(t, db.Create(&job).Error)
	require.NoError(t, db.Model(&job).Update("created_at", cut.UTC()).Error)
	original := models.Report{JobID: job.ID, TimeRangeStart: cut.Add(-24 * time.Hour), TimeRangeEnd: cut, GeneratedAt: done}
	require.NoError(t, db.Create(&original).Error)
	failed := models.JobExecution{JobID: job.ID, PodcastID: &podcast.ID, PodcastFeedURL: podcast.FeedURL, Status: models.ExecutionStatusFailed, ErrorMessage: "设备等待超时"}
	require.NoError(t, db.Create(&failed).Error)
	require.NoError(t, syncsvc.RegisterReportGap(db, &job, &original, failed))
	require.NoError(t, db.Model(&models.FeedGap{}).Where("job_id=?", job.ID).Updates(map[string]any{"selection": models.RulesConfig{Keywords: "筛选隐藏词", MaxResults: 1}, "due_at": nil}).Error)
	// Only the newest match is eligible even though the shared library has all three.
	var selectedID uint
	for i, name := range []string{"排除集", "筛选隐藏词有效", "筛选隐藏词超限"} {
		ep := models.Episode{PodcastID: podcast.ID, Title: name, GUID: fmt.Sprint(i), PublishedDate: cut.Add(-time.Duration(i+1) * time.Hour)}
		require.NoError(t, db.Create(&ep).Error)
		if i == 1 {
			selectedID = ep.ID
		}
	}
	read := func(phase string, preview bool, pending int, status string, claim uint) {
		t.Helper()
		rec := httptest.NewRecorder()
		url := "/api/v1/workflows/patrol/findings?view=review"
		if preview {
			url += "&preview=1"
		}
		router.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
		require.Equal(t, http.StatusOK, rec.Code)
		require.NotContains(t, rec.Body.String(), "筛选隐藏词")
		require.NotContains(t, rec.Body.String(), workflow.RulesConfig.Keywords)
		type periodRow struct {
			Job      uint                   `json:"job_id"`
			Pending  int                    `json:"pending"`
			Status   string                 `json:"status"`
			Evidence string                 `json:"evidence"`
			Included uint                   `json:"included_report_id"`
			Preview  *patrol.ReviewEvidence `json:"preview"`
		}
		var response struct {
			Data struct {
				Items []struct {
					Periods []periodRow `json:"periods"`
				} `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		var matched []periodRow
		for _, group := range response.Data.Items {
			for _, item := range group.Periods {
				if item.Job == job.ID {
					matched = append(matched, item)
				}
			}
		}
		require.Len(t, matched, 1, phase)
		period := matched[0]
		require.Equal(t, pending, period.Pending, phase)
		require.Equal(t, status, period.Status)
		require.Equal(t, claim, period.Included)
		if preview && status == models.PatrolStatusOpen {
			require.NotNil(t, period.Preview)
			require.Equal(t, period.Evidence, period.Preview.Evidence)
			require.False(t, period.Preview.Releasable)
		}
		if phase != "partial" {
			require.Contains(t, period.Evidence, "原规则排除 2 集")
		}
	}
	run := func(minute int) {
		t.Helper()
		_, err := patrol.RunDailyPatrol(t.Context(), db, now.Add(time.Duration(minute)*time.Minute))
		require.NoError(t, err)
	}
	// Source coverage and official inclusion must be established independently.
	run(0)
	read("partial", true, 1, models.PatrolStatusOpen, 0)
	require.NoError(t, db.Model(&models.FeedGap{}).Where("job_id=?", job.ID).Update("recovered_at", now).Error)
	run(1)
	read("covered", true, 1, models.PatrolStatusOpen, 0)
	second := models.Job{WorkflowID: workflow.ID, TriggeredBy: "cron-catchup", StartTime: &done, EndTime: &now, Status: models.JobStatusCompleted}
	require.NoError(t, db.Create(&second).Error)
	catchup := models.Report{JobID: second.ID, TimeRangeStart: cut, TimeRangeEnd: now, GeneratedAt: now}
	require.NoError(t, db.Create(&catchup).Error)
	require.NoError(t, db.Create(&models.ReportEpisodeInclusion{EpisodeID: selectedID, WorkflowID: workflow.ID, JobID: second.ID, ReportID: catchup.ID, Trigger: "cron-catchup"}).Error)
	// The claim is present but the episode is not visible in the report yet.
	run(2)
	read("disputed", true, 1, models.PatrolStatusOpen, 0)
	var selected models.Episode
	require.NoError(t, db.First(&selected, selectedID).Error)
	entries := models.ReportEpisodeList{{EpisodeID: selected.ID, PodcastID: podcast.ID, PodcastTitle: podcast.Title, EpisodeTitle: selected.Title}}
	require.NoError(t, db.Model(&catchup).Updates(map[string]any{
		"content":             "# 正式报告\n\n## 📝 单集详情\n\n### 节目名称：" + podcast.Title + "\n\n**单集数量**: 1\n\n#### 单集名称：" + selected.Title + "\n\n",
		"structured_episodes": entries, "episodes_count": 1, "matched_count": 1,
	}).Error)
	run(3)
	read("included", false, 0, models.PatrolStatusArchived, catchup.ID)
	run(4)
	read("repeat", true, 0, models.PatrolStatusArchived, catchup.ID)
}

func TestCycleHistoryPreviewHTTP(t *testing.T) {
	db, _ := setupReportAPI(t, nil)
	require.NoError(t, db.AutoMigrate(&models.SyncConfig{}, &models.WorkflowPatrolFinding{}))
	wf := models.Workflow{Name: "演练周报", Schedule: "0 0 6 * * 5", ScopeType: models.ScopeTypeAllSubscribed, IsEnabled: true, RulesConfig: models.RulesConfig{TimeRange: 7}}
	require.NoError(t, db.Create(&wf).Error)
	require.NoError(t, db.Model(&wf).Update("created_at", time.Now().AddDate(0, 0, -60)).Error)
	app := gin.New()
	app.GET("/findings", NewWorkflowHandler(nil, nil, nil).ListPatrolFindings)
	request := func(query string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/findings?view=cycles&workflow=%d", wf.ID)+query, nil))
		return rec
	}
	require.Equal(t, 400, request("&from=bad").Code)
	rec := request("&history=1")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var result struct {
		Data struct {
			WorkflowID uint `json:"workflow_id"`
			Items      []struct{ Status string }
			Warning    string
		}
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	require.Equal(t, wf.ID, result.Data.WorkflowID)
	require.NotEmpty(t, result.Data.Items)
	require.Contains(t, result.Data.Warning, "只读")
	require.Equal(t, 200, request("").Code)
	for _, m := range []any{&models.Job{}, &models.Report{}, &models.SyncConfig{}, &models.WorkflowPatrolFinding{}} {
		var count int64
		require.NoError(t, db.Model(m).Count(&count).Error)
		require.Zero(t, count)
	}
}

func TestPatrolConcurrentEditPreservesScheduleHistory(t *testing.T) {
	db, _ := setupReportAPI(t, nil)
	require.NoError(t, db.AutoMigrate(&models.SyncConfig{}))
	wf := models.Workflow{Name: "并发修改", Schedule: "0 0 7 * * *", ScopeType: models.ScopeTypeAllSubscribed, IsEnabled: true}
	require.NoError(t, db.Create(&wf).Error)
	saved := wf
	since := time.Now().UTC().Add(time.Minute)
	saved.ScheduleSince = &since
	saved.IsEnabled = false
	require.NoError(t, saveWorkflowWithHistory(db, &wf, &saved, func(tx *gorm.DB) error { return tx.Save(&saved).Error }))
	stale := wf
	stale.Schedule = "0 30 8 * * *"
	err := saveWorkflowWithHistory(db, &wf, &stale, func(tx *gorm.DB) error { return tx.Save(&stale).Error })
	require.ErrorContains(t, err, "排期已变更")
	var actual models.Workflow
	require.NoError(t, db.First(&actual, wf.ID).Error)
	require.False(t, actual.IsEnabled)
	require.Equal(t, wf.Schedule, actual.Schedule)
	require.True(t, actual.ScheduleSince.Equal(since))
}
