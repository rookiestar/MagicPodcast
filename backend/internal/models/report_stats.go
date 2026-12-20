package models

import (
	"fmt"
	"strings"
)

const (
	AIStatusGenerated    = "generated"
	AIStatusNotGenerated = "not_generated"
	AIStatusIncomplete   = "incomplete"
	AIStatusDisabled     = "disabled"
	AIStatusNotNeeded    = "not_needed"
	AIStatusUnknown      = "unknown"
	// AIStatusPartial 摘要存在但服务失败/内容拒绝导致未覆盖全部条目。
	AIStatusPartial = "partial"
	// AIStatusSampling 主动抽样：条目数超过抽样上限，仅对样本出摘要。
	AIStatusSampling = "sampling"
	// AIStatusPendingVerification 一次生成已发出但结果未知（如中断），
	// 不自动重发，保留可查状态（#756 §02）。
	AIStatusPendingVerification = "pending_verification"

	AIStatusLabelGenerated    = "AI 已生成"
	AIStatusLabelNotGenerated = "AI 未生成"
	AIStatusLabelIncomplete   = "AI 不完整"
	AIStatusLabelDisabled     = "AI 未启用"
	AIStatusLabelNotNeeded    = "AI 无需生成"
	AIStatusLabelUnknown      = "AI 状态未知"
	AIStatusLabelPartial      = "AI 部分覆盖"
	AIStatusLabelSampling     = "AI 主动抽样"
	AIStatusLabelPending      = "AI 结果待核实"

	LLMErrorDisabled            = "AI未启用"
	LLMErrorIncompletePrefix    = "摘要不完整"
	LLMErrorRegeneratePrefix    = "重新生成失败"
	LLMErrorEmptyCompletion     = "LLM返回空摘要"
	LLMErrorInvalidFinishReason = "LLM结束原因异常"

	// CoverageLimitedSampling 抽样上限导致未覆盖全部条目。
	CoverageLimitedSampling = "sampling_cap"
	// CoverageLimitedService 服务失败导致未覆盖全部条目。
	CoverageLimitedService = "service_failure"
	// CoverageLimitedRejected 内容拒绝剔除导致未覆盖全部条目。
	CoverageLimitedRejected = "rejected_out"

	FieldStatusKnown   = "known"
	FieldStatusUnknown = "unknown"
	FieldStatusUnused  = "unused"
)

// ReportStats is the compact reading-line payload shared by homepage and report APIs.
type ReportStats struct {
	PodcastsCount int    `json:"podcasts_count"`
	EpisodesCount int    `json:"episodes_count"`
	AIStatus      string `json:"ai_status"`
	AIStatusLabel string `json:"ai_status_label"`
	Model         string `json:"model,omitempty"`
	ModelStatus   string `json:"model_status"`
	Tokens        *int   `json:"tokens"`
	TokensStatus  string `json:"tokens_status"`
	// 摘要覆盖事实：分母为实际报告条目数，covered 可追溯至进入摘要的
	// 真实单集；unknown 表示缺少覆盖证据（旧数据），unused 表示未调用。
	SummaryCovered int    `json:"summary_covered"`
	SummaryTotal   int    `json:"summary_total"`
	CoverageStatus string `json:"coverage_status"`
	CoverageLimit  string `json:"coverage_limit,omitempty"`
	ErrorKind      string `json:"error_kind,omitempty"`
	Line           string `json:"line"`
}

func AIStatusLabel(status string) string {
	switch status {
	case AIStatusGenerated:
		return AIStatusLabelGenerated
	case AIStatusNotGenerated:
		return AIStatusLabelNotGenerated
	case AIStatusIncomplete:
		return AIStatusLabelIncomplete
	case AIStatusDisabled:
		return AIStatusLabelDisabled
	case AIStatusNotNeeded:
		return AIStatusLabelNotNeeded
	case AIStatusPartial:
		return AIStatusLabelPartial
	case AIStatusSampling:
		return AIStatusLabelSampling
	case AIStatusPendingVerification:
		return AIStatusLabelPending
	default:
		return AIStatusLabelUnknown
	}
}

func (r *Report) generationEpisodeCount() int {
	if r == nil {
		return 0
	}
	if r.MatchedCount > 0 {
		return r.MatchedCount
	}
	return r.EpisodesCount
}

func (r *Report) DeriveAIStatus() string {
	if r == nil {
		return AIStatusUnknown
	}
	errorText := strings.TrimSpace(r.LLMError)
	summary := strings.TrimSpace(r.LLMSummary)
	episodes := r.generationEpisodeCount()

	if r.LLMAttemptStartedAt != nil || r.LLMErrorKind == "sent_unknown" {
		// 在途/中断的生成：结果未知即如实呈现，不自动重发（#756 §02）。
		return AIStatusPendingVerification
	}
	if strings.HasPrefix(errorText, LLMErrorIncompletePrefix) {
		return AIStatusIncomplete
	}
	if errorText == LLMErrorDisabled {
		return AIStatusDisabled
	}
	if summary != "" {
		// 覆盖事实齐全且未覆盖全部条目时按缺口呈现（主动抽样 / 部分覆盖）。
		if r.LLMSummaryTotal > 0 && r.LLMSummaryCovered > 0 && r.LLMSummaryCovered < r.LLMSummaryTotal {
			if r.LLMCoverageLimited == CoverageLimitedSampling {
				return AIStatusSampling
			}
			return AIStatusPartial
		}
		return AIStatusGenerated
	}
	if episodes == 0 && r.PodcastsCount == 0 && errorText == "" && strings.TrimSpace(r.LLMModelUsed) == "" {
		return AIStatusNotNeeded
	}
	if errorText != "" {
		return AIStatusNotGenerated
	}
	if episodes == 0 && r.PodcastsCount == 0 {
		return AIStatusNotNeeded
	}
	return AIStatusUnknown
}

