package openairesponses

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/codexruntime"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fixture() Input {
	return Input{ExecutionRequest: codexruntime.ExecutionRequest{Prompt: "public", Selection: &codexruntime.Selection{ID: "quick"}, ToolRestriction: &codexruntime.ToolRestriction{}}, Authorized: func() bool { return true }}
}
func mock(t *testing.T, status int, body string, check func(map[string]any)) *Client {
	c := New("test-key")
	calls := 0
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, 1, calls)
		require.Equal(t, "https://api.openai.com/v1/responses", r.URL.String())
		require.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		var b map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&b))
		require.Equal(t, false, b["store"])
		require.Empty(t, b["tools"])
		require.Equal(t, "public", b["input"])
		if check != nil {
			check(b)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Location": {"https://example.invalid"}}}, nil
	})
	return c
}

const done = "data: " + `{"type":"response.completed","response":{"model":"%s","status":"completed","service_tier":"%s","usage":{"input_tokens":17,"output_tokens":3},"output":[{"type":"message","content":[{"type":"output_text","text":%q}]}]}}` + "\n\n"
const delta = "data: " + `{"type":"response.output_text.delta","delta":"好"}` + "\n\n"

func TestMatrix(t *testing.T) {
	for _, v := range []struct {
		id            codexruntime.ModelProfileID
		model, effort string
	}{{"quick", "gpt-6.1-terra", "medium"}, {"balanced", "gpt-6.2-astra", "low"}, {"deep", "gpt-6.3-astra", "medium"}, {"identity", "gpt-6.1-terra", "medium"}, {"synthesis", "gpt-6.1-terra", "high"}} {
		for _, fast := range []bool{false, true} {
			r := fixture()
			r.Selection.ID = v.id
			r.Selection.Fast = fast
			tier := "default"
			if fast {
				tier = "fast"
			}
			c := mock(t, 200, delta+fmt.Sprintf(done, v.model, tier, "好"), func(b map[string]any) {
				require.Equal(t, v.model, b["model"])
				require.Equal(t, tier, b["service_tier"])
				require.Equal(t, v.effort, b["reasoning"].(map[string]any)["effort"])
			})
			var got string
			out, err := c.Run(context.Background(), r, 256, func(s string) error { got += s; return nil })
			if fast && (v.id == "identity" || v.id == "synthesis") {
				require.ErrorIs(t, err, ErrInvalid)
				continue
			}
			require.NoError(t, err)
			require.Equal(t, "好", got)
			require.Equal(t, fast, out.Usage.Fast)
			require.False(t, out.Usage.WriteKnown)
		}
	}
}
func TestFailClosed(t *testing.T) {
	r := fixture()
	end := fmt.Sprintf(done, "gpt-6.1-terra", "default", "好")
	for _, s := range []string{delta, delta + "data: {", strings.Replace(end, "completed", "incomplete", 1), strings.Replace(end, "usage", "missing", 1), strings.Replace(end, "default", "fast", 1), strings.Replace(end, "output_text", "refusal", 1), strings.Replace(end, "message", "function_call", 1), strings.Replace(end, "default", "ultrafast", 1), delta + strings.Replace(end, "好", "坏", 1)} {
		out, e := mock(t, 200, s, nil).Run(context.Background(), r, 64, nil)
		require.Error(t, e)
		require.Empty(t, out.Data)
	}
	for _, status := range []int{307, 401, 429, 503} {
		_, e := mock(t, status, `{"error":{"code":"secret","message":"secret"}}`, nil).Run(context.Background(), r, 64, nil)
		require.Error(t, e)
		require.NotContains(t, e.Error(), "secret")
	}
	ctx, cancel := context.WithCancel(context.Background())
	_, e := mock(t, 200, delta+end, nil).Run(ctx, r, 64, func(string) error { cancel(); return nil })
	require.ErrorIs(t, e, context.Canceled)
	c := New("key")
	c.http.Transport = transport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected outbound"); return nil, nil })
	for _, f := range []func(*Input){func(r *Input) { r.Authorized = func() bool { return false } }, func(r *Input) { r.Selection.ID = "foreign" }, func(r *Input) { r.ToolRestriction = nil }, func(r *Input) { r.RequiredCapabilities = []string{"search"} }, func(r *Input) { r.OutputSchema = json.RawMessage("null") }} {
		r := fixture()
		f(&r)
		_, e := c.Run(context.Background(), r, 64, nil)
		require.ErrorIs(t, e, ErrInvalid)
	}
}
func TestStructuredDowngrade(t *testing.T) {
	r := fixture()
	r.Selection.Fast = true
	r.OutputSchema = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	r.Validate = func(b json.RawMessage) error {
		if string(b) != "{}" {
			return ErrInvalid
		}
		return nil
	}
	for _, s := range []string{"{}", `{"unexpected":1}`, "[", "[]"} {
		out, e := mock(t, 200, fmt.Sprintf(done, "gpt-6.1-terra", "default", s), nil).Run(context.Background(), r, 64, func(string) error { t.Fatal("structured leak"); return nil })
		require.False(t, out.Usage.Fast)
		if s == "{}" {
			require.NoError(t, e)
		} else {
			require.ErrorIs(t, e, ErrIncomplete)
			if s == "[" {
				require.Equal(t, codexruntime.ErrorStructuredParse, codexruntime.StructuredFailureCode(e))
				require.EqualError(t, e, ErrIncomplete.Error())
			}
			if s == "[]" {
				require.Equal(t, codexruntime.ErrorStructuredShape, codexruntime.StructuredFailureCode(e))
				require.EqualError(t, e, ErrIncomplete.Error())
			}
			require.Empty(t, out.Data)
		}
	}
}

