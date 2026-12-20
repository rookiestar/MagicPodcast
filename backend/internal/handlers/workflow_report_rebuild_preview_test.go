package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"magicpodcast/internal/models"
	"magicpodcast/internal/workflow"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestRegenerateLLMPreviewReturnsExactDiffAndWritesNothing 验证历史修正预览：
// 精确差异、只读、无需确认。
func TestRegenerateLLMPreviewReturnsExactDiffAndWritesNothing(t *testing.T) {
	// 预览不调用摘要服务；注入 stub 使「preview 缺少 rebuild_episodes」的
	// 400 守卫可达（nil summarizer 会先命中 503）。
	db, router := setupReportAPI(t, &reportSummarizerStub{})
	job := seedReportJob(t, db, false)

	// 由真实生成入口产出报告（含结构化条目与正式收录）。
	generator := workflow.NewReportGenerator(db, nil)
	report, err := generator.GenerateForJob(context.Background(), &job)
	require.NoError(t, err)
	require.Len(t, report.StructuredEpisodes, 1)
	originalContent := report.Content
	require.Len(t, countInclusionRows(t, db), 1)

	// 待修正的晚到单集：发布在原报告窗口内，原报告生成之后才入库。
	var episode models.Episode
	require.NoError(t, db.Where("job_id = ?", job.ID).First(&models.JobExecution{}).Error)
	var execution models.JobExecution
	require.NoError(t, db.Where("job_id = ?", job.ID).First(&execution).Error)
	require.NoError(t, db.Where("podcast_id = ?", *execution.PodcastID).First(&episode).Error)
	late := models.Episode{
		PodcastID:     *execution.PodcastID,
		GUID:          fmt.Sprintf("preview-late-%d", time.Now().UnixNano()),
		Title:         "预览晚到单集",
		PublishedDate: report.TimeRangeEnd.Add(-2 * time.Hour),
	}
	require.NoError(t, db.Create(&late).Error)

	body := fmt.Sprintf(`{"preview":true,"rebuild_episodes":true,"recovered_episode_ids":[%d]}`, late.ID)
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/regenerate-llm", job.ID), bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, req)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var envelope struct {
		Success bool `json:"success"`
		Preview struct {
			JobID              uint   `json:"job_id"`
			CurrentEpisodeIDs  []uint `json:"current_episode_ids"`
			AddedEpisodeIDs    []uint `json:"added_episode_ids"`
			RemovedEpisodeIDs  []uint `json:"removed_episode_ids"`
			MatchedCountBefore int    `json:"matched_count_before"`
			MatchedCountAfter  int    `json:"matched_count_after"`
		} `json:"preview"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)
	require.Equal(t, job.ID, envelope.Preview.JobID)
	require.Equal(t, []uint{late.ID}, envelope.Preview.AddedEpisodeIDs)
	require.Empty(t, envelope.Preview.RemovedEpisodeIDs)
	require.Len(t, envelope.Preview.CurrentEpisodeIDs, 1)
	require.Equal(t, 1, envelope.Preview.MatchedCountBefore)
	require.Equal(t, 2, envelope.Preview.MatchedCountAfter)

	// 预览不写库：报告内容与收录记录保持不变。
	var after models.Report
	require.NoError(t, db.Where("job_id = ?", job.ID).First(&after).Error)
	require.Equal(t, originalContent, after.Content)
	require.Len(t, countInclusionRows(t, db), 1)

	// 缺少 rebuild_episodes 的预览请求直接拒绝。
	badBody := fmt.Sprintf(`{"preview":true,"recovered_episode_ids":[%d]}`, late.ID)
	badRecorder := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/regenerate-llm", job.ID), bytes.NewBufferString(badBody))
	badReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(badRecorder, badReq)
	require.Equal(t, http.StatusBadRequest, badRecorder.Code, badRecorder.Body.String())

	// 超出原报告可选范围的单集：预览给出明确失败。
	outside := models.Episode{
		PodcastID:     *execution.PodcastID,
		GUID:          fmt.Sprintf("preview-outside-%d", time.Now().UnixNano()),
		Title:         "窗口外单集",
		PublishedDate: report.TimeRangeEnd.Add(48 * time.Hour),
	}
	require.NoError(t, db.Create(&outside).Error)
	outsideBody := fmt.Sprintf(`{"preview":true,"rebuild_episodes":true,"recovered_episode_ids":[%d]}`, outside.ID)
	outsideRecorder := httptest.NewRecorder()
	outsideReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/regenerate-llm", job.ID), bytes.NewBufferString(outsideBody))
	outsideReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(outsideRecorder, outsideReq)
	require.Equal(t, http.StatusBadRequest, outsideRecorder.Code, outsideRecorder.Body.String())
}

func countInclusionRows(t *testing.T, db *gorm.DB) []models.ReportEpisodeInclusion {
	t.Helper()
	var rows []models.ReportEpisodeInclusion
	require.NoError(t, db.Find(&rows).Error)
	return rows
}