func (r *Report) BuildReportStats() ReportStats {
	if r == nil {
		return ReportStats{
			AIStatus:       AIStatusUnknown,
			AIStatusLabel:  AIStatusLabelUnknown,
			ModelStatus:    FieldStatusUnknown,
			TokensStatus:   FieldStatusUnknown,
			CoverageStatus: FieldStatusUnknown,
			Line:           formatReportStatsLine(0, 0, AIStatusUnknown, FieldStatusUnknown, "", FieldStatusUnknown, nil, 0, 0, FieldStatusUnknown, ""),
		}
	}
	status := r.DeriveAIStatus()
	modelStatus, model := r.modelField(status)
	tokensStatus, tokens := r.tokenField(status)
	episodes := r.generationEpisodeCount()
	coverageStatus, covered, total := r.coverageField(status)
	return ReportStats{
		PodcastsCount:  r.PodcastsCount,
		EpisodesCount:  episodes,
		AIStatus:       status,
		AIStatusLabel:  AIStatusLabel(status),
		Model:          model,
		ModelStatus:    modelStatus,
		Tokens:         tokens,
		TokensStatus:   tokensStatus,
		SummaryCovered: covered,
		SummaryTotal:   total,
		CoverageStatus: coverageStatus,
		CoverageLimit:  r.LLMCoverageLimited,
		ErrorKind:      r.LLMErrorKind,
		Line: formatReportStatsLine(r.PodcastsCount, episodes, status, modelStatus, model, tokensStatus, tokens,
			covered, total, coverageStatus, r.LLMCoverageLimited),
	}
}

// coverageField 归一化覆盖事实：分母为实际报告条目数；无覆盖证据（旧数据
// 或调用失败未知）时如实 unknown；未调用为 unused。
func (r *Report) coverageField(status string) (string, int, int) {
	if status == AIStatusDisabled || status == AIStatusNotNeeded {
		return FieldStatusUnused, 0, 0
	}
	if r.LLMSummaryTotal <= 0 {
		return FieldStatusUnknown, 0, 0
	}
	return FieldStatusKnown, r.LLMSummaryCovered, r.LLMSummaryTotal
}

func (r *Report) modelField(status string) (string, string) {
	if status == AIStatusDisabled || status == AIStatusNotNeeded {
		return FieldStatusUnused, ""
	}
	model := strings.TrimSpace(r.LLMModelUsed)
	if model == "" {
		return FieldStatusUnknown, ""
	}
	return FieldStatusKnown, model
}

func (r *Report) tokenField(status string) (string, *int) {
	if status == AIStatusDisabled || status == AIStatusNotNeeded {
		return FieldStatusUnused, nil
	}
	if r.LLMTokensUsed > 0 {
		value := r.LLMTokensUsed
		return FieldStatusKnown, &value
	}
	return FieldStatusUnknown, nil
}

func formatReportStatsLine(podcasts, episodes int, status, modelStatus, model, tokensStatus string, tokens *int, covered, total int, coverageStatus, coverageLimit string) string {
	modelPart := "模型未知"
	switch modelStatus {
	case FieldStatusUnused:
		modelPart = "未调用"
	case FieldStatusKnown:
		if model != "" {
			modelPart = model
		}
	}

	tokenPart := "Token 未知"
	switch tokensStatus {
	case FieldStatusUnused:
		tokenPart = "—"
	case FieldStatusKnown:
		if tokens != nil {
			tokenPart = formatTokenCount(*tokens) + " Token"
		}
	}

	line := fmt.Sprintf("%d 个节目 · %d 集 · %s · %s · %s",
		podcasts, episodes, AIStatusLabel(status), modelPart, tokenPart)
	if coverageStatus == FieldStatusKnown && covered < total {
		// 覆盖缺口按原因呈现：抽样上限 / 服务失败 / 内容拒绝剔除。
		switch coverageLimit {
		case CoverageLimitedSampling:
			line += fmt.Sprintf(" · 主动抽样 %d/%d", covered, total)
		case CoverageLimitedRejected:
			line += fmt.Sprintf(" · 摘要覆盖 %d/%d（内容拒绝）", covered, total)
		default:
			line += fmt.Sprintf(" · 摘要覆盖 %d/%d", covered, total)
		}
	}
	return line
}

func formatTokenCount(tokens int) string {
	if tokens < 1000 {
		return fmt.Sprintf("%d", tokens)
	}
	if tokens < 1000000 {
		return fmt.Sprintf("%.1fK", float64(tokens)/1000)
	}
	return fmt.Sprintf("%.1fM", float64(tokens)/1000000)
}
