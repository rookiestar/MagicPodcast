package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"magicpodcast/internal/models"
	patrol "magicpodcast/internal/workflow"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// TestListPatrolFindingsAndRun 巡检结果 API：列表含影响/原因/最近动作与
// 跳转目标；立即巡检入口返回汇总。
func TestListPatrolFindingsAndRun(t *testing.T) {
	db, _ := setupReportAPI(t, nil)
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
