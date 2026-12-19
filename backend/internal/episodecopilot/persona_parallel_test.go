package episodecopilot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/personidentity"
)

// Block each startup until the other has entered CreateExecution. A
// serial startup would leave the first call waiting on the timeout.
type simultaneousComparisonRuntime struct {
	*fakeRuntime
	t            *testing.T
	draft, check chan struct{}
}

func (r *simultaneousComparisonRuntime) CreateExecution(ctx context.Context, req codexruntime.ExecutionRequest) (codexruntime.ExecutionSnapshot, error) {
	var wait chan struct{}
	switch {
	case strings.Contains(string(req.OutputSchema), `"sufficient"`):
		close(r.check)
		wait = r.draft
	case strings.Contains(req.Prompt, comparisonAnswerOpening):
		close(r.draft)
		wait = r.check
	default:
		return r.fakeRuntime.CreateExecution(ctx, req)
	}
	select {
	case <-wait:
		return r.fakeRuntime.CreateExecution(ctx, req)
	case <-time.After(2 * time.Second):
		r.t.Error("draft and coverage startup did not overlap")
		return r.fakeRuntime.CreateExecution(ctx, req)
	}
}

func TestRefinedComparisonPublishesOnlyAfterCoverage(t *testing.T) {
	for _, sufficient := range []bool{true, false} {
		name := "enough"
		if !sufficient {
			name = "missing"
		}
		t.Run(name, func(t *testing.T) {
			person := personidentity.PersonView{ID: 9, DisplayName: "张三", Status: "confirmed", ConfirmedSpeech: 2}
			people := &fakePeopleModule{listed: personidentity.EpisodePeople{EpisodeID: 81, People: []personidentity.PersonView{person}}, ids: []uint{81, 82}}
			search := &fakeSearchModule{result: contentsearch.Result{Coverage: contentsearch.Coverage{Complete: true, Semantic: "ready", Comparison: "refined"}, Hits: []contentsearch.Hit{
				{EpisodeID: 81, PersonID: uintPtr(9), SourceKind: "transcript", SourceVersion: "v1", Text: "培训。", AttributionStatus: "confirmed"},
				{EpisodeID: 82, PersonID: uintPtr(9), SourceKind: "transcript", SourceVersion: "v1", Text: "辅导。", AttributionStatus: "confirmed"},
			}}}
			private := "先培训 [库内 S1]，后来更重视辅导 [库内 S2]。"
			queue := []fakeExecution{{deltas: []string{private}, block: !sufficient}}
			if !sufficient {
				queue = append(queue, fakeExecution{result: json.RawMessage(`{"resources":[],"conflicts":[],"limitations":[]}`)}, fakeExecution{deltas: []string{"资料暂时不足，只能核实培训 [库内 S1]。"}})
			}
			rt := &simultaneousComparisonRuntime{fakeRuntime: newFakeRuntime(queue...), t: t, draft: make(chan struct{}), check: make(chan struct{})}
			rt.coverageAnswer = &sufficient
			service, err := NewService(&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: "培训。", PrivateNotes: "用户私密内容"}}, rt, t.TempDir(), WithLibrary(people, search))
			require.NoError(t, err)
			stream, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, TargetPersonID: 9, ProfileID: "balanced", Question: "两期分别怎么讲培训？"})
			require.NoError(t, err)
			var answer strings.Builder
			for e := range stream {
				require.NotEqual(t, EventTypeError, e.Type, e.Message)
				if e.Type == EventTypeAnswerDelta {
					answer.WriteString(e.Message)
				}
			}
			req := rt.Requests()
			require.GreaterOrEqual(t, len(req), 2)
			if len(req[0].OutputSchema) > 0 {
				req[0], req[1] = req[1], req[0]
			}
			require.Empty(t, req[0].ToolRestriction.Allowed)
			require.NotContains(t, req[0].Prompt, "用户私密内容")
			require.Contains(t, req[0].Prompt, comparisonAnswerOpening)
			require.NotContains(t, req[0].Prompt, "再总结变化或相同之处")
			require.Contains(t, req[0].Prompt, "优先引用直接回答")
			require.NotContains(t, req[0].Prompt, "用一句话说明")
			require.Contains(t, req[0].Prompt, "分别引用")
			for _, call := range req[:2] {
				require.NotContains(t, call.Prompt, "上下文前（非目标人物证据）：无")
				require.Contains(t, call.Prompt, "培训。")
				require.Contains(t, call.Prompt, "辅导。")
			}
			require.Contains(t, string(req[1].OutputSchema), "sufficient")
			if sufficient {
				require.Len(t, req, 2)
				require.Contains(t, answer.String(), private)
				require.Empty(t, rt.CancelledExecutions())
			} else {
				require.Len(t, req, 4)
				require.NotContains(t, answer.String(), private)
				require.Len(t, rt.CancelledExecutions(), 1)
				require.Equal(t, []codexruntime.ToolCapability{codexruntime.ToolWebSearch}, req[2].ToolRestriction.Allowed)
			}
		})
	}
}

