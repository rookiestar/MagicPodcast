package episodecopilot

import (
	"context"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/aibudget"
	"magicpodcast/internal/airouting"
	"magicpodcast/internal/codexruntime"
	"strings"
	"testing"
)

func TestQuestionSelectionAcrossResearchAndAnswer(t *testing.T) {
	loader := &fakeContextLoader{context: EpisodeContext{EpisodeID: 41, EpisodeTitle: "公开主题", Transcript: "内部完整原文", PrivateNotes: "私人资料"}}
	runtime := newFakeRuntime()
	service, err := NewService(loader, runtime, t.TempDir())
	require.NoError(t, err)
	_, err = service.Ask(context.Background(), QuestionRequest{EpisodeID: 41, Question: "主题", Fast: true})
	require.ErrorIs(t, err, ErrUnsupportedProfile)
	for _, id := range []string{"quick", "balanced", "deep"} {
		for _, fast := range []bool{false, true} {
			var stages []string
			task := airouting.Task{ID: "round", Available: func(codexruntime.Selection) bool { return true }, Authorized: func() bool { return true }, Dispatch: func(ctx context.Context, step airouting.Step) (o airouting.Outcome, e error) {
				stages = append(stages, step.ID)
				assert.Equal(t, map[string]int64{"quick": 2048, "balanced": 6144, "deep": 12288}[id], step.OutputLimit)
				assert.Equal(t, codexruntime.Selection{ID: codexruntime.ModelProfileID(id), Fast: fast}, *step.Input.Selection)
				assert.NotContains(t, step.Input.Prompt, "私人资料")
				switch step.ID {
				case "round/" + airouting.EpisodeCoverageStep:
					o.Channel = "subscription"
					assert.Contains(t, step.Input.Prompt, "内部完整原文")
					assert.Empty(t, step.Input.ToolRestriction.Allowed)
					o.Data = episodeQuoteMiss.result
				case "round/research":
					o.Channel = "subscription"
					assert.NotContains(t, step.Input.Prompt, "内部完整原文")
					assert.Equal(t, []codexruntime.ToolCapability{codexruntime.ToolWebSearch}, step.Input.ToolRestriction.Allowed)
					o.Data = []byte(`{"resources":[],"conflicts":["本集没有发言片段"],"limitations":["未提供逐字稿，无法核对"]}`)
					if fast {
						o.Data = []byte(`{"resources":[{"url":"https://example.com/reference","original_read":true,"quote":"公开页面的正文。","title":"核实背景","relevance":"背景"}],"conflicts":["本集没有发言片段"],"limitations":["未提供逐字稿，无法核对"]}`)
					}
				case "round/answer":
					o.Channel = "api"
					o.Tier = "default"
					o.Usage = &aibudget.Usage{Input: 100, Output: 10}
					assert.Contains(t, step.Input.Prompt, "内部完整原文")
					assert.NotContains(t, step.Input.Prompt, "未提供逐字稿")
					assert.NotContains(t, step.Input.Prompt, "本集没有发言片段")
					assert.Empty(t, step.Input.ToolRestriction.Allowed)
					e = step.Delta("根据原文 [逐字稿 L1-L1]。")
					o.Data = []byte(`{"text":"根据原文 [逐字稿 L1-L1]。"}`)
				}
				return o, e
			}}
			ctx := airouting.WithTask(context.Background(), task)
			scope, e := service.ContextScope(ctx, 41)
			require.NoError(t, e)
			for _, p := range scope.Profiles {
				require.True(t, p.FastAvailable)
				require.Equal(t, "Standard", p.ServiceTierName)
			}
			events, e := service.Ask(ctx, QuestionRequest{EpisodeID: 41, Question: "节目在讨论什么？", ProfileID: id, Fast: fast})
			require.NoError(t, e)
			var body strings.Builder
			var details []string
			for ev := range events {
				require.NotEqual(t, EventTypeError, ev.Type, ev.Message)
				if ev.Type == EventTypeComplete {
					details = ev.RouteDetails
				}
				if ev.Type == EventTypeAnswerDelta {
					body.WriteString(ev.Message)
				}
			}
			require.Len(t, details, 3)
			require.Contains(t, details[0], "核对单集原文 · 订阅")
			require.Contains(t, details[1], "公开研究 · 订阅")
			require.Contains(t, details[2], "生成回答 · API")
			require.Contains(t, details[2], "标准 · $0.")
			require.Contains(t, body.String(), "根据原文")
			require.NotContains(t, body.String(), "未提供逐字稿")
			require.NotContains(t, body.String(), "本集没有发言片段")
			if fast {
				require.Contains(t, body.String(), "https://example.com/reference")
				require.Contains(t, body.String(), "公开资料仅供交叉核对")
			} else {
				require.Contains(t, body.String(), "公开检索未能独立核实")
			}
			require.Equal(t, []string{"round/" + airouting.EpisodeCoverageStep, "round/research", "round/answer"}, stages)
		}
	}
	require.Empty(t, runtime.Requests())
}

func TestSubscriptionGateOnLocalCheckKeepsExistingAnswerRoute(t *testing.T) {
	loader := &fakeContextLoader{context: EpisodeContext{EpisodeID: 41, Transcript: "原文证据。"}}
	service, err := NewService(loader, newFakeRuntime(), t.TempDir())
	require.NoError(t, err)
	var stages []string
	task := airouting.Task{
		ID:         "round",
		Available:  func(codexruntime.Selection) bool { return true },
		Authorized: func() bool { return true },
		Dispatch: func(_ context.Context, step airouting.Step) (out airouting.Outcome, err error) {
			stages = append(stages, step.ID)
			switch step.ID {
			case "round/" + airouting.EpisodeCoverageStep, "round/research":
				return out, airouting.ErrPaused
			case "round/answer":
				out.Channel = "api"
				out.Data = []byte(`{"text":"原文证据。 [逐字稿 L1]"}`)
				return out, step.Delta("原文证据。 [逐字稿 L1]")
			default:
				t.Errorf("unexpected step %q", step.ID)
				return out, airouting.ErrPaused
			}
		},
	}
	stream, err := service.Ask(airouting.WithTask(context.Background(), task), QuestionRequest{
		EpisodeID: 41, Question: "有什么证据？",
	})
	require.NoError(t, err)
	_, complete, failure, answer := observe(stream)
	require.Nil(t, failure)
	require.NotNil(t, complete)
	require.Contains(t, answer.String(), "原文证据。 [逐字稿 L1]")
	require.Equal(t, []string{"round/" + airouting.EpisodeCoverageStep, "round/research", "round/answer"}, stages)
}
