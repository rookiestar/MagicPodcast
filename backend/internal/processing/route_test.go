package processing

import (
	"context"
	"fmt"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/airouting"
	"magicpodcast/internal/codexruntime"
	"path/filepath"
	"strings"
	"testing"
)

func TestSynthesisRouteCheckpoints(t *testing.T) {
	for _, pauseAt := range []int{2, 3} {
		root, e := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, e)
		a := &FeishuMinutesAdapter{workRoot: root}
		req := TranscriptionRequest{RunID: 33, EpisodeID: 3, PipelineVersion: NativeMinutesPipelineVersion}
		out := TranscriptionProgress{SkillVersions: map[string]string{}}
		for i := 1; i <= 2; i++ {
			out.Segments = append(out.Segments, TranscriptSegment{Order: i, Text: strings.Repeat("x", 60000), StartMS: int64(i * 1000)})
		}
		calls := 0
		ids := map[string]bool{}
		task := airouting.Task{ID: "test", Authorized: func() bool { return true }, Dispatch: func(ctx context.Context, step airouting.Step) (o airouting.Outcome, err error) {
			require.Equal(t, codexruntime.Selection{ID: codexruntime.SynthesisProfile}, *step.Input.Selection)
			calls++
			require.False(t, ids[step.ID])
			if calls == pauseAt {
				return o, airouting.ErrPaused
			}
			ids[step.ID] = true
			order := len(ids)
			if order > 2 {
				order = 1
			}
			o.Data = []byte(fmt.Sprintf(`{"summary":"观点发生变化","topics":[{"title":"观点","body":"核对证据%d","quote":"xxxxxxxx","order":%d}]}`, order, order))
			return o, nil
		}}
		ctx := airouting.WithTask(context.Background(), task)
		require.Error(t, a.synthesize(ctx, req, &out))
		require.Empty(t, out.MinutesSummary)
		a = &FeishuMinutesAdapter{workRoot: root}
		req.synthesisRunID, req.RunID = 33, 34
		require.NoError(t, a.synthesize(ctx, req, &out))
		require.Equal(t, 4, calls)
		require.Len(t, out.MinutesEnrichment.Topics, 2)
		require.NotEqual(t, synthesisVersion, out.SkillVersions["episode-synthesis"])
	}
}

func TestSynthesisAnchor(t *testing.T) {
	refs := map[int][]string{1: {"开场"}, 2: {"重复"}, 3: {"重复"}, 4: {"最后仅批准周六延长一小时。"}}
	for _, q := range []string{"", "重复", "不存在", "一小时", "仅批准周六延长一小时"} {
		raw := []byte(fmt.Sprintf(`{"summary":"投票","topics":[{"title":"结果","body":"最终决定","quote":"%s","order":1}]}`, q))
		got, ok := decodeSynthesis(raw, refs, true)
		require.Equal(t, q == "仅批准周六延长一小时", ok)
		if ok {
			require.Equal(t, 4, got.Topics[0].Order)
		}
	}
}

func TestRepeatedQuoteKeepsDistinctiveAdjacentSpeech(t *testing.T) {
	lines := []TranscriptSegment{{Order: 1, Text: "议案尚未表决"}, {Order: 2, Text: "再次宣读"}, {Order: 3, Text: "其后撤销议案"}, {Order: 4, Text: "再次宣读"}}
	for body, want := range map[string]int{"现场尚未表决": 1, "随后撤销议案": 3, "尚未表决就撤销议案": 2, "没有对应原文": 2} {
		topic := synthesisTopic{Order: 2, Quote: "再次宣读", Body: body}
		alignRepeatedQuote(&topic, lines)
		require.Equal(t, want, topic.Order)
	}
}

func TestTopicOpeningPrecedesNumberedQuote(t *testing.T) {
	const opening = "林澜主持开场，约定匿名。"
	const detail = "这是访谈整理第2条现场记录，正在逐项核对材料。"
	for _, tc := range []struct {
		name, speaker, body, extra string
		want                       int
	}{
		{"opening", "A", "林澜主持开场并约定匿名。随后逐项核对材料。", "", 1},
		{"different speaker", "B", "林澜主持开场并约定匿名。", "", 2},
		{"ambiguous", "A", "林澜主持开场并约定匿名。", opening, 2},
		{"later mention", "A", "逐项核对材料，另提及林澜主持开场。", "", 2},
		{"same opening", "A", "林澜主持开场并约定匿名。", "林澜主持开场。", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := []TranscriptSegment{{Order: 1, Speaker: tc.speaker, Text: opening}, {Order: 2, Speaker: "A", Text: detail}, {Order: 3, Speaker: "A", Text: tc.extra}}
			topic := synthesisTopic{Order: 2, Quote: detail, Body: tc.body}
			alignRepeatedQuote(&topic, lines)
			require.Equal(t, tc.want, topic.Order)
			require.Equal(t, lines[tc.want-1].Text, topic.Quote)
		})
	}
}
