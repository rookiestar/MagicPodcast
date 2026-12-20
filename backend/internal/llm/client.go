package llm

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"magicpodcast/internal/logger"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"magicpodcast/internal/config"
)

// Client LLM客户端
type Client struct {
	config      *config.LLMConfig
	httpClient  *http.Client
	rateLimiter *rateLimiter

	// 统计信息
	statsMutex sync.Mutex
	stats      UsageStats
}

// UsageStats 使用统计
type UsageStats struct {
	TotalRequests  int64
	TotalTokens    int64
	DailyTokens    int64
	DailyRequests  int64
	LastResetDate  time.Time
	DailyCostCents float64
}

// ChatCompletionRequest OpenAI兼容的请求格式
type ChatCompletionRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature,omitempty"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
	Stream      bool      `json:"stream,omitempty"`
	Thinking    *Thinking `json:"thinking,omitempty"`
}

// Thinking controls DeepSeek's optional chain-of-thought mode. It is omitted
// for normal requests so other OpenAI-compatible providers keep their current
// payload shape.
type Thinking struct {
	Type string `json:"type"`
}

// Message 消息格式
type Message struct {
	Role    string `json:"role"` // system, user, assistant
	Content string `json:"content"`
}

// ChatCompletionResponse OpenAI兼容的响应格式
type ChatCompletionResponse struct {
	ID      string    `json:"id"`
	Object  string    `json:"object"`
	Created int64     `json:"created"`
	Model   string    `json:"model"`
	Choices []Choice  `json:"choices"`
	Usage   Usage     `json:"usage"`
	Error   *APIError `json:"error,omitempty"`
}