func TestScopeAndExplicitProxy(t *testing.T) {
	c, err := NewScoped("fake", "org-fixture", "proj_fixture", "http://127.0.0.1:7890")
	require.NoError(t, err)
	proxy, err := c.http.Transport.(*http.Transport).Proxy(nil)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1:7890", proxy.Host)
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "org-fixture", r.Header.Get("OpenAI-Organization"))
		require.Equal(t, "proj_fixture", r.Header.Get("OpenAI-Project"))
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(done, "gpt-6.1-terra", "default", "ok")))}, nil
	})
	_, err = c.Run(context.Background(), fixture(), 256, nil)
	require.NoError(t, err)
	_, err = NewScoped("fake", "org-fixture", "proj_fixture", ":")
	require.ErrorIs(t, err, ErrInvalid)
}

func TestRefusalStillCollectsTerminalUsage(t *testing.T) {
	marker := "data: " + `{"type":"response.refusal.delta","delta":"refusal"}` + "\n\n"
	receipt := fmt.Sprintf(done, "gpt-6.1-terra", "default", "好")
	for _, terminal := range []string{"", receipt} {
		out, err := mock(t, 200, marker+delta+terminal, nil).Run(context.Background(), fixture(), 64, func(string) error { t.Fatal("output following refusal"); return nil })
		require.ErrorIs(t, err, ErrRefused)
		require.Empty(t, out.Data)
		if terminal == "" {
			require.Nil(t, out.Usage)
		} else {
			require.NotNil(t, out.Usage)
			require.EqualValues(t, 3, out.Usage.Output)
		}
	}
}

func TestTotalOnlyDoesNotAuthorizeSettlement(t *testing.T) {
	body := strings.Replace(fmt.Sprintf(done, "gpt-6.1-terra", "default", "好"), `"input_tokens":17,"output_tokens":3`, `"total_tokens":20`, 1)
	out, err := mock(t, 200, body, nil).Run(context.Background(), fixture(), 256, nil)
	require.ErrorIs(t, err, ErrIncomplete)
	require.Nil(t, out.Usage)
	require.NotNil(t, out.TotalTokens)
	require.EqualValues(t, 20, *out.TotalTokens)
}
