package llm

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrorKind 区分摘要调用的失败类别（#756 §02）：
// 临时失败可退避重试，限流按等待重试，截断沿用精简恢复，鉴权、额度与
// 明确内容拒绝停止原请求，已发送且结果未知不自动重发（由报告上的在途
// 标记承载），其余保持未知。
type ErrorKind string

const (
	ErrorKindNone           ErrorKind = ""
	ErrorKindTransient      ErrorKind = "transient"
	ErrorKindRateLimited    ErrorKind = "rate_limited"
	ErrorKindTruncated      ErrorKind = "truncated"
	ErrorKindAuth           ErrorKind = "auth"
	ErrorKindQuota          ErrorKind = "quota"
	ErrorKindContentReject  ErrorKind = "content_rejected"
	ErrorKindSentUnknown    ErrorKind = "sent_unknown"
	ErrorKindUnknownFailure ErrorKind = "unknown"
)

// APIStatusError 是带 HTTP 状态与供应商错误码的摘要调用失败，供分类与
// 上层（报告记录、执行历史）持久化可读原因。
type APIStatusError struct {
	RetryAfter time.Duration
	StatusCode int
	Code       string
	Type       string
	Message    string
}

func (e *APIStatusError) Error() string {
	text := "LLM API错误: " + e.Message
	if e.Code != "" {
		text += " (code: " + e.Code + ")"
	}
	if e.StatusCode != 0 {
		text += fmtStatus(e.StatusCode)
	}
	return text
}

func fmtStatus(status int) string {
	if status == 0 {
		return ""
	}
	return " [http " + strconv.Itoa(status) + "]"
}

var ErrSentUnknown = errors.New("已发送，结果待核实")

// Kind 按状态码与供应商错误文本归类。
func (e *APIStatusError) Kind() ErrorKind {
	status := e.StatusCode
	message := strings.ToLower(e.Message + " " + e.Code + " " + e.Type)
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrorKindAuth
	case http.StatusPaymentRequired:
		return ErrorKindQuota

	}
	// 内容审核拒绝：供应商可能在 400 或业务错误体中返回固定文案
	//（如 DeepSeek「Content Exists Potential Risk」）。只做明示匹配，
	// 不猜测归因。
	for _, marker := range contentRejectMarkers {
		if strings.Contains(message, marker) {
			return ErrorKindContentReject
		}
	}
	if strings.Contains(message, "insufficient_quota") || strings.Contains(message, "insufficient balance") || strings.Contains(message, "额度不足") || strings.Contains(message, "余额不足") || strings.Contains(message, "arrears") {
		return ErrorKindQuota
	}
	if status == 429 || status == 503 {
		return ErrorKindRateLimited
	}
	if status >= 500 {
		return ErrorKindTransient
	}
	return ErrorKindUnknownFailure
}

// contentRejectMarkers 是已知内容审核拒绝文案的明示标记（小写比较）。
var contentRejectMarkers = []string{
	"content exists potential risk", "content exists risk",
	"content_filter",
	"content filter",
	"内容审核",
	"敏感内容",
	"存在风险",
}

// Kind 类别判定入口：截断与已发送未知优先，其余按类型化错误归类。
func ClassifyError(err error) ErrorKind {
	if err == nil {
		return ErrorKindNone
	}
	if errors.Is(err, ErrSentUnknown) {
		return ErrorKindSentUnknown
	}
	if errors.Is(err, ErrIncompleteCompletion) {
		return ErrorKindTruncated
	}
	var statusErr *APIStatusError
	if errors.As(err, &statusErr) {
		return statusErr.Kind()
	}
	text := strings.ToLower(err.Error())
	for _, marker := range contentRejectMarkers {
		if strings.Contains(text, marker) {
			return ErrorKindContentReject
		}
	}
	if strings.Contains(text, "http请求失败") || strings.Contains(text, "timeout") ||
		strings.Contains(text, "connection") || strings.Contains(text, "eof") ||
		strings.Contains(text, "context deadline") {
		return ErrorKindTransient
	}
	if strings.Contains(text, "llm api错误") || strings.Contains(text, "llm api返回错误状态") {
		// 未类型化的历史错误文本：按可读文本归入未知，不猜测。
		return ErrorKindUnknownFailure
	}
	return ErrorKindTransient
}

// RetryableClass reports whether the kind may reuse the existing bounded
// client retry (network backoff / rate-limit wait). Auth, quota, content
// rejection, and truncation stop the original request.
func RetryableClass(kind ErrorKind) bool {
	switch kind {
	case ErrorKindTransient, ErrorKindRateLimited:
		return true
	default:
		return false
	}
}