type Choice struct {
	Index        int     `json:"index"`
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type APIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`
}

// rateLimiter 简单的速率限制器
type rateLimiter struct {
	mutex  sync.Mutex
	tokens map[string][]time.Time
	maxReq int
	window time.Duration
}

func newRateLimiter(maxRequestsPerMinute int) *rateLimiter {
	return &rateLimiter{
		tokens: make(map[string][]time.Time),
		maxReq: maxRequestsPerMinute,
		window: time.Minute,
	}
}

func (rl *rateLimiter) allow(key string) bool {
	rl.mutex.Lock()
	defer rl.mutex.Unlock()

	now := time.Now()
	cutoff := now.Add(-rl.window)

	// 清理过期记录
	var requests []time.Time
	for _, t := range rl.tokens[key] {
		if t.After(cutoff) {
			requests = append(requests, t)
		}
	}

	if len(requests) >= rl.maxReq {
		return false
	}

	requests = append(requests, now)
	rl.tokens[key] = requests
	return true
}

// NewClient 创建LLM客户端
func NewClient(cfg *config.LLMConfig) *Client {
	logger.Debugf("[LLM Client] Initializing with config:")
	logger.Debugf("  - Enabled: %v", cfg.Enabled)
	logger.Debugf("  - Provider: %s", cfg.Provider)
	logger.Debugf("  - API Key: %s", maskAPIKey(cfg.APIKey))
	logger.Debugf("  - Base URL: %s", cfg.BaseURL)
	logger.Debugf("  - Default Model: %s", cfg.DefaultModel)

	return &Client{
		config: cfg,
		httpClient: &http.Client{
			Timeout: time.Duration(cfg.Timeout) * time.Second,
		},
		rateLimiter: newRateLimiter(cfg.RateLimitPerMinute),
		stats: UsageStats{
			LastResetDate: time.Now(),
		},
	}
}

// maskAPIKey 隐藏API Key的敏感信息
func maskAPIKey(key string) string {
	if len(key) <= 8 {
		return "***"
	}
	return key[:4] + "..." + key[len(key)-4:]
}

// GenerateSummary 生成摘要
func (c *Client) GenerateSummary(ctx context.Context, systemPrompt, userPrompt string, options SummaryOptions) (*SummaryResult, error) {
	logger.Debugf("[LLM GenerateSummary] Called with config:")
	logger.Debugf("  - Enabled: %v", c.config.Enabled)
	logger.Debugf("  - API Key: %s", maskAPIKey(c.config.APIKey))

	// 检查总开关
	if !c.config.Enabled {
		return nil, fmt.Errorf("LLM功能未启用")
	}

	// 检查API Key
	apiKey := c.config.APIKey
	if apiKey == "" {
		return nil, fmt.Errorf("LLM API Key未配置")
	}

	maxTokens := options.MaxTokens
	if maxTokens == 0 {
		maxTokens = c.defaultMaxTokens()
	}
	if maxTokens < 0 {
		return nil, fmt.Errorf("llm max_tokens cannot be negative")
	}
	if limit := c.configuredMaxTokens(); limit > 0 && maxTokens > limit {
		return nil, fmt.Errorf("llm max_tokens %d exceeds configured limit %d", maxTokens, limit)
	}

	// 速率限制
	if !c.rateLimiter.allow("global") {
		return nil, fmt.Errorf("达到速率限制，请稍后重试")
	}

	// 构建请求
	model := options.Model
	if model == "" {
		model = c.config.DefaultModel
	}
	model = c.normalizeModel(model)

	// 构建消息列表（支持system和user消息）
	messages := []Message{}
	if systemPrompt != "" {
		messages = append(messages, Message{Role: "system", Content: systemPrompt})
	}
	if userPrompt != "" {
		messages = append(messages, Message{Role: "user", Content: userPrompt})
	}

	if len(messages) == 0 {
		return nil, fmt.Errorf("至少需要提供system或user prompt")
	}

	req := ChatCompletionRequest{
		Model:       model,
		Messages:    messages,
		Temperature: options.Temperature,
		MaxTokens:   maxTokens,
		Stream:      false,
	}
	if options.DisableThinking && c.config.Provider == config.LLMProviderDeepSeek {
		req.Thinking = &Thinking{Type: "disabled"}
	}

	// 序列化请求
	reqBody, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("序列化请求失败: %w", err)
	}

	url := fmt.Sprintf("%s/chat/completions", c.config.BaseURL)
	authHeader := fmt.Sprintf("Bearer %s", apiKey)
	if c.config.Provider == "zhipuai" {
		token, tokenErr := generateZhipuJWTToken(apiKey)
		if tokenErr != nil {
			return nil, fmt.Errorf("生成智谱AI token失败: %w", tokenErr)
		}
		authHeader = fmt.Sprintf("Bearer %s", token)
	}

	var lastErr error
	var lastResult *SummaryResult
	attemptCount := 0
	for attempt := 0; attempt <= c.config.MaxRetries; attempt++ {
		if attempt > 0 {
			delay := time.Duration(c.config.RetryInterval) * time.Millisecond
			var status *APIStatusError
			if errors.As(lastErr, &status) && status.RetryAfter > delay {
				delay = status.RetryAfter
			}
			if until, ok := ctx.Deadline(); ok && time.Until(until) <= delay {
				break
			}
			select {
			case <-ctx.Done():
				return lastResult, &FailedAttemptsError{Attempts: attemptCount, Err: ctx.Err()}
			case <-time.After(delay):
			}
		}
		if ctx.Err() != nil {
			return lastResult, &FailedAttemptsError{Attempts: attemptCount, Err: ctx.Err()}
		}
		if budget, _ := ctx.Value(summaryBudgetKey{}).(*atomic.Int32); budget != nil && budget.Add(-1) < 0 {
			if lastErr == nil {
				lastErr = errors.New("摘要请求次数已达上限")
			}
			break
		}
		attemptCount = attempt + 1
		result, retryable, err := c.doChatCompletion(ctx, url, authHeader, reqBody)
		if result != nil {
			result.Attempts = attemptCount
			lastResult = result
		}
		if err == nil {
			return result, nil
		}
		lastErr = err
		if lastResult != nil {
			lastResult.Attempts = attemptCount
		}
		if !retryable || attempt == c.config.MaxRetries {
			if retryable && attempt > 0 {
				lastErr = fmt.Errorf("%w（重试%d次后）", err, c.config.MaxRetries)
			}
			if lastResult != nil {
				return lastResult, lastErr
			}
			return nil, &FailedAttemptsError{Attempts: attemptCount, Err: lastErr}
		}
	}
	if lastResult != nil {
		return lastResult, lastErr
	}
	return nil, &FailedAttemptsError{Attempts: attemptCount, Err: lastErr}
}

// FailedAttemptsError 在没有任何响应体时携带实测调用次数。
type FailedAttemptsError struct {
	Attempts int
	Err      error
}

func (e *FailedAttemptsError) Error() string { return e.Err.Error() }
func (e *FailedAttemptsError) Unwrap() error { return e.Err }

func (c *Client) doChatCompletion(ctx context.Context, url, authHeader string, reqBody []byte) (*SummaryResult, bool, error) {
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(reqBody))
	if err != nil {
		return nil, false, fmt.Errorf("创建HTTP请求失败: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", authHeader)

	var connected atomic.Bool
	httpReq = httpReq.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}))
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if connected.Load() {
			return nil, false, fmt.Errorf("%w: HTTP请求失败: %w", ErrSentUnknown, err)
		}
		return nil, ctx.Err() == nil, fmt.Errorf("HTTP请求失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, false, fmt.Errorf("%w: 读取响应失败: %w", ErrSentUnknown, err)
	}

	var wait time.Duration
	header := resp.Header.Get("Retry-After")
	if seconds, e := strconv.ParseUint(header, 10, 32); e == nil {
		wait = time.Duration(seconds) * time.Second
	} else if at, e := http.ParseTime(header); e == nil {
		wait = time.Until(at)
	}
	var chatResp ChatCompletionResponse
	if err := json.Unmarshal(body, &chatResp); err != nil {
		if resp.StatusCode != 200 {
			e := &APIStatusError{StatusCode: resp.StatusCode, RetryAfter: wait, Message: http.StatusText(resp.StatusCode)}
			return nil, retryableStatusError(e), e
		}
		return nil, false, fmt.Errorf("%w: 解析响应失败: %w", ErrSentUnknown, err)
	}
	if chatResp.Error != nil {
		// 业务错误体：仅限流/服务繁忙按既定等待重试；鉴权、额度、内容
		// 拒绝与其余错误停止原请求（#756 §02）。
		statusErr := &APIStatusError{RetryAfter: wait, StatusCode: resp.StatusCode, Code: chatResp.Error.Code, Message: chatResp.Error.Message, Type: chatResp.Error.Type}
		return nil, retryableStatusError(statusErr), statusErr
	}
	if resp.StatusCode != http.StatusOK {
		statusErr := &APIStatusError{RetryAfter: wait, StatusCode: resp.StatusCode, Message: string(body)}
		return nil, retryableStatusError(statusErr), statusErr
	}
	if len(chatResp.Choices) == 0 {
		return nil, false, fmt.Errorf("LLM API未返回任何结果")
	}

	choice := chatResp.Choices[0]
	formatted, incomplete, retryable, evalErr := evaluateCompletion(choice.Message.Content, choice.FinishReason)
	c.updateStats(chatResp.Usage.TotalTokens)
	result := &SummaryResult{
		Summary:      formatted,
		ModelUsed:    chatResp.Model,
		TokensUsed:   chatResp.Usage.TotalTokens,
		PromptTokens: chatResp.Usage.PromptTokens,
		TotalTokens:  chatResp.Usage.TotalTokens,
		FinishReason: strings.TrimSpace(choice.FinishReason),
		Incomplete:   incomplete,
	}
	if evalErr != nil {
		return result, retryable, evalErr
	}
	return result, false, nil
}

// retryableStatusError 仅对限流与服务繁忙（429/503）沿用既定退避重试；
// 500 等其余状态维持既有「不重试」合同，避免各层重试相乘（#756 §02）。
func retryableStatusError(err *APIStatusError) bool {
	return err.Kind() == ErrorKindRateLimited && err.RetryAfter <= 2*time.Minute
}

// ValidateAPIKey sends a tiny request to verify that the configured provider,
// API key, and model can complete a chat request.
func (c *Client) ValidateAPIKey(ctx context.Context, apiKey, model string) (*SummaryResult, error) {
	testConfig := *c.config
	testConfig.APIKey = apiKey
	if model != "" {
		testConfig.DefaultModel = model
	}

	testClient := NewClient(&testConfig)
	return testClient.GenerateSummary(
		ctx,
		"You are a connection test endpoint. Reply with OK only.",
		"OK",
		SummaryOptions{
			Model:       model,
			Temperature: 0,
			MaxTokens:   32,
		},
	)
}

func (c *Client) normalizeModel(model string) string {
	if c.config.Provider != config.LLMProviderDeepSeek {
		return model
	}

	if model == "" || strings.HasPrefix(model, "glm-") || model == "deepseek-v4-flash" {
		return "deepseek-flash"
	}

	return model
}

func (c *Client) configuredMaxTokens() int {
	if c == nil || c.config == nil || c.config.MaxTokensPerRequest <= 0 {
		return 0
	}
	return c.config.MaxTokensPerRequest
}

func (c *Client) defaultMaxTokens() int {
	if limit := c.configuredMaxTokens(); limit > 0 {
		return limit
	}
	return config.DefaultLLMMaxTokensPerRequest
}

// SummaryOptions 摘要选项
type SummaryOptions struct {
	Model       string
	Temperature float64
	MaxTokens   int
	MaxEpisodes int // 单次摘要最大单集数
	// DisableThinking is honored by the DeepSeek provider for compact recovery
	// calls where a visible final answer is required within a small budget.
	DisableThinking bool
}

// SummaryResult 摘要结果
type SummaryResult struct {
	Summary      string
	ModelUsed    string
	TokensUsed   int
	PromptTokens int
	TotalTokens  int
	FinishReason string
	Incomplete   bool
	// Attempts 是本次摘要累计发出的 HTTP 调用次数（含客户端退避重试、
	// 精简恢复与定位重试），用于费用预算核对（#756 §02）。
	Attempts int
	// RequestedEpisodes/OfferedEpisodes 记录采样事实：报告条目总数与
	// 实际进入提示词的条目数；ExcludedEpisodes 是内容拒绝定位后剔除的
	// 单集标题。覆盖分母与缺口由此计算，不靠文本猜测。
	RequestedEpisodes int
	OfferedEpisodes   int
	ExcludedEpisodes  []string
}

// updateStats 更新使用统计
func (c *Client) updateStats(tokensUsed int) {
	c.statsMutex.Lock()
	defer c.statsMutex.Unlock()

	// 检查是否需要重置每日统计
	now := time.Now()
	if now.Day() != c.stats.LastResetDate.Day() {
		c.stats.DailyTokens = 0
		c.stats.DailyRequests = 0
		c.stats.DailyCostCents = 0
		c.stats.LastResetDate = now
	}

	c.stats.TotalRequests++
	c.stats.TotalTokens += int64(tokensUsed)
	c.stats.DailyRequests++
	c.stats.DailyTokens += int64(tokensUsed)

	// 简单成本计算（硅基流动Qwen2.5-7B约 $0.06/1M tokens）
	// 这里用0.006 cents/1K tokens作为估算
	c.stats.DailyCostCents += float64(tokensUsed) * 0.006
}

// GetStats 获取使用统计
func (c *Client) GetStats() UsageStats {
	c.statsMutex.Lock()
	defer c.statsMutex.Unlock()
	return c.stats
}

// GetSystemPrompt 获取全局System Prompt
func (c *Client) GetSystemPrompt() string {
	return c.config.SystemPrompt
}

// formatSummary 格式化摘要内容，去除列表项后的多余换行
func formatSummary(summary string) string {
	lines := strings.Split(summary, "\n")
	result := make([]string, 0, len(lines))
	inList := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// 跳过空行
		if trimmed == "" {
			inList = false
			continue
		}

		// 检测列表项
		isListItem := false
		runes := []rune(trimmed)
		if len(runes) > 0 {
			first := runes[0]
			// Bullet point: -, *, •
			if first == '-' || first == '*' || first == '•' {
				isListItem = true
			}
			// 数字序号: 1. 2. 3. 等
			if first >= '0' && first <= '9' && len(runes) > 1 && runes[1] == '.' {
				isListItem = true
			}
		}

		// 如果是连续的列表项，紧凑排列
		if isListItem || inList {
			result = append(result, line)
			inList = isListItem
		} else {
			// 非列表项之间添加空行
			if len(result) > 0 {
				result = append(result, "")
			}
			result = append(result, line)
		}
	}

	return strings.Join(result, "\n")
}

// generateZhipuJWTToken 生成智谱AI的JWT token
// 智谱AI的API Key格式为: id.secret
// 需要将id作为payload，使用secret作为HMAC-SHA256密钥生成JWT
func generateZhipuJWTToken(apiKey string) (string, error) {
	// 打印调试信息（隐藏敏感信息）
	maskedKey := maskAPIKey(apiKey)
	logger.Infof("[ZhipuAI] 生成JWT token，API Key: %s", maskedKey)

	// 解析API Key
	parts := strings.Split(apiKey, ".")
	logger.Infof("[ZhipuAI] API Key分割后: %d 个部分", len(parts))

	if len(parts) != 2 {
		return "", fmt.Errorf("invalid API key format, expected id.secret, got %d parts", len(parts))
	}

	id := parts[0]
	secret := parts[1]
	logger.Infof("[ZhipuAI] ID: %s, Secret: %s", id[:min(8, len(id))]+"...", maskAPIKey(secret))

	// 创建JWT payload
	now := time.Now()
	exp := now.Add(1 * time.Hour) // token有效期1小时

	payload := map[string]interface{}{
		"api_key":   id,
		"exp":       exp.Unix(),
		"timestamp": now.Unix(),
	}

	// 序列化payload
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to marshal payload: %w", err)
	}

	// Base64 URL encode payload
	payloadBase64 := base64.RawURLEncoding.EncodeToString(payloadJSON)

	// 创建签名
	// 格式: header.payload
	// 智谱AI使用固定的header: {"alg": "HS256", "sign_type": "SIGN"}
	header := map[string]string{
		"alg":       "HS256",
		"sign_type": "SIGN",
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", fmt.Errorf("failed to marshal header: %w", err)
	}
	headerBase64 := base64.RawURLEncoding.EncodeToString(headerJSON)

	// 计算签名: HMAC-SHA256(secret, header.payload)
	signingInput := headerBase64 + "." + payloadBase64
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(signingInput))
	signature := base64.RawURLEncoding.EncodeToString(h.Sum(nil))

	// 组合完整的JWT token
	token := headerBase64 + "." + payloadBase64 + "." + signature

	return token, nil
}

// min 返回两个整数中的最小值
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
