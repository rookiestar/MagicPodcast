package workflow

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/llm"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

func strconvFormatPID() string {
	return strconv.Itoa(os.Getpid())
}

const aiSummaryHeading = "## 🤖 AI智能摘要"

// 进程标识与每次请求的时间共同构成所有者标识，活跃的其他实例同样受保护。
var (
	generationInstanceOnce  sync.Once
	generationInstanceValue string
)

// GenerationInstanceID 返回当前进程的生成实例标识。
func GenerationInstanceID() string {
	generationInstanceOnce.Do(func() {
		generationInstanceValue = time.Now().UTC().Format("20060102T150405.000000000") +
			"-" + strconvFormatPID()
	})
	return generationInstanceValue
}

// ApplyLLMOutcomeWithCoverage 在 ApplyLLMOutcome 之上记录错误类别、覆盖
// 事实与实测调用次数（#756 §02）。覆盖分母为实际报告条目数；覆盖数由
// 采样与剔除事实计算，禁止伪造完整覆盖；不完整（截断）时覆盖证据未知。
func ApplyLLMOutcomeWithCoverage(report *models.Report, totalEpisodes int, result *llm.SummaryResult, callErr error, updateMarkdown bool) {
	if report == nil {
		return
	}
	report.LLMAttempts = summaryAttemptCount(result, callErr)
	report.LLMAttemptTokens = 0
	if result != nil {
		report.LLMAttemptTokens = result.TokensUsed
	}
	report.LLMErrorKind = string(llm.ClassifyError(callErr))
	if existingSummaryIsReusable(report) {
		previous := report.LLMSummaryCovered
		if previous == 0 {
			previous = totalEpisodes
		}
		if callErr != nil || result == nil || result.Incomplete || strings.TrimSpace(result.Summary) == "" || (result.OfferedEpisodes > 0 && result.OfferedEpisodes < previous) {
			report.LLMError = models.LLMErrorRegeneratePrefix + ": 已保留原摘要"
			if callErr != nil {
				report.LLMError = models.LLMErrorRegeneratePrefix + ": " + callErr.Error()
			}
			return
		}
	}
	ApplyLLMOutcome(report, result, callErr, updateMarkdown)
	report.LLMSummaryTotal = totalEpisodes
	report.LLMSummaryCovered = 0
	report.LLMCoverageLimited = ""
	if strings.HasPrefix(strings.TrimSpace(report.LLMError), models.LLMErrorIncompletePrefix) {
		// 截断恢复后的残缺正文无法证明覆盖范围：覆盖证据未知。
		report.LLMSummaryTotal = 0
		return
	}
	if strings.TrimSpace(report.LLMSummary) != "" {
		offered := totalEpisodes
		excluded := 0
		if result != nil {
			if result.OfferedEpisodes > 0 {
				offered = result.OfferedEpisodes
			}
			excluded = len(result.ExcludedEpisodes)
		}
		covered := offered
		if covered < 0 {
			covered = 0
		}
		report.LLMSummaryCovered = covered
		switch {
		case excluded > 0:
			report.LLMCoverageLimited = models.CoverageLimitedRejected
		case offered < totalEpisodes:
			report.LLMCoverageLimited = models.CoverageLimitedSampling
		}
		return
	}
	if callErr != nil {
		report.LLMCoverageLimited = models.CoverageLimitedService
	}
}

// summaryAttemptCount 汇总实测调用次数：成功/带响应体时取结果累计；
// 全部失败时从 FailedAttemptsError 取实测值。
func summaryAttemptCount(result *llm.SummaryResult, callErr error) int {
	if result != nil && result.Attempts > 0 {
		return result.Attempts
	}
	var failed *llm.FailedAttemptsError
	if errors.As(callErr, &failed) && failed.Attempts > 0 {
		return failed.Attempts
	}
	return 0
}

// 显式请求才可接手已过期的在途任务。单次摘要最多两分钟。
func ClaimSummaryAttempt(db *gorm.DB, id uint) (bool, error) {
	return ClaimReportVersion(db, id, time.Time{}, GenerationInstanceID())
}
func ClaimReportVersion(db *gorm.DB, id uint, expected time.Time, owner string) (bool, error) {
	if db == nil {
		return false, errors.New("database is nil")
	}
	q := db.Model(&models.Report{}).Where("id=? AND (llm_attempt_started_at IS NULL OR julianday(llm_attempt_started_at)<julianday(?))", id, time.Now().UTC().Add(-10*time.Minute))
	if !expected.IsZero() {
		q = q.Where("updated_at=?", expected)
	}
	res := q.UpdateColumns(map[string]any{"llm_attempt_started_at": time.Now().UTC(), "llm_attempt_instance": owner})
	return res.RowsAffected == 1, res.Error
}
func ReleaseSummaryAttempt(db *gorm.DB, id uint, owner ...string) {
	instance := GenerationInstanceID()
	if len(owner) > 0 {
		instance = owner[0]
	}
	if db != nil {
		db.Model(&models.Report{}).Where("id=? AND llm_attempt_instance=?", id, instance).UpdateColumns(map[string]any{"llm_attempt_started_at": nil, "llm_attempt_instance": ""})
	}
}

