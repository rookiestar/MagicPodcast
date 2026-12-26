package feed

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrArticleGone 表示原始页面明确失效（包括跳到其他页面），区别于临时网络错误。
var ErrArticleGone = errors.New("public article unavailable")

func IsPublicArticleURL(raw string) bool {
	if len(raw) > 1500 || !IsPublicAlternativeURL(raw) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.RawQuery == "" && !u.ForceQuery &&
		u.Fragment == "" && !strings.ContainsAny(u.Path, "\\\r\n\x00") &&
		!strings.ContainsAny(u.Host, " _")
}

// NewPublicArticleReader 固定使用公共网络传输、站点流量控制和 robots 规则。
// 不跟随原文跳转，防止引用被跨站替换或绕过目标路径的 robots 规则。
func NewPublicArticleReader() func(context.Context, string) ([]byte, error) {
	f := NewPublicAlternativeFetcher(SharedCoordinator())
	return func(ctx context.Context, raw string) ([]byte, error) {
		if !IsPublicArticleURL(raw) {
			return nil, ErrFeedUnsafeRedirect
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if !f.checkRobots(ctx, raw).Allowed {
			return nil, errors.New("public article disallowed")
		}
		release, err := f.coordinator.AcquireDomainSlot(ctx, raw)
		if err != nil {
			return nil, err
		}
		defer release()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return nil, err
		}
		request.Header.Set("User-Agent", f.userAgent())
		request.Header.Set("Accept", "text/html")
		client := *f.httpClient
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone ||
			(resp.StatusCode >= 300 && resp.StatusCode < 400) {
			return nil, ErrArticleGone
		}
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
			return nil, errors.New("cannot read public article")
		}
		const maxBytes = 2 << 20
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		if err != nil || len(body) > maxBytes {
			return nil, errors.New("incomplete public article")
		}
		return body, nil
	}
}
