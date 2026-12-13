package episodecopilot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/personidentity"
)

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
			rt := newFakeRuntime(queue...)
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
			require.Empty(t, req[0].ToolRestriction.Allowed)
			require.NotContains(t, req[0].Prompt, "用户私密内容")
			require.Contains(t, req[0].Prompt, comparisonAnswerOpening)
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
