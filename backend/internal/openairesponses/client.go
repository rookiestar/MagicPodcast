// Package openairesponses runs one metered text request. It never loads
// Codex credentials, retries, follows redirects, or enables external tools.
package openairesponses

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"magicpodcast/internal/aibudget"
	"magicpodcast/internal/codexruntime"
)

const RequestTimeout = 150 * time.Second

func NewScoped(key, org, project, proxy string) (*Client, error) {
	c := New(key)
	c.org = org
	c.project = project
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, ErrInvalid
		}
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = http.ProxyURL(u)
		tr.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, res *http.Response) error {
			if res.StatusCode != http.StatusOK {
				return errTunnelRejected
			}
			return nil
		}
		c.http.Transport = tr
	}
	return c, nil
}

type Client struct {
	org, project string
	key          string
	http         *http.Client
}

func New(key string) *Client {
	return &Client{key: strings.TrimSpace(key), http: &http.Client{Timeout: RequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type Result struct {
	Data        json.RawMessage
	Usage       *aibudget.Usage
	TotalTokens *int64
	Tier        string
}
type Failure struct {
	Status     int
	RetryAfter time.Duration
	Code       string
}

func (f *Failure) Error() string { return "OpenAI request failed: " + f.Code }

var ErrInvalid = errors.New("invalid response configuration")
var ErrIncomplete = errors.New("incomplete model response")
var ErrRefused = errors.New("model refusal")
var errTunnelRejected = errors.New("proxy tunnel rejected")

// ErrNotSent is only for a positively identified pre-dispatch failure.
// Absence of a response or a trace event alone does not prove non-delivery.
var ErrNotSent = errors.New("API connection failed before dispatch")
var ErrTransport = errors.New("API connection unavailable")

type response struct {
	Model, Status string
	Tier          string `json:"service_tier"`
	Output        []struct {
		Type    string
		Content []struct{ Type, Text string }
	}
	Usage *struct {
		Total   *int64 `json:"total_tokens"`
		Input   *int64 `json:"input_tokens"`
		Output  *int64 `json:"output_tokens"`
		Details struct {
			Read  int64  `json:"cached_tokens"`
			Write *int64 `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
	}
}

func safeCode(code string) string {
	switch code {
	case "credit_balance_exhausted", "organization_spend_limit_exceeded", "project_spend_limit_exceeded", "api_key_spend_limit_exceeded", "organization_usage_limit_exceeded", "rate_limit_exceeded", "invalid_api_key", "model_not_found", "insufficient_quota", "invalid_request_error":
		return code
	}
	return "unknown"
}

// Input must be assembled from authorized sources by the backend. Structured
// output must also pass the caller's existing business validator.
type Input struct {
	codexruntime.ExecutionRequest
	Authorized func() bool
	Validate   func(json.RawMessage) error
}

func (c *Client) Run(ctx context.Context, r Input, limit int64, delta func(string) error) (Result, error) {
	var out Result
	if r.Authorized == nil || !r.Authorized() || c == nil || c.key == "" || r.Selection == nil || limit < 16 || limit > 128000 || strings.TrimSpace(r.Prompt) == "" ||
		len(r.RequiredCapabilities) != 0 || r.ToolRestriction == nil || len(r.ToolRestriction.Allowed) != 0 {
		return out, ErrInvalid
	}
	profile, ok := r.Selection.Resolve()
	if !ok || r.ModelProfile != "" && r.ModelProfile != profile.ID {
		return out, ErrInvalid
	}
	tier := "default"
	if r.Selection.Fast {
		tier = "fast"
	}
	structured := len(r.OutputSchema) > 0
	body := map[string]any{"model": profile.Model, "input": r.Prompt, "reasoning": map[string]string{"effort": profile.Effort}, "max_output_tokens": limit, "service_tier": tier, "store": false, "stream": true, "tools": []string{}}
	if structured {
		if r.Validate == nil || !json.Valid(r.OutputSchema) || !strings.HasPrefix(strings.TrimSpace(string(r.OutputSchema)), "{") {
			return out, ErrInvalid
		}
		body["text"] = map[string]any{"format": map[string]any{"type": "json_schema", "name": "result", "strict": true, "schema": r.OutputSchema}}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return out, ErrInvalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/responses", bytes.NewReader(raw))
	if err != nil {
		return out, ErrInvalid
	}
	if c.org != "" && c.project != "" {
		req.Header.Set("OpenAI-Organization", c.org)
		req.Header.Set("OpenAI-Project", c.project)
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	var connected atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	}))
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		// Never refund a prior attempt if a reused connection was replaced.
		var op *net.OpError
		connectFailed := errors.As(err, &op) && (op.Op == "dial" || op.Op == "proxyconnect")
		if !connected.Load() && !errors.Is(err, context.DeadlineExceeded) && (connectFailed || errors.Is(err, errTunnelRejected)) {
			return out, ErrNotSent
		}
		return out, ErrTransport
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		var payload struct{ Error struct{ Code string } }
		_ = json.NewDecoder(io.LimitReader(res.Body, 32768)).Decode(&payload)
		var delay time.Duration
		h := res.Header.Get("Retry-After")
		if seconds, err := strconv.ParseUint(h, 10, 32); err == nil {
			delay = time.Duration(seconds) * time.Second
		} else if when, err := http.ParseTime(h); err == nil {
			delay = time.Until(when)
		}
		return out, &Failure{RetryAfter: delay, Status: res.StatusCode, Code: safeCode(payload.Error.Code)}
	}
	scan := bufio.NewScanner(io.LimitReader(res.Body, 32<<20))
	scan.Buffer(nil, 8<<20)
	var streamed strings.Builder
	refused := false
	for scan.Scan() {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if !r.Authorized() {
			return out, ErrInvalid
		}
		line, valid := strings.CutPrefix(scan.Text(), "data:")
		if !valid {
			continue
		}
		var ev struct {
			Type, Delta, Code string
			Item              struct{ Type, ID string }
			Response          response
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return out, ErrIncomplete
		}
		switch ev.Type {
		case "response.output_item.added", "response.output_item.done":
			if ev.Item.Type == "reasoning" && r.AnalysisProgress != nil {
				r.AnalysisProgress(ev.Item.ID, ev.Type == "response.output_item.added")
			}
		case "response.output_text.delta":
			if refused {
				continue
			}
			if ev.Delta != "" && r.OutputProgress != nil {
				r.OutputProgress()
			}
			streamed.WriteString(ev.Delta)
			if !structured && delta != nil && ev.Delta != "" {
				if err := delta(ev.Delta); err != nil {
					return out, err
				}
			}
		case "response.refusal.delta", "response.refusal.done":
			// The terminal event can still carry a billable receipt. Drain the
			// same bounded stream without publishing any more output.
			refused = true
		case "error":
			return out, &Failure{Code: safeCode(ev.Code)}
		case "response.failed", "response.incomplete", "response.completed":
			v := ev.Response
			if v.Model != profile.Model || v.Tier != "default" && v.Tier != "fast" && v.Tier != "priority" {
				return out, ErrIncomplete
			}
			out.Tier = v.Tier
			if u := v.Usage; u != nil && u.Total != nil && *u.Total >= 0 {
				out.TotalTokens = u.Total
			}
			if u := v.Usage; u != nil && u.Input != nil && u.Output != nil {
				out.Usage = &aibudget.Usage{Total: out.TotalTokens, Input: *u.Input, Output: *u.Output, Read: u.Details.Read, Fast: v.Tier != "default"}
				if u.Details.Write != nil {
					out.Usage.WriteKnown = true
					out.Usage.Write = *u.Details.Write
				}
			}
			if refused {
				return out, ErrRefused
			}
			if ev.Type != "response.completed" || v.Status != "completed" || out.Usage == nil || out.Usage.Fast && !r.Selection.Fast {
				return out, ErrIncomplete
			}
			var text strings.Builder
			for _, item := range v.Output {
				if item.Type == "reasoning" {
					continue
				}
				if item.Type != "message" {
					return out, ErrIncomplete
				}
				for _, part := range item.Content {
					if part.Type == "refusal" {
						return out, ErrRefused
					}
					if part.Type != "output_text" {
						return out, ErrIncomplete
					}
					text.WriteString(part.Text)
				}
			}
			str := text.String()
			if strings.TrimSpace(str) == "" || streamed.Len() > 0 && streamed.String() != str {
				return out, ErrIncomplete
			}
			if structured {
				var fields map[string]json.RawMessage
				if !json.Valid([]byte(str)) {
					return out, codexruntime.WithStructuredFailure(ErrIncomplete, codexruntime.ErrorStructuredParse)
				}
				if json.Unmarshal([]byte(str), &fields) != nil || fields == nil {
					return out, codexruntime.WithStructuredFailure(ErrIncomplete, codexruntime.ErrorStructuredShape)
				}
				out.Data = json.RawMessage(str)
			} else {
				out.Data, _ = json.Marshal(map[string]string{"text": str})
			}
			if r.Validate != nil && r.Validate(out.Data) != nil {
				out.Data = nil
				return out, ErrIncomplete
			}
			return out, nil
		}
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if refused {
		return out, ErrRefused
	}
	return out, ErrIncomplete
}
