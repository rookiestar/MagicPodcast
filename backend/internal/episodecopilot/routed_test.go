package episodecopilot

import (
	"context"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
				case "round/research":
					assert.NotContains(t, step.Input.Prompt, "内部完整原文")
					assert.Equal(t, []codexruntime.ToolCapability{codexruntime.ToolWebSearch}, step.Input.ToolRestriction.Allowed)
					o.Data = []byte(`{"resources":[],"conflicts":[],"limitations":[]}`)
				case "round/answer":
					assert.Contains(t, step.Input.Prompt, "内部完整原文")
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
			for ev := range events {
				require.NotEqual(t, EventTypeError, ev.Type, ev.Message)
				if ev.Type == EventTypeAnswerDelta {
					body.WriteString(ev.Message)
				}
			}
			require.Contains(t, body.String(), "根据原文")
			require.Equal(t, []string{"round/research", "round/answer"}, stages)
		}
	}
	require.Empty(t, runtime.Requests())
}
