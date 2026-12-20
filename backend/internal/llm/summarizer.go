package llm

import (
	"sync/atomic"

	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"text/template"
	"time"
)

const (
	defaultMaxSummaryEpisodes = 20
	fallbackSystemPrompt      = "你是播客内容分析专家。请基于提供的数据进行分析，不编造信息，保持客观中立。"
	// A truncated response with no final body can happen when a thinking model
	// consumes the whole output budget. One compact retry is enough to recover
	// a readable summary without increasing the workflow's configured budget.
	compactRetryMaxTokens      = 1200
	compactRetryShowNotesRunes = 600
	compactRetryInstruction    = "\n\n【摘要恢复要求】\n请直接输出最终中文摘要，不要输出思考过程；控制在 800 字以内；即使信息不足也要输出可读结论。"
)

// EpisodeDetail 单集详情（用于LLM摘要）
type EpisodeDetail struct {
	Title         string
	ShowNotes     string
	PublishedDate time.Time
	UpdatedDate   *time.Time
	EpisodeNo     string
	Link          string
	XYZID         string
	QRCode        string
	QRCodeError   bool
}

// EpisodeReportData 报告数据（用于LLM摘要）
type EpisodeReportData struct {
	PodcastID      uint
	PodcastTitle   string
	PodcastFeedURL string
	Episodes       []EpisodeDetail
}

type summaryTemplateData struct {
	WorkflowName  string
	TotalEpisodes int
	NumPodcasts   int
	Podcasts      []EpisodeReportData
}

// Summarizer 摘要生成器
type Summarizer struct {
	client     *Client
	tplManager *PromptManager
}

// NewSummarizer 创建摘要生成器
func NewSummarizer(client *Client, tplManager *PromptManager) *Summarizer {
	return &Summarizer{
		client:     client,
		tplManager: tplManager,
	}
}

