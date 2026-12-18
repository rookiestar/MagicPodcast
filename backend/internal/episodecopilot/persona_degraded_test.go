package episodecopilot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/personidentity"

	"github.com/stretchr/testify/require"
)

// personaDegradedRun asks a persona question against a library that returned
// no hits with the given coverage and returns the answer prompt, the answer
// text and the library-search activity messages.
func personaDegradedRun(t *testing.T, coverage contentsearch.Coverage, research ...fakeExecution) (string, string, []string) {
	t.Helper()
	people := &fakePeopleModule{
		listed: personidentity.EpisodePeople{
			EpisodeID: 83, IndexReady: true, SourceVersion: "v1",
			People: []personidentity.PersonView{{ConfirmedSpeech: 1,
				ID: 5, DisplayName: "赵六", Status: personidentity.StatusConfirmed,
				Role: personidentity.RoleHost, IdentityNote: "媒体观察主播",
			}},
		},
		ids: []uint{83},
	}
	search := &fakeSearchModule{result: contentsearch.Result{Coverage: coverage}}
	loader := &fakeContextLoader{context: EpisodeContext{
		EpisodeID: 83, EpisodeTitle: "伦理", PodcastTitle: "媒体观察",
		ShowNotes: "主播赵六", Transcript: "报道伦理的底线是核对原话。",
	}}
	if len(research) == 0 {
		research = []fakeExecution{{result: json.RawMessage(`{"resources":[],"conflicts":[],"limitations":[]}`)}}
	}
	runtime := newFakeRuntime(append(research, fakeExecution{deltas: []string{"无法判断。"}})...)
	service, err := NewService(loader, runtime, t.TempDir(), WithClock(func() time.Time {
		return time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	}), WithLibrary(people, search))
	require.NoError(t, err)
	events, err := service.Ask(context.Background(), QuestionRequest{
		EpisodeID: 83, Question: "赵六怎么看报道里的匿名信源？", TargetPersonID: 5,
	})
	require.NoError(t, err)
	var answer strings.Builder
	var library []string
	for event := range events {
		if event.Type == EventTypeAnswerDelta {
			answer.WriteString(event.Message)
		}
		if event.Type == EventTypeStatus && event.Stage == StageLibrarySearch {
			library = append(library, event.Message)
		}
	}
	requests := runtime.Requests()
	require.NotEmpty(t, requests)
	return requests[len(requests)-1].Prompt, answer.String(), library
}

// #549 story 11 / #589 criterion 3: when semantic retrieval did not run and
// keywords found nothing, the reader must not be told the person never said
// it. Only a complete search with every channel available is a real miss.
func TestPersonaDegradedSearchIsNotReportedAsAMiss(t *testing.T) {
	for _, semantic := range []string{"unavailable", "not_ready", "partial"} {
		t.Run(semantic, func(t *testing.T) {
			prompt, answer, library := personaDegradedRun(t, contentsearch.Coverage{
				Complete: true, Reason: contentsearch.CoverageMiss, Semantic: semantic,
			})
			require.Contains(t, prompt, "只做了关键词检索", "the answer model must know the library search was degraded")
			require.Contains(t, prompt, "不能据此判断本人没有谈过")
			require.Contains(t, answer, "不能据此判断本人没有谈过")
			require.NotContains(t, strings.Join(library, "\n"), "未命中已确认发言。")
			require.Contains(t, strings.Join(library, "\n"), "语义检索本次未完整参与")
		})
	}
	t.Run("full search that found nothing stays a miss", func(t *testing.T) {
		prompt, answer, library := personaDegradedRun(t, contentsearch.Coverage{
			Complete: true, Reason: contentsearch.CoverageMiss, Semantic: "ready",
		})
		require.NotContains(t, prompt, "只做了关键词检索")
		require.Contains(t, answer, "- 没有命中已确认的库内发言。\n")
		require.Contains(t, library, "未命中已确认发言。")
	})
}

// The public-source section reports the public research outcome. A failed
// library search with successful research must list the verified sources the
// answer cites; failed research must say so instead of "found nothing".
func TestPersonaAppendixReportsThePublicResearchOutcome(t *testing.T) {
	library := contentsearch.Result{Coverage: contentsearch.Coverage{Reason: contentsearch.CoverageExecutionError}}
	found := researchResult{Resources: []researchResource{{
		Title: "本人专栏", URL: "https://example.com/column", AccessedAt: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC),
	}}}
	appendix := buildPersonaSourceAppendix(library, found, false, false)
	require.Contains(t, appendix, "库内检索执行失败")
	require.Contains(t, appendix, "[E1] [本人专栏](https://example.com/column)")
	require.NotContains(t, appendix, "公开搜索失败")

	appendix = buildPersonaSourceAppendix(contentsearch.Result{Coverage: contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageMiss}}, researchResult{}, false, true)
	require.Contains(t, appendix, "公开搜索失败或耗尽")
	require.NotContains(t, appendix, "未找到可核验的公开外部来源")
}

// End to end: a library failure plus successful research keeps the verified
// public source in the appendix; a research failure reports the failure.
func TestPersonaRunPassesTheResearchFailureToTheAppendix(t *testing.T) {
	_, answer, _ := personaDegradedRun(t,
		contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageMiss, Semantic: "ready"},
		fakeExecution{status: codexruntime.StatusFailed, errorCode: "runtime_unavailable"},
	)
	require.Contains(t, answer, "公开搜索失败或耗尽")
	require.NotContains(t, answer, "未找到可核验的公开外部来源")
}

// A sufficient library answer is unaffected by the degradation note.
func TestPersonaAnswerPromptNotesDegradationOnlyWhenTheLibraryFallsShort(t *testing.T) {
	library := contentsearch.Result{Coverage: contentsearch.Coverage{Complete: true, Semantic: "unavailable"}}
	person := personidentity.PersonView{DisplayName: "赵六"}
	short := buildPersonaAnswerPrompt(QuestionRequest{Question: "问题"}, EpisodeContext{}, person, library, researchResult{}, false)
	require.Contains(t, short, "只做了关键词检索")
	enough := buildPersonaAnswerPrompt(QuestionRequest{Question: "问题"}, EpisodeContext{}, person, library, researchResult{}, true)
	require.NotContains(t, enough, "只做了关键词检索")
}
