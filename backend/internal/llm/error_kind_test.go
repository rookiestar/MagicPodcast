package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"magicpodcast/internal/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func errorBody(message, code string) []byte {
	return []byte(`{"error":{"message":"` + message + `","code":"` + code + `","type":"invalid_request_error"}}`)
}

func newTestClient(t *testing.T, serverURL string) *Client {
	t.Helper()
	return NewClient(&config.LLMConfig{
		Enabled:            true,
		Provider:           config.LLMProviderDeepSeek,
		APIKey:             "test-key",
		BaseURL:            serverURL,
		DefaultModel:       "deepseek-flash",
		Timeout:            5,
		MaxRetries:         2,
		RetryInterval:      1,
		RateLimitPerMinute: 6000,
	})
}

// TestClassifyError 验证错误类别区分：临时失败、限流、截断、鉴权、额度、
// 内容拒绝与未知。
func TestClassifyError(t *testing.T) {
	assert.Equal(t, ErrorKindAuth, (&APIStatusError{StatusCode: 401}).Kind())
	assert.Equal(t, ErrorKindAuth, (&APIStatusError{StatusCode: 403}).Kind())
	assert.Equal(t, ErrorKindQuota, (&APIStatusError{StatusCode: 402}).Kind())
	assert.Equal(t, ErrorKindQuota, (&APIStatusError{Message: "Insufficient Balance"}).Kind())
	assert.Equal(t, ErrorKindRateLimited, (&APIStatusError{StatusCode: 429}).Kind())
	assert.Equal(t, ErrorKindRateLimited, (&APIStatusError{StatusCode: 503}).Kind())
	assert.Equal(t, ErrorKindContentReject, (&APIStatusError{StatusCode: 400, Message: "Content Exists Potential Risk"}).Kind())
	assert.Equal(t, ErrorKindContentReject, (&APIStatusError{Message: "内容审核未通过"}).Kind())
	assert.Equal(t, ErrorKindTransient, (&APIStatusError{StatusCode: 500}).Kind())
	assert.Equal(t, ErrorKindTruncated, ClassifyError(ErrIncompleteCompletion))
	assert.Equal(t, ErrorKindTransient, ClassifyError(assert.AnError))
	assert.Equal(t, ErrorKindNone, ClassifyError(nil))
	assert.False(t, RetryableClass(ErrorKindAuth))
	assert.False(t, RetryableClass(ErrorKindQuota))
	assert.False(t, RetryableClass(ErrorKindContentReject))
	assert.True(t, RetryableClass(ErrorKindRateLimited))
}

// TestRateLimitRetriesWithBackoff 限流（429）沿用既有退避等待后恢复。
func TestRateLimitRetriesWithBackoff(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) <= 2 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited","code":"429"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(chatCompletionBody("deepseek-flash", "## 总体概览\n限流恢复摘要", "stop", 30))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.GenerateSummary(context.Background(), "", "test", SummaryOptions{MaxTokens: 8})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Contains(t, result.Summary, "限流恢复摘要")
	assert.Equal(t, int32(3), attempts.Load(), "限流按既有退避等待重试")
	assert.Equal(t, 3, result.Attempts, "实测调用次数计入结果")
}

// TestAuthAndQuotaStopRequest 鉴权与额度错误停止原请求，不重试。
func TestAuthAndQuotaStopRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   []byte
		kind   ErrorKind
	}{
		{"auth", http.StatusUnauthorized, errorBody("invalid api key", "401"), ErrorKindAuth},
		{"quota", http.StatusPaymentRequired, errorBody("insufficient balance", "402"), ErrorKindQuota},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write(tc.body)
			}))
			defer server.Close()

			client := newTestClient(t, server.URL)
			_, err := client.GenerateSummary(context.Background(), "", "test", SummaryOptions{MaxTokens: 8})
			require.Error(t, err)
			assert.Equal(t, tc.kind, ClassifyError(err))
			assert.Equal(t, int32(1), attempts.Load(), "该类别停止原请求")
		})
	}
}

// summarizerTestServer 构造带摘要入口的 Summarizer 测试件。
func summarizerTestServer(t *testing.T, handler http.HandlerFunc) (*Summarizer, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	client := newTestClient(t, server.URL)
	t.Cleanup(server.Close)
	return NewSummarizer(client, newSummarizerPromptManager(t)), server
}