func existingSummaryIsReusable(report *models.Report) bool {
	if report == nil {
		return false
	}
	if strings.TrimSpace(report.LLMSummary) == "" {
		return false
	}
	return !strings.HasPrefix(strings.TrimSpace(report.LLMError), models.LLMErrorIncompletePrefix)
}

func incompleteErrorText(result *llm.SummaryResult, callErr error) string {
	reason := ""
	if result != nil {
		reason = strings.TrimSpace(result.FinishReason)
	}
	if reason == "" && callErr != nil {
		reason = callErr.Error()
	}
	if reason == "" {
		return models.LLMErrorIncompletePrefix
	}
	return models.LLMErrorIncompletePrefix + ": " + reason
}

// ApplyLLMOutcome writes summary validity, model, and usage onto a report.
// A failed or incomplete regenerate does not overwrite an existing valid summary.
func ApplyLLMOutcome(report *models.Report, result *llm.SummaryResult, callErr error, updateMarkdown bool) {
	if report == nil {
		return
	}

	keepValid := existingSummaryIsReusable(report) && callErr != nil

	if keepValid {
		report.LLMError = models.LLMErrorRegeneratePrefix + ": " + callErr.Error()
		return
	}

	if result != nil {
		if result.ModelUsed != "" {
			report.LLMModelUsed = result.ModelUsed
		}
		if result.TokensUsed > 0 {
			report.LLMTokensUsed = result.TokensUsed
		}
	}

	incomplete := callErr != nil && (errors.Is(callErr, llm.ErrIncompleteCompletion) || (result != nil && result.Incomplete))
	if incomplete {
		summary := ""
		if result != nil {
			summary = result.Summary
		}
		report.LLMSummary = summary
		report.LLMError = incompleteErrorText(result, callErr)
		if updateMarkdown {
			report.Content = ReplaceOrInsertLLMSummary(report.Content, summary)
		}
		return
	}

	if callErr != nil {
		wasIncomplete := report.DeriveAIStatus() == models.AIStatusIncomplete
		report.LLMError = callErr.Error()
		if wasIncomplete {
			report.LLMError = models.LLMErrorIncompletePrefix + ": " + callErr.Error()
		}
		if strings.TrimSpace(report.LLMSummary) == "" && updateMarkdown {
			report.Content = ReplaceOrInsertLLMSummary(report.Content, "")
		}
		return
	}

	if result == nil || strings.TrimSpace(result.Summary) == "" {
		report.LLMSummary = ""
		report.LLMError = models.LLMErrorEmptyCompletion
		if updateMarkdown {
			report.Content = ReplaceOrInsertLLMSummary(report.Content, "")
		}
		return
	}

	report.LLMSummary = result.Summary
	report.LLMError = ""
	if result.ModelUsed != "" {
		report.LLMModelUsed = result.ModelUsed
	}
	if result.TokensUsed > 0 {
		report.LLMTokensUsed = result.TokensUsed
	}
	if updateMarkdown {
		report.Content = ReplaceOrInsertLLMSummary(report.Content, result.Summary)
	}
}

// ReplaceOrInsertLLMSummary replaces any existing AI summary chapter, or inserts one after the title.
func ReplaceOrInsertLLMSummary(markdown, llmSummary string) string {
	stripped := stripAISummarySections(markdown)
	if strings.TrimSpace(llmSummary) == "" {
		return stripped
	}
	return insertLLMSummaryAfterTitle(stripped, llmSummary)
}

func stripAISummarySections(markdown string) string {
	lines := strings.Split(markdown, "\n")
	out := make([]string, 0, len(lines))
	skipping := false
	// Generated reports delimit the summary with system metadata. Model headings
	// and horizontal rules inside the summary are not chapter boundaries.
	hasMetadata := strings.Contains(markdown, "> **🕐 执行**")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, aiSummaryHeading) {
			skipping = true
			continue
		}
		if skipping {
			if !hasMetadata && trimmed == "---" {
				skipping = false
				continue
			}
			if strings.HasPrefix(trimmed, "> **🕐 执行**") || trimmed == "## 📝 单集详情" {
				skipping = false
			} else {
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