// GenerateForReport 为工作流报告生成LLM摘要。
//
// 内容拒绝处理（#756 §02）：整批拒绝且无法定位时保留清单与原因直接返回，
// 不猜测归因、不拆试、不改写规避审核；仅当错误文本能明确定位到唯一单集
// 时，剔除该集后有界重试（至多 contentRejectMaxRounds 轮，每轮剔除 ≥1 集），
// 让其余允许的内容正常出摘要。
func (s *Summarizer) GenerateForReport(ctx context.Context, data []EpisodeReportData, workflowName string, userPrompt string, options SummaryOptions) (*SummaryResult, error) {
	// 数据量采样策略
	requested := countEpisodes(data)
	totalEpisodes := requested

	// 如果单集数过多，采样
	maxEpisodes := options.MaxEpisodes
	if maxEpisodes == 0 {
		maxEpisodes = defaultMaxSummaryEpisodes
	}

	if totalEpisodes > maxEpisodes {
		data = s.sampleEpisodes(data, maxEpisodes)
		totalEpisodes = countEpisodes(data)
	}

	// System Prompt：从全局config获取（不在workflow中存储）
	systemPrompt := s.client.GetSystemPrompt()
	if systemPrompt == "" {
		systemPrompt = fallbackSystemPrompt
	}
	systemPrompt += "\n\n报告标题由应用展示。请直接从第一个内容章节开始（如「总体概览」），省略报告总标题和摘要标签。"

	promptTemplate := userPrompt
	templateData := buildSummaryTemplateData(workflowName, totalEpisodes, data)
	renderedPrompt, err := s.renderReportUserPrompt(promptTemplate, templateData)
	if err != nil {
		return nil, err
	}

	// 调用LLM（传入system和user prompt）
	if ctx == nil {
		ctx = context.Background()
	}
	// 首次、定位剔除和精简恢复共享三次调用及两分钟上限。
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var budget atomic.Int32
	budget.Store(3)
	ctx = context.WithValue(ctx, summaryBudgetKey{}, &budget)
	result, err := s.client.GenerateSummary(ctx, systemPrompt, renderedPrompt, options)
	// applyFacts 记录采样事实：requested 为报告条目总数，data 为实际进入
	// 提示词的集合（覆盖分母/缺口据此计算，不靠文本猜测）。
	applyFacts := func(r *SummaryResult) *SummaryResult {
		if r != nil {
			r.RequestedEpisodes = requested
			r.OfferedEpisodes = countEpisodes(data)
		}
		return r
	}
	// 内容拒绝定位重试：错误文本明示唯一单集时才剔除重试（#756 §02）。
	// 其余错误类别不进入该分支（无拆试、无改写）。
	if ClassifyError(err) == ErrorKindContentReject {
		return s.retryExcludingRejected(ctx, requested, workflowName, systemPrompt, promptTemplate, options, data, result, err)
	}

	if !isEmptyTruncatedCompletion(result, err) {
		wrapped, wrapErr := wrapSummaryResult(applyFacts(result), err)
		return wrapped, wrapErr
	}

	// The normal client retry policy intentionally does not retry truncation
	// with the same prompt. A compact, explicit final-answer prompt is a
	// different request and addresses the observed empty-body failure mode.
	compactData := compactReportData(data)
	compactTemplateData := buildSummaryTemplateData(workflowName, countEpisodes(compactData), compactData)
	compactPrompt, promptErr := s.renderReportUserPrompt(promptTemplate, compactTemplateData)
	if promptErr != nil {
		return result, fmt.Errorf("LLM摘要生成失败: %w；精简重试提示渲染失败: %v", err, promptErr)
	}
	compactPrompt += compactRetryInstruction
	compactOptions := options
	compactOptions.MaxTokens = boundedCompactRetryMaxTokens(options.MaxTokens)
	compactOptions.DisableThinking = true
	if model := strings.TrimSpace(result.ModelUsed); model != "" {
		// Reuse the provider's canonical model name when the configured alias
		// was rewritten in the first response (for example, v4-flash -> flash).
		compactOptions.Model = model
	}

	compactResult, compactErr := s.client.GenerateSummary(ctx, systemPrompt, compactPrompt, compactOptions)
	if compactErr == nil && compactResult != nil && strings.TrimSpace(compactResult.Summary) != "" {
		return applyFacts(mergeSummaryUsage(result, compactResult)), nil
	}
	if compactResult != nil && strings.TrimSpace(compactResult.Summary) != "" {
		return applyFacts(mergeSummaryUsage(result, compactResult)), fmt.Errorf("LLM摘要生成失败: %w", compactErr)
	}
	if compactResult != nil {
		addSummaryUsage(result, compactResult)
	} else {
		result.Attempts += summaryResultAttempts(nil, compactErr)
	}

	baseErr := err
	if baseErr == nil {
		baseErr = ErrIncompleteCompletion
	}
	if compactErr != nil {
		return applyFacts(result), fmt.Errorf("LLM摘要生成失败: %w；精简重试失败: %w", baseErr, compactErr)
	}
	return applyFacts(result), fmt.Errorf("LLM摘要生成失败: %w；精简重试返回空摘要", baseErr)
}

// mergeSummaryUsage keeps the report's Token count aligned with the actual
// cost when a bounded recovery call was made. The retry result remains the
// source of the final body and finish reason.
func mergeSummaryUsage(initial, retry *SummaryResult) *SummaryResult {
	if retry == nil {
		return initial
	}
	if initial == nil {
		return retry
	}
	retry.TokensUsed += initial.TokensUsed
	retry.PromptTokens += initial.PromptTokens
	retry.TotalTokens += initial.TotalTokens
	retry.Attempts += initial.Attempts
	if retry.ModelUsed == "" {
		retry.ModelUsed = initial.ModelUsed
	}
	return retry
}

func addSummaryUsage(target, additional *SummaryResult) {
	if target == nil || additional == nil {
		return
	}
	target.TokensUsed += additional.TokensUsed
	target.PromptTokens += additional.PromptTokens
	target.TotalTokens += additional.TotalTokens
	target.Attempts += additional.Attempts
}