func TestComparisonMissingCitationCannotClaimCompleteCoverage(t *testing.T) {
	for _, tc := range []struct {
		name, other, answer string
		partial             bool
	}{
		{"one", "后来重视辅导。", "原先重视培训 [库内 S1]。", true},
		{"repost", "原先重视培训。", "原先重视培训 [库内 S1]。原先重视培训 [库内 S2]。", true},
		{"withheld", "我不赞成无限制加班。", "原先重视培训 [库内 S1]。我赞成无限制加班 [库内 S2]。", true},
		{"both", "后来重视辅导。", "原先重视培训 [库内 S1]。后来重视辅导 [库内 S2]。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			person := personidentity.PersonView{ID: 9, DisplayName: "张三", Status: "confirmed", ConfirmedSpeech: 2}
			people := &fakePeopleModule{listed: personidentity.EpisodePeople{EpisodeID: 81, People: []personidentity.PersonView{person}}, ids: []uint{81, 82}}
			search := &fakeSearchModule{result: contentsearch.Result{Coverage: contentsearch.Coverage{Complete: true, Semantic: "ready", Comparison: "refined"}, Hits: []contentsearch.Hit{
				{EpisodeID: 81, PersonID: uintPtr(9), SourceKind: "transcript", SourceVersion: "v1", Text: "原先重视培训。", AttributionStatus: "confirmed"},
				{EpisodeID: 82, PersonID: uintPtr(9), SourceKind: "transcript", SourceVersion: "v1", Text: tc.other, AttributionStatus: "confirmed"},
			}}}
			rt := newFakeRuntime(fakeExecution{deltas: []string{tc.answer}})
			sufficient := true
			rt.coverageAnswer = &sufficient
			service, err := NewService(&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: "培训。"}}, rt, t.TempDir(), WithLibrary(people, search))
			require.NoError(t, err)
			stream, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, TargetPersonID: 9, ProfileID: "balanced", Question: "两期分别怎么讲培训？"})
			require.NoError(t, err)
			var answer strings.Builder
			for e := range stream {
				require.NotEqual(t, EventTypeError, e.Type, e.Message)
				if e.Type == EventTypeAnswerDelta {
					answer.WriteString(e.Message)
				}
			}
			require.Len(t, rt.Requests(), 2)
			require.Contains(t, answer.String(), "原先重视培训 [库内 S1]")
			require.Equal(t, tc.partial, strings.Contains(answer.String(), "不足以完整比较"))
			require.Equal(t, !tc.partial, strings.Contains(answer.String(), "库内证据已覆盖问题"))
		})
	}
}

func TestRefinedComparisonKeepsEvidenceAndNearestSentences(t *testing.T) {
	far := strings.Repeat("远处讨论。", 40)
	near := strings.Repeat("邻近语境。", 16)
	speech := strings.Repeat("完整本人原文。", 48)
	req := QuestionRequest{ProfileID: "balanced"}
	library := contentsearch.Result{Coverage: contentsearch.Coverage{Comparison: "refined", Complete: true}, Hits: []contentsearch.Hit{
		{EpisodeID: 12, EpisodeTitle: "同一集标题", PublishedAt: "2025-01-02", Text: speech, ContextBefore: far + near, ContextAfter: near + far},
		{EpisodeID: 12, EpisodeTitle: "同一集标题", PublishedAt: "2025-01-02", Text: "第二条"},
	}}
	got := answerEvidence(req, library)
	require.NotContains(t, got, far)
	require.Contains(t, got, speech)
	require.Contains(t, got, "[S2] 单集 12，2025-01-02")
	require.Equal(t, 1, strings.Count(got, "同一集标题"))
	require.Contains(t, got, "上下文前（非目标人物证据）：…"+strings.Repeat("邻近语境。", 12))
	require.Contains(t, got, "上下文后（非目标人物证据）："+strings.Repeat("邻近语境。", 12))
	req.Selection = "这里"
	require.Equal(t, formatLibraryEvidence(library.Hits), answerEvidence(req, library))
}