// TestWholeBatchContentRejectionKeepsList 任务 1209 场景：整批内容拒绝且
// 无法定位时保留清单与原因，只发一次请求，不拆试不改写。
func TestWholeBatchContentRejectionKeepsList(t *testing.T) {
	var attempts atomic.Int32
	summarizer, _ := summarizerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(errorBody("Content Exists Potential Risk", "content_filter"))
	})

	data := []EpisodeReportData{{
		PodcastTitle: "科技早谈",
		Episodes: []EpisodeDetail{
			{Title: "第一期", ShowNotes: "A"},
			{Title: "第二期", ShowNotes: "B"},
			{Title: "第三期", ShowNotes: "C"},
			{Title: "第四期", ShowNotes: "D"},
		},
	}}
	result, err := summarizer.GenerateForReport(context.Background(), data, "科技日报", "请总结：{{range .Podcasts}}{{range .Episodes}}{{.Title}}：{{.ShowNotes}}{{end}}{{end}}", SummaryOptions{MaxEpisodes: 20})
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Equal(t, ErrorKindContentReject, ClassifyError(err))
	assert.Equal(t, int32(1), attempts.Load(), "整批拒绝不拆试、不重发")
	assert.True(t, strings.Contains(err.Error(), "Content Exists Potential Risk"), "拒绝原因可读")
}

// TestLocalizedContentRejectionExcludesOneOfTen 服务明确定位被拒单集时，
// 仅剔除该集重试：10 集中 9 集可用，实测调用 2 次。
func TestLocalizedContentRejectionExcludesOneOfTen(t *testing.T) {
	var attempts atomic.Int32
	summarizer, _ := summarizerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if attempts.Load() == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(errorBody("Content Exists Potential Risk: 单集「被拒单集九」未通过内容审核", "content_filter"))
			return
		}
		_, _ = w.Write(chatCompletionBody("deepseek-flash", "## 总体概览\n其余内容摘要", "stop", 60))
	})

	episodes := make([]EpisodeDetail, 0, 10)
	for i := 1; i <= 10; i++ {
		episodes = append(episodes, EpisodeDetail{Title: "常规单集" + strconv.Itoa(i), ShowNotes: "内容"})
	}
	episodes[8].Title = "被拒单集九"
	data := []EpisodeReportData{{PodcastTitle: "科技早谈", Episodes: episodes}}

	result, err := summarizer.GenerateForReport(context.Background(), data, "科技日报", "请总结：{{range .Podcasts}}{{range .Episodes}}{{.Title}}：{{.ShowNotes}}{{end}}{{end}}", SummaryOptions{MaxEpisodes: 20})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Contains(t, result.Summary, "其余内容摘要")
	assert.Equal(t, []string{"被拒单集九"}, result.ExcludedEpisodes)
	assert.Equal(t, 10, result.RequestedEpisodes)
	assert.Equal(t, 9, result.OfferedEpisodes, "10 集中 9 集进入摘要")
	assert.Equal(t, 2, result.Attempts, "实测调用 2 次（1 次拒绝 + 1 次剔除重试）")
}

// TestSamplingFactsOnResult 主动抽样事实：条目数超过上限时记录分母与样本数。
func TestSamplingFactsOnResult(t *testing.T) {
	summarizer, _ := summarizerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(chatCompletionBody("deepseek-flash", "## 总体概览\n抽样摘要", "stop", 40))
	})

	episodes := make([]EpisodeDetail, 0, 25)
	for i := 0; i < 25; i++ {
		episodes = append(episodes, EpisodeDetail{Title: "单集", ShowNotes: "内容"})
	}
	result, err := summarizer.GenerateForReport(context.Background(),
		[]EpisodeReportData{{PodcastTitle: "科技早谈", Episodes: episodes}},
		"科技日报", "请总结：{{range .Podcasts}}{{range .Episodes}}{{.Title}}：{{.ShowNotes}}{{end}}{{end}}", SummaryOptions{MaxEpisodes: 20})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, 25, result.RequestedEpisodes)
	assert.Equal(t, 20, result.OfferedEpisodes, "仅上限内的单集进入提示词")
}

func TestSharedRecoveryBudgetAndFinalFailure(t *testing.T) {
	var calls atomic.Int32
	summarizer, _ := summarizerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(400)
			_, _ = w.Write(errorBody("Content Exists Potential Risk: 单集「拒绝」未通过内容审核", "content_filter"))
			return
		}
		w.WriteHeader(503)
		_, _ = w.Write(errorBody("busy", "unavailable"))
	})
	data := []EpisodeReportData{{PodcastTitle: "测试", Episodes: []EpisodeDetail{{Title: "拒绝"}, {Title: "保留"}}}}
	r, err := summarizer.GenerateForReport(t.Context(), data, "日报", "{{range .Podcasts}}{{range .Episodes}}{{.Title}}{{end}}{{end}}", SummaryOptions{})
	require.Error(t, err)
	require.Equal(t, ErrorKindRateLimited, ClassifyError(err))
	require.Equal(t, 3, summaryResultAttempts(r, err))
	require.Equal(t, int32(3), calls.Load())
}
func TestLongRetryAfterDoesNotExceedDeadline(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(429)
		_, _ = w.Write(errorBody("busy", "limit"))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := newTestClient(t, server.URL).GenerateSummary(ctx, "", "test", SummaryOptions{})
	require.Error(t, err)
	require.Equal(t, ErrorKindRateLimited, ClassifyError(err))
	require.Equal(t, int32(1), calls.Load())
}
