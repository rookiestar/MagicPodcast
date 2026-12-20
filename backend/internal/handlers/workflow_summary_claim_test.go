package handlers

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"magicpodcast/internal/llm"
	"magicpodcast/internal/models"
	"magicpodcast/internal/workflow"

	"github.com/stretchr/testify/require"
)

func regenerateBody(jobID uint, text string) *bytes.Buffer {
	return bytes.NewBufferString(fmt.Sprintf(`{"confirmation_text":"%s"}`, text))
}

// TestRegenerateLLMSummaryInFlightClaim 验证在途标记：同实例重复点击 409，
// 跨实例遗留标记（中断）由显式重试接管并在结果落库时清除。
func TestRegenerateLLMSummaryInFlightClaim(t *testing.T) {
	stub := &reportSummarizerStub{result: &llm.SummaryResult{Summary: "重试摘要", ModelUsed: "deepseek-flash", TokensUsed: 20}}
	db, router := setupReportAPI(t, stub)
	job := seedReportJob(t, db, true)
	require.NoError(t, db.Create(&models.Report{
		JobID: job.ID, Title: "教育精选", Content: "# 教育精选\n正文",
		GeneratedAt: time.Now(), MatchedCount: 1, EpisodesCount: 1, PodcastsCount: 1,
	}).Error)
	confirm := fmt.Sprintf("REGENERATE LLM %d", job.ID)

	post := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/regenerate-llm", job.ID), regenerateBody(job.ID, confirm))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}

	// 首次重试：成功并清除标记，覆盖事实齐全。
	rec := post()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var freed models.Report
	require.NoError(t, db.Where("job_id = ?", job.ID).First(&freed).Error)
	require.Nil(t, freed.LLMAttemptStartedAt)
	require.Equal(t, 1, freed.LLMSummaryTotal, "覆盖分母为实际报告条目数")
	require.Equal(t, 1, freed.LLMSummaryCovered)
	require.Equal(t, models.AIStatusGenerated, freed.DeriveAIStatus())

	// 同实例在途标记：重复点击 409，不触发新的计费调用。
	callsBefore := stub.calls
	started := time.Now().UTC()
	require.NoError(t, db.Model(&models.Report{}).Where("job_id = ?", job.ID).Updates(map[string]interface{}{
		"llm_attempt_started_at": started,
		"llm_attempt_instance":   workflow.GenerationInstanceID(),
	}).Error)
	blocked := post()
	require.Equal(t, http.StatusConflict, blocked.Code, blocked.Body.String())
	require.Contains(t, blocked.Body.String(), "SUMMARY_GENERATION_IN_PROGRESS")
	require.Equal(t, callsBefore, stub.calls, "在途期间不产生新的计费调用")

	require.NoError(t, db.Model(&models.Report{}).Where("job_id=?", job.ID).Update("llm_attempt_instance", "other-active").Error)
	require.Equal(t, http.StatusConflict, post().Code)
	require.Equal(t, callsBefore, stub.calls)
	// 跨实例遗留标记（进程中断）：显式重试接管，结果与标记清除同次保存。
	require.NoError(t, db.Model(&models.Report{}).Where("job_id = ?", job.ID).Updates(map[string]interface{}{
		"llm_attempt_started_at": started.Add(-2 * time.Hour),
		"llm_attempt_instance":   "dead-instance-20261220",
	}).Error)
	takeover := post()
	require.Equal(t, http.StatusOK, takeover.Code, takeover.Body.String())
	var final models.Report
	require.NoError(t, db.Where("job_id = ?", job.ID).First(&final).Error)
	require.Nil(t, final.LLMAttemptStartedAt, "结果落库时清除在途标记")
	require.Equal(t, "重试摘要", final.LLMSummary)
	require.Equal(t, models.AIStatusGenerated, final.DeriveAIStatus())
}

// TestRegenerateLLMSummaryContentRejectionKeepsList 整批内容拒绝：保留清单、
// 链接与有效摘要，记录错误类别，无在途标记遗留。
func TestRegenerateLLMSummaryContentRejectionKeepsList(t *testing.T) {
	stub := &reportSummarizerStub{err: fmt.Errorf("LLM API错误: Content Exists Potential Risk (code: content_filter)")}
	db, router := setupReportAPI(t, stub)
	job := seedReportJob(t, db, true)
	require.NoError(t, db.Create(&models.Report{
		JobID: job.ID, Title: "教育精选", Content: "# 教育精选\n## 📝 单集详情\n[链接](https://example.com/ep1)",
		GeneratedAt: time.Now(), MatchedCount: 1, EpisodesCount: 1, PodcastsCount: 1,
		LLMSummary: "原有效摘要", LLMTokensUsed: 12,
	}).Error)
	confirm := fmt.Sprintf("REGENERATE LLM %d", job.ID)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/regenerate-llm", job.ID), regenerateBody(job.ID, confirm))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusInternalServerError, rec.Code)

	var report models.Report
	require.NoError(t, db.Where("job_id = ?", job.ID).First(&report).Error)
	// 有效摘要与条目链接保留；错误类别为内容拒绝；无在途标记遗留。
	require.Contains(t, report.LLMError, "Content Exists Potential Risk")
	require.Equal(t, "content_rejected", report.LLMErrorKind)
	require.Nil(t, report.LLMAttemptStartedAt)
	require.Contains(t, report.Content, "https://example.com/ep1")
	require.Equal(t, 1, report.MatchedCount)
}