// contentRejectMaxRounds 是定位重试的轮数上限：每轮必须明示剔除至少一集，
// 总调用次数因此有界（#756 §02「额外调用有明确上限及截止时间」）。
const contentRejectMaxRounds = 3

// retryExcludingRejected 处理可定位的内容拒绝：解析错误文本中唯一命中的
// 单集标题，剔除后重试；无法定位返回 ok=false（整批拒绝，保留清单与原因）。
func (s *Summarizer) retryExcludingRejected(
	ctx context.Context,
	requested int, workflowName, systemPrompt, promptTemplate string,
	options SummaryOptions,
	data []EpisodeReportData,
	lastResult *SummaryResult, lastErr error,
) (*SummaryResult, error) {
	excluded := make([]string, 0, 1)
	current := data
	err := lastErr
	result := lastResult
	totalAttempts := summaryResultAttempts(result, err)
	for round := 0; round < contentRejectMaxRounds; round++ {
		if ClassifyError(err) != ErrorKindContentReject {
			break
		}
		title := localizableRejectedEpisode(err, current)
		if title == "" {
			// 无法定位：整批拒绝，禁止猜测归因或拆试。
			break
		}
		excluded = append(excluded, title)
		current = excludeEpisodeByTitle(current, title)
		if countEpisodes(current) == 0 {
			break
		}
		templateData := buildSummaryTemplateData(workflowName, countEpisodes(current), current)
		retryPrompt, renderErr := s.renderReportUserPrompt(promptTemplate, templateData)
		if renderErr != nil {
			break
		}
		result, err = s.client.GenerateSummary(ctx, systemPrompt, retryPrompt, options)
		totalAttempts += summaryResultAttempts(result, err)
		if err == nil {
			break
		}
	}
	if result == nil {
		return nil, &FailedAttemptsError{Attempts: totalAttempts, Err: err}
	}
	result.ExcludedEpisodes = excluded
	result.RequestedEpisodes = requested
	result.OfferedEpisodes = countEpisodes(current)
	result.Attempts = totalAttempts
	return result, err
}

// summaryResultAttempts 汇总一次调用的实测请求数（含客户端退避重试）。
func summaryResultAttempts(result *SummaryResult, callErr error) int {
	if result != nil && result.Attempts > 0 {
		return result.Attempts
	}
	var failed *FailedAttemptsError
	if errors.As(callErr, &failed) && failed.Attempts > 0 {
		return failed.Attempts
	}
	return 0
}

// localizableRejectedEpisode 在错误文本中查找唯一命中的单集标题。
// 多个或零个命中都视为无法定位（不猜测归因）。
func localizableRejectedEpisode(err error, data []EpisodeReportData) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	hit := ""
	for _, podcast := range data {
		for _, episode := range podcast.Episodes {
			title := strings.TrimSpace(episode.Title)
			if title == "" {
				continue
			}
			if strings.Contains(message, "单集「"+title+"」") {
				if hit != "" {
					return ""
				}
				hit = title
			}
		}
	}
	return hit
}

func excludeEpisodeByTitle(data []EpisodeReportData, title string) []EpisodeReportData {
	out := make([]EpisodeReportData, 0, len(data))
	for _, podcast := range data {
		kept := make([]EpisodeDetail, 0, len(podcast.Episodes))
		for _, episode := range podcast.Episodes {
			if strings.TrimSpace(episode.Title) != title {
				kept = append(kept, episode)
			}
		}
		if len(kept) > 0 {
			out = append(out, EpisodeReportData{
				PodcastID:      podcast.PodcastID,
				PodcastTitle:   podcast.PodcastTitle,
				PodcastFeedURL: podcast.PodcastFeedURL,
				Episodes:       kept,
			})
		}
	}
	return out
}

func wrapSummaryResult(result *SummaryResult, err error) (*SummaryResult, error) {
	if err == nil {
		return result, nil
	}
	if result != nil {
		return result, fmt.Errorf("LLM摘要生成失败: %w", err)
	}
	return nil, fmt.Errorf("LLM摘要生成失败: %w", err)
}

func isEmptyTruncatedCompletion(result *SummaryResult, err error) bool {
	if result == nil || strings.TrimSpace(result.Summary) != "" {
		return false
	}
	return result.Incomplete || errors.Is(err, ErrIncompleteCompletion)
}

func boundedCompactRetryMaxTokens(original int) int {
	if original > 0 && original < compactRetryMaxTokens {
		return original
	}
	return compactRetryMaxTokens
}

func compactReportData(data []EpisodeReportData) []EpisodeReportData {
	compact := make([]EpisodeReportData, len(data))
	for i, podcast := range data {
		compact[i] = podcast
		compact[i].Episodes = make([]EpisodeDetail, len(podcast.Episodes))
		for j, episode := range podcast.Episodes {
			compact[i].Episodes[j] = episode
			compact[i].Episodes[j].ShowNotes = compactShowNotes(episode.ShowNotes)
		}
	}
	return compact
}

func compactShowNotes(showNotes string) string {
	text := strings.TrimSpace(showNotes)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= compactRetryShowNotesRunes {
		return text
	}
	return string(runes[:compactRetryShowNotesRunes]) + "…"
}

func countEpisodes(data []EpisodeReportData) int {
	totalEpisodes := 0
	for _, podcast := range data {
		totalEpisodes += len(podcast.Episodes)
	}
	return totalEpisodes
}

func buildSummaryTemplateData(workflowName string, totalEpisodes int, data []EpisodeReportData) summaryTemplateData {
	return summaryTemplateData{
		WorkflowName:  workflowName,
		TotalEpisodes: totalEpisodes,
		NumPodcasts:   len(data),
		Podcasts:      data,
	}
}

func (s *Summarizer) renderReportUserPrompt(userPrompt string, templateData summaryTemplateData) (string, error) {
	if userPrompt == "" {
		renderedPrompt, err := s.tplManager.RenderTemplate("default_summary", templateData)
		if err != nil {
			return "", fmt.Errorf("渲染prompt模板失败: %w", err)
		}
		return renderedPrompt, nil
	}

	tpl, err := template.New("user_custom").Parse(userPrompt)
	if err != nil {
		return "", fmt.Errorf("解析用户自定义模板失败: %w", err)
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, templateData); err != nil {
		return "", fmt.Errorf("渲染用户自定义模板失败: %w", err)
	}
	return buf.String(), nil
}

// sampleEpisodes 采样单集（保留重要内容）
func (s *Summarizer) sampleEpisodes(data []EpisodeReportData, maxEpisodes int) []EpisodeReportData {
	// 采样策略：遍历所有播客，依次添加单集，直到达到maxEpisodes上限
	// 不按平均分配，而是优先处理前面的播客

	var sampled []EpisodeReportData
	totalCount := 0

	for _, podcast := range data {
		// 计算这个播客还能添加多少个
		remaining := maxEpisodes - totalCount

		// 如果没有剩余配额，跳过
		if remaining <= 0 {
			continue
		}

		// 决定取多少个（取剩余和该播客单集数的较小值）
		takeCount := remaining
		if len(podcast.Episodes) < takeCount {
			takeCount = len(podcast.Episodes)
		}

		sampledEpisodes := podcast.Episodes[:takeCount]
		totalCount += len(sampledEpisodes)

		sampled = append(sampled, EpisodeReportData{
			PodcastID:      podcast.PodcastID,
			PodcastTitle:   podcast.PodcastTitle,
			PodcastFeedURL: podcast.PodcastFeedURL,
			Episodes:       sampledEpisodes,
		})
	}

	return sampled
}

type summaryBudgetKey struct{}
