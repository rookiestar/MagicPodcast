package episodecopilot

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"magicpodcast/internal/airouting"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/personidentity"

	"github.com/stretchr/testify/require"
)

func TestServicePersonaAskUsesLibraryFirstAndKeepsNoAtPath(t *testing.T) {
	people := &fakePeopleModule{
		listed: personidentity.EpisodePeople{
			EpisodeID:     81,
			SourceVersion: "v1",
			IndexReady:    true,
			People: []personidentity.PersonView{{ConfirmedSpeech: 1,
				ID: 9, DisplayName: "张三", Role: personidentity.RoleHost,
				Status: personidentity.StatusConfirmed, IdentityNote: "技术漫谈主播",
			}},
		},
		ids: []uint{81, 82},
	}
	search := &fakeSearchModule{
		result: contentsearch.Result{
			Hits: []contentsearch.Hit{{
				EpisodeID: 81, SourceKind: "transcript", SourceVersion: "v1",
				FragmentOrder: 3, Text: "我不赞成无限制加班，长期靠加班堆产出会把团队拖垮。",
				AttributionStatus: "confirmed", PersonID: uintPtr(9),
				PublishedAt: "2025-03-12",
			}},
			Coverage: contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageComplete},
		},
	}
	loader := &fakeContextLoader{
		context: EpisodeContext{
			EpisodeID:    81,
			EpisodeTitle: "加班",
			PodcastTitle: "技术漫谈",
			ShowNotes:    "主播张三",
			Transcript:   "我不赞成无限制加班，长期靠加班堆产出会把团队拖垮。",
			PrivateNotes: "不要发送到网页搜索",
		},
	}
	runtime := newFakeRuntime(
		fakeExecution{
			deltas: []string{"我不赞成无限制加班 [库内 S1]。"},
			result: json.RawMessage(`{"text":"我不赞成无限制加班"}`),
		},
	)
	service, err := NewService(
		loader,
		runtime,
		t.TempDir(),
		WithLibrary(people, search),
	)
	require.NoError(t, err)

	events, err := service.Ask(context.Background(), QuestionRequest{
		EpisodeID:          81,
		Question:           "他对加班怎么看？",
		TargetPersonID:     9,
		IncludePrivateNote: true,
	})
	require.NoError(t, err)
	var answer strings.Builder
	var composeStates []string
	for event := range events {
		if event.Type == EventTypeAnswerDelta {
			answer.WriteString(event.Message)
		}
		if event.Type == EventTypeStatus && event.Stage == StageComposeAnswer && event.Activity != nil && event.Activity.Category == activityCategoryStage {
			composeStates = append(composeStates, event.Activity.State)
		}
		require.NotEqual(t, EventTypeError, event.Type)
	}
	require.Empty(t, composeStates, "a coverage call that writes no answer is not the composition stage")
	require.Len(t, runtime.Requests(), 2)
	require.Empty(t, runtime.Requests()[0].ToolRestriction.Allowed)
	require.NotContains(t, runtime.Requests()[0].Prompt, "不要发送到网页搜索")
	require.Contains(t, answer.String(), personaDisclaimer)
	require.Contains(t, answer.String(), "不赞成无限制加班")
	require.NotNil(t, search.last.Filter.PersonID)
	require.Equal(t, uint(9), *search.last.Filter.PersonID)
	require.Equal(t, []uint{81, 82}, search.last.Scope.EpisodeIDs, "inspect library history even when the current episode has a topic hit")
	t.Run("routed direct evidence skips web and drafting", func(t *testing.T) {
		var stages []string
		task := airouting.Task{ID: "turn", Authorized: func() bool { return true }, Available: func(codexruntime.Selection) bool { return true }, Dispatch: func(ctx context.Context, step airouting.Step) (o airouting.Outcome, e error) {
			stages = append(stages, step.ID)
			if !step.Persona || !step.Input.Selection.Fast {
				t.Error("lost persona or fast selection")
			}
			o.Data = []byte(`{"sufficient":true,"gaps":[],"paragraphs":[{"answer":"我不赞成无限制加班。","source":1,"quote":"我不赞成无限制加班"}]}`)
			return o, nil
		}}
		events, e := service.Ask(airouting.WithTask(context.Background(), task), QuestionRequest{EpisodeID: 81, TargetPersonID: 9, Question: "他对加班怎么看？", Fast: true})
		require.NoError(t, e)
		var body strings.Builder
		for ev := range events {
			require.NotEqual(t, EventTypeError, ev.Type)
			if ev.Type == EventTypeAnswerDelta {
				body.WriteString(ev.Message)
			}
		}
		require.Equal(t, []string{"turn/coverage"}, stages)
		require.Contains(t, body.String(), "[库内 S1]")
	})
	t.Run("answers simple questions in the coverage call", func(t *testing.T) {
		rt := newFakeRuntime()
		rt.coverageResult = json.RawMessage(`{"sufficient":true,"gaps":[],"paragraphs":[{"answer":"我不赞成无限制加班。","source":1,"quote":"我不赞成无限制加班"}]}`)
		service, err := NewService(loader, rt, t.TempDir(), WithLibrary(people, search))
		require.NoError(t, err)
		events, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, Question: "他对加班怎么看？", TargetPersonID: 9})
		require.NoError(t, err)
		var body strings.Builder
		complete := false
		sawEvidence := false
		var composeStart, composeDone *StreamEvent
		var firstDeltaBeforeCompose bool
		for ev := range events {
			require.NotEqual(t, EventTypeError, ev.Type)
			if ev.Type == EventTypeEvidence {
				sawEvidence = true
			}
			if ev.Type == EventTypeStatus && ev.Stage == StageComposeAnswer && composeStart == nil {
				cp := ev
				composeStart = &cp
				if firstDeltaBeforeCompose {
					t.Errorf("compose status arrived after the answer text started")
				}
			} else if ev.Type == EventTypeStatus && ev.Stage == StageComposeAnswer && composeStart != nil && composeDone == nil {
				cp := ev
				composeDone = &cp
			}
			if ev.Type == EventTypeAnswerDelta {
				if composeStart == nil {
					firstDeltaBeforeCompose = true
				}
				body.WriteString(ev.Message)
			}
			if ev.Type == EventTypeComplete {
				complete = true
			}
		}
		require.True(t, complete)
		require.True(t, sawEvidence, "evidence must be published before composition")
		require.NotNil(t, composeStart, "the silent composition call must be announced to the reader")
		require.Contains(t, composeStart.Message, "组织回答")
		require.NotNil(t, composeDone, "the composition stage must close before the answer writes")
		require.Len(t, rt.Requests(), 1)
		require.Contains(t, body.String(), "我不赞成无限制加班。 [库内 S1]")
		require.Contains(t, body.String(), "## 库内来源")
	})

}

func TestServicePersonaOffTopicNameHitStillSearchesWeb(t *testing.T) {
	people := &fakePeopleModule{
		listed: personidentity.EpisodePeople{
			EpisodeID:     83,
			SourceVersion: "v1",
			IndexReady:    true,
			People: []personidentity.PersonView{{ConfirmedSpeech: 1,
				ID: 5, DisplayName: "赵六", Aliases: []string{"六哥"},
				Status: personidentity.StatusConfirmed, Role: personidentity.RoleHost,
			}},
		},
		ids: []uint{83},
	}
	search := &fakeSearchModule{
		result: contentsearch.Result{
			Hits: []contentsearch.Hit{{
				EpisodeID: 83, SourceKind: "transcript", SourceVersion: "v1",
				FragmentOrder: 1, Text: "我是赵六。报道伦理的底线是核对原话。",
				AttributionStatus: "confirmed", PersonID: uintPtr(5),
				PublishedAt: "2025-09-01",
			}},
			Coverage: contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageComplete},
		},
	}
	loader := &fakeContextLoader{
		context: EpisodeContext{
			EpisodeID: 83, EpisodeTitle: "伦理", PodcastTitle: "媒体观察",
			ShowNotes: "主播赵六只谈报道伦理", Transcript: "我是赵六。报道伦理的底线是核对原话。",
			PrivateNotes: "私有备注不得外发",
		},
	}
	runtime := newFakeRuntime(
		fakeExecution{result: json.RawMessage(`{"resources":[],"conflicts":["未经核实的毛利是七成"],"limitations":["未经核实的成本是八百元"]}`)},
		fakeExecution{deltas: []string{"无法判断赵六对量子计算商业化的看法。[库内 S1]"}},
	)
	service, err := NewService(loader, runtime, t.TempDir(), WithLibrary(people, search))
	require.NoError(t, err)
	events, err := service.Ask(context.Background(), QuestionRequest{
		EpisodeID: 83, Question: "赵六对量子计算的商业化怎么看？", TargetPersonID: 5,
	})
	require.NoError(t, err)
	var answer strings.Builder
	for event := range events {
		if event.Type == EventTypeAnswerDelta {
			answer.WriteString(event.Message)
		}
	}
	require.Len(t, runtime.Requests(), 2)
	require.Equal(t, []codexruntime.ToolCapability{codexruntime.ToolWebSearch}, runtime.Requests()[0].ToolRestriction.Allowed)
	require.NotContains(t, runtime.Requests()[0].Prompt, "私有备注不得外发")
	for _, detail := range []string{"毛利是七成", "成本是八百元"} {
		require.NotContains(t, runtime.Requests()[1].Prompt, detail)
		require.NotContains(t, answer.String(), detail)
	}
	require.Contains(t, answer.String(), personaLibraryGap)
}

func TestServiceRejectsPendingAndForeignTargetsAndKeepsNoAtBehavior(t *testing.T) {
	people := &fakePeopleModule{
		listed: personidentity.EpisodePeople{
			EpisodeID:  82,
			IndexReady: true,
			People: []personidentity.PersonView{{ConfirmedSpeech: 1,
				ID: 4, DisplayName: "匿名工程师", Status: personidentity.StatusPending,
			}},
		},
	}
	loader := &fakeContextLoader{
		context: EpisodeContext{
			EpisodeID: 82, EpisodeTitle: "匿名", PodcastTitle: "技术漫谈",
			ShowNotes: "嘉宾匿名", Transcript: "Speaker 1 说话。",
		},
	}
	runtime := newFakeRuntime()
	service, err := NewService(loader, runtime, t.TempDir(), WithLibrary(people, &fakeSearchModule{}))
	require.NoError(t, err)
	_, err = service.Ask(context.Background(), QuestionRequest{
		EpisodeID: 82, Question: "降本方案？", TargetPersonID: 4,
	})
	require.ErrorIs(t, err, ErrPersonPending)

	_, err = service.Ask(context.Background(), QuestionRequest{
		EpisodeID: 82, Question: "降本方案？", TargetPersonID: 99,
	})
	require.ErrorIs(t, err, ErrTargetPersonInvalid)

	runtime = newFakeRuntime(
		fakeExecution{result: json.RawMessage(`{"resources":[],"conflicts":[],"limitations":[]}`)},
		fakeExecution{deltas: []string{"普通问答 [Show Notes L1-L1]。"}},
	)
	service, err = NewService(loader, runtime, t.TempDir(), WithLibrary(people, &fakeSearchModule{}))
	require.NoError(t, err)
	events, err := service.Ask(context.Background(), QuestionRequest{
		EpisodeID: 82, Question: "这期在讲什么？",
	})
	require.NoError(t, err)
	for range events {
	}
	require.Len(t, runtime.Requests(), 2)
}

func TestServicePersonaGapCallsBoundedWebSearchWithoutPrivateNotes(t *testing.T) {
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
	search := &fakeSearchModule{
		result: contentsearch.Result{
			Coverage: contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageMiss},
		},
	}
	loader := &fakeContextLoader{
		context: EpisodeContext{
			EpisodeID: 83, EpisodeTitle: "伦理", PodcastTitle: "媒体观察",
			ShowNotes: "主播赵六只谈报道伦理", Transcript: "报道伦理的底线是核对原话。",
			PrivateNotes: "私有备注不得外发",
		},
	}
	runtime := newFakeRuntime(
		fakeExecution{result: json.RawMessage(`{"resources":[],"conflicts":[],"limitations":["没有本人原文"]}`)},
		fakeExecution{deltas: []string{"无法判断 [逐字稿 L1-L1]。"}},
	)
	service, err := NewService(loader, runtime, t.TempDir(), WithClock(func() time.Time {
		return time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	}), WithLibrary(people, search))
	require.NoError(t, err)
	events, err := service.Ask(context.Background(), QuestionRequest{
		EpisodeID: 83, Question: "赵六对量子计算怎么看？", TargetPersonID: 5,
		IncludePrivateNote: true,
	})
	require.NoError(t, err)
	var answer strings.Builder
	for event := range events {
		if event.Type == EventTypeAnswerDelta {
			answer.WriteString(event.Message)
		}
	}
	require.Len(t, runtime.Requests(), 2)
	require.Equal(t, []codexruntime.ToolCapability{codexruntime.ToolWebSearch}, runtime.Requests()[0].ToolRestriction.Allowed)
	require.NotContains(t, runtime.Requests()[0].Prompt, "私有备注不得外发")
	require.Empty(t, runtime.Requests()[1].ToolRestriction.Allowed)
	require.Contains(t, answer.String(), personaDisclaimer)
}

func uintPtr(id uint) *uint { return &id }

type fakePeopleModule struct {
	mu     sync.RWMutex
	listed personidentity.EpisodePeople
	ids    []uint
	// appearanceBroken simulates revocation, exclusion or access narrowing of
	// the target person's own appearance while the answer is in flight.
	appearanceBroken bool
}

func (f *fakePeopleModule) snapshot() personidentity.EpisodePeople {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.listed
}
func (f *fakePeopleModule) Prepare(context.Context, personidentity.EpisodeSources) (personidentity.EpisodePeople, error) {
	return f.snapshot(), nil
}
func (f *fakePeopleModule) ListEpisodePeople(context.Context, uint) (personidentity.EpisodePeople, error) {
	return f.snapshot(), nil
}
func (f *fakePeopleModule) CorrectName(context.Context, uint, personidentity.NameCorrection) (personidentity.EpisodePeople, error) {
	return f.snapshot(), nil
}
func (f *fakePeopleModule) CorrectAttribution(context.Context, uint, personidentity.AttributionCorrection) (personidentity.EpisodePeople, error) {
	return f.snapshot(), nil
}
func (f *fakePeopleModule) ReliableSpeech(context.Context, uint, uint) ([]personidentity.AttributionFact, error) {
	return nil, nil
}
func (f *fakePeopleModule) CurrentFacts(context.Context, uint) ([]personidentity.AttributionFact, error) {
	return nil, nil
}
func (f *fakePeopleModule) AccessiblePersonEpisodes(context.Context, uint) ([]uint, error) {
	if len(f.ids) == 0 {
		return []uint{f.snapshot().EpisodeID}, nil
	}
	return f.ids, nil
}

func (f *fakePeopleModule) PersonAppearanceCurrent(context.Context, uint, []uint) (bool, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return !f.appearanceBroken, nil
}

type fakeSearchModule struct {
	result   contentsearch.Result
	err      error
	last     contentsearch.Request
	onSearch func()
	mu       sync.Mutex
	// fragmentBroken flips when a test injects a real attribution change
	// (text moved, version replaced); drafts and renames leave it unset.
	fragmentBroken bool
}

func (f *fakeSearchModule) Search(_ context.Context, request contentsearch.Request) (contentsearch.Result, error) {
	f.last = request
	if f.onSearch != nil {
		onSearch := f.onSearch
		f.onSearch = nil
		onSearch()
	}
	if f.err != nil {
		return contentsearch.Result{}, f.err
	}
	return f.result, nil
}

// EvidenceCurrent mirrors the authoritative-store check: the delivered
// snapshot is the record of record unless a test marks a real change. Like
// the real SQL, it counts each stored fragment once, so a caller that passes
// the same fragment twice is held to the same distinct count.
func (f *fakeSearchModule) EvidenceCurrent(_ context.Context, _ uint, hits []contentsearch.Hit) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fragmentBroken {
		return false, nil
	}
	type fragment struct {
		episode       uint
		kind, version string
		order         int
	}
	stored := map[fragment]bool{}
	for _, hit := range f.result.Hits {
		stored[fragment{hit.EpisodeID, hit.SourceKind, hit.SourceVersion, hit.FragmentOrder}] = true
	}
	matched := map[fragment]bool{}
	for _, hit := range hits {
		key := fragment{hit.EpisodeID, hit.SourceKind, hit.SourceVersion, hit.FragmentOrder}
		if stored[key] {
			matched[key] = true
		}
	}
	return len(matched) == len(hits), nil
}

func (f *fakeSearchModule) ReplaceEpisode(context.Context, contentsearch.EpisodeDocument) error {
	return nil
}
func (f *fakeSearchModule) RemoveEpisode(context.Context, uint) error { return nil }

func TestPersonaTopicOverlapDoesNotOverrideCoverageAssessment(t *testing.T) {
	p := personidentity.PersonView{ConfirmedSpeech: 1, ID: 9, DisplayName: "张三", Status: "confirmed"}
	people := &fakePeopleModule{listed: personidentity.EpisodePeople{EpisodeID: 81, People: []personidentity.PersonView{p}}, ids: []uint{81}}
	search := &fakeSearchModule{result: contentsearch.Result{Hits: []contentsearch.Hit{{EpisodeID: 81, PersonID: uintPtr(9), Text: "反对无限制加班。", AttributionStatus: "confirmed", SourceKind: "transcript", SourceVersion: "v1", FragmentOrder: 1}}, Coverage: contentsearch.Coverage{Complete: true}}}
	rt := newFakeRuntime(fakeExecution{result: json.RawMessage(`{"resources":[],"conflicts":[],"limitations":[]}`)}, fakeExecution{deltas: []string{"我反对无限制加班 [库内 S1]；期权方面无法判断。"}})
	sufficient := false
	rt.coverageAnswer = &sufficient
	service, err := NewService(&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: "反对无限制加班。"}}, rt, t.TempDir(), WithLibrary(people, search))
	require.NoError(t, err)
	stream, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, TargetPersonID: 9, Question: "你对加班以及员工期权回购怎么看？"})
	require.NoError(t, err)
	// The coverage call may compose the answer, so it starts the composition
	// stage. When it finds a gap the run returns to research; the page resets
	// the composition stage to pending when the earlier stage starts.
	var stages []string
	for event := range stream {
		require.NotEqual(t, EventTypeError, event.Type, event.Message)
		if event.Type == EventTypeStatus && event.Activity != nil && event.Activity.Category == activityCategoryStage &&
			(event.Stage == StageComposeAnswer || event.Stage == StageResearchRuntime) {
			stages = append(stages, event.Stage+":"+event.Activity.State)
		}
	}
	require.GreaterOrEqual(t, len(stages), 3)
	require.Equal(t, []string{StageComposeAnswer + ":started", StageComposeAnswer + ":updated", StageResearchRuntime + ":started"}, stages[:3])
	require.NotContains(t, stages, StageComposeAnswer+":completed", "no prepared answer was written")
	requests := rt.Requests()
	require.Len(t, requests, 3)
	require.Contains(t, string(requests[0].OutputSchema), "sufficient")
	require.Equal(t, []codexruntime.ToolCapability{codexruntime.ToolWebSearch}, requests[1].ToolRestriction.Allowed)
	require.Contains(t, string(requests[1].OutputSchema), "original_read")
}

// Exercise changes after the question has captured its effective attribution view.
type changingPeopleRuntime struct {
	codexruntime.Runtime
	change func()
}

func (r *changingPeopleRuntime) CreateExecution(ctx context.Context, request codexruntime.ExecutionRequest) (codexruntime.ExecutionSnapshot, error) {
	if r.change != nil {
		change := r.change
		r.change = nil
		change()
	}
	return r.Runtime.CreateExecution(ctx, request)
}
func TestPersonaAnswerRejectsChangedFactsButNotSavedDrafts(t *testing.T) {
	for _, changeFacts := range []bool{false, true} {
		name := "draft_only"
		if changeFacts {
			name = "applied_facts"
		}
		t.Run(name, func(t *testing.T) {
			people := &fakePeopleModule{listed: personidentity.EpisodePeople{EpisodeID: 81, SourceVersion: "v1", People: []personidentity.PersonView{{ID: 9, DisplayName: "张三", Status: personidentity.StatusConfirmed, ConfirmedSpeech: 1}}}, ids: []uint{81}}
			search := &fakeSearchModule{result: contentsearch.Result{Hits: []contentsearch.Hit{{EpisodeID: 81, SourceKind: "transcript", SourceVersion: "v1", FragmentOrder: 1, Text: "我不赞成无限制加班。", AttributionStatus: "confirmed", PersonID: uintPtr(9)}}, Coverage: contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageComplete}}}
			runtime := &changingPeopleRuntime{Runtime: newFakeRuntime(fakeExecution{deltas: []string{"我不赞成无限制加班 [库内 S1]。"}, result: json.RawMessage(`{"text":"不赞成无限制加班"}`)}), change: func() {
				people.mu.Lock()
				people.listed.Revision++
				people.mu.Unlock()
				if changeFacts {
					// An applied correction changes the authoritative fragment
					// view; the evidence the answer still cites is no longer there.
					search.mu.Lock()
					search.fragmentBroken = true
					search.mu.Unlock()
				}
			}}
			service, err := NewService(&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: "我不赞成无限制加班。"}}, runtime, t.TempDir(), WithLibrary(people, search))
			require.NoError(t, err)
			events, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, TargetPersonID: 9, Question: "对加班怎么看？"})
			require.NoError(t, err)
			completed, changed := false, false
			for event := range events {
				if event.Type == EventTypeComplete {
					completed = true
				}
				if event.Type == EventTypeError {
					require.Equal(t, "person_attribution_changed", event.Code)
					changed = true
				}
			}
			require.Equal(t, changeFacts, changed)
			require.Equal(t, !changeFacts, completed)
		})
	}
}

func TestPersonaAnswerSurvivesTargetRenameDuringLibrarySearch(t *testing.T) {
	people := &fakePeopleModule{
		listed: personidentity.EpisodePeople{
			EpisodeID:     81,
			SourceVersion: "v1",
			People: []personidentity.PersonView{{
				ID: 9, DisplayName: "张三", Status: personidentity.StatusConfirmed, ConfirmedSpeech: 1,
			}},
		},
		ids: []uint{81},
	}
	search := &fakeSearchModule{
		result: contentsearch.Result{
			Hits: []contentsearch.Hit{{
				EpisodeID: 81, SourceKind: contentsearch.SourceTranscript, SourceVersion: "v1", FragmentOrder: 1,
				Text: "一条未覆盖问题的旧发言", AttributionStatus: personidentity.StatusConfirmed, PersonID: uintPtr(9),
			}},
			Coverage: contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageComplete},
		},
	}
	search.onSearch = func() {
		people.mu.Lock()
		people.listed.People = append([]personidentity.PersonView(nil), people.listed.People...)
		people.listed.People[0].DisplayName = "已纠正姓名"
		people.mu.Unlock()
	}
	runtime := newFakeRuntime(
		fakeExecution{result: json.RawMessage(`{"resources":[],"conflicts":[],"limitations":[]}`)},
		fakeExecution{deltas: []string{"回答 [库内 S1]"}, result: json.RawMessage(`{"text":"回答"}`)},
	)
	service, err := NewService(
		&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: "一条发言。"}},
		runtime,
		t.TempDir(),
		WithLibrary(people, search),
	)
	require.NoError(t, err)
	stream, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, TargetPersonID: 9, Question: "加班怎么看？"})
	require.NoError(t, err)
	changed := false
	completed := false
	for event := range stream {
		if event.Type == EventTypeError {
			changed = true
		}
		if event.Type == EventTypeComplete {
			completed = true
		}
	}
	// A display-name correction does not change who said what: the answer is
	// unaffected and completes normally.
	require.False(t, changed)
	require.True(t, completed)
}

func TestPersonaAnswerInterruptsWhenSpeechMovesAwayDuringSearch(t *testing.T) {
	people := &fakePeopleModule{
		listed: personidentity.EpisodePeople{
			EpisodeID:     81,
			SourceVersion: "v1",
			People: []personidentity.PersonView{{
				ID: 9, DisplayName: "张三", Status: personidentity.StatusConfirmed, ConfirmedSpeech: 1,
			}},
		},
		ids: []uint{81},
	}
	hit := contentsearch.Hit{
		EpisodeID: 81, SourceKind: contentsearch.SourceTranscript, SourceVersion: "v1", FragmentOrder: 1,
		Text: "一条未覆盖问题的旧发言", AttributionStatus: personidentity.StatusConfirmed, PersonID: uintPtr(9),
	}
	search := &fakeSearchModule{
		result: contentsearch.Result{
			Hits:     []contentsearch.Hit{hit},
			Coverage: contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageComplete},
		},
	}
	// The attribution itself moves to someone else while the search runs.
	search.onSearch = func() {
		search.mu.Lock()
		search.fragmentBroken = true
		search.mu.Unlock()
	}
	runtime := newFakeRuntime(
		fakeExecution{result: json.RawMessage(`{"resources":[],"conflicts":[],"limitations":[]}`)},
		fakeExecution{deltas: []string{"回答 [库内 S1]"}, result: json.RawMessage(`{"text":"回答"}`)},
	)
	service, err := NewService(
		&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: "一条发言。"}},
		runtime,
		t.TempDir(),
		WithLibrary(people, search),
	)
	require.NoError(t, err)
	stream, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, TargetPersonID: 9, Question: "加班怎么看？"})
	require.NoError(t, err)
	changed := false
	completed := false
	for event := range stream {
		if event.Type == EventTypeError {
			require.Equal(t, "person_attribution_changed", event.Code)
			changed = true
		}
		if event.Type == EventTypeComplete {
			completed = true
		}
	}
	require.True(t, changed)
	require.False(t, completed)
}

func TestPersonaAnswerInterruptsWhenTargetAppearanceRevoked(t *testing.T) {
	people := &fakePeopleModule{
		listed: personidentity.EpisodePeople{
			EpisodeID:     81,
			SourceVersion: "v1",
			People: []personidentity.PersonView{{
				ID: 9, DisplayName: "张三", Status: personidentity.StatusConfirmed, ConfirmedSpeech: 1,
			}},
		},
		ids: []uint{81},
	}
	search := &fakeSearchModule{
		result: contentsearch.Result{
			Hits: []contentsearch.Hit{{
				EpisodeID: 81, SourceKind: contentsearch.SourceTranscript, SourceVersion: "v1", FragmentOrder: 1,
				Text: "一条未覆盖问题的旧发言", AttributionStatus: personidentity.StatusConfirmed, PersonID: uintPtr(9),
			}},
			Coverage: contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageComplete},
		},
	}
	runtime := newFakeRuntime(
		fakeExecution{result: json.RawMessage(`{"resources":[],"conflicts":[],"limitations":[]}`)},
		// The answer execution stays blocked so the silent-period ticker is
		// what must catch the revocation.
		fakeExecution{block: true},
	)
	service, err := NewService(
		&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: "一条发言。"}},
		runtime,
		t.TempDir(),
		WithLibrary(people, search),
	)
	require.NoError(t, err)
	stream, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, TargetPersonID: 9, Question: "加班怎么看？"})
	require.NoError(t, err)
	// Revoke the target person's own appearance once the answer starts.
	go func() {
		time.Sleep(100 * time.Millisecond)
		people.mu.Lock()
		people.appearanceBroken = true
		people.mu.Unlock()
	}()
	changed := false
	completed := false
	for event := range stream {
		if event.Type == EventTypeError {
			require.Equal(t, "person_attribution_changed", event.Code)
			changed = true
		}
		if event.Type == EventTypeComplete {
			completed = true
		}
	}
	require.True(t, changed)
	require.False(t, completed)
}

func TestSilentGenerationRetractsVisibleEvidenceOnCorrection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pending := make(chan StreamEvent)
	events := make(chan StreamEvent)
	work, stopWork := context.WithCancel(ctx)
	defer stopWork()
	changed := make(chan struct{})
	go guardPersonaEvidence(ctx, stopWork, pending, events)
	pending <- StreamEvent{Type: EventTypeEvidence, verifyEvidence: func(context.Context) bool {
		select {
		case <-changed:
			return false
		default:
			return true
		}
	}}
	require.Equal(t, EventTypeEvidence, (<-events).Type)
	close(changed)
	select {
	case event := <-events:
		require.Equal(t, EventTypeError, event.Type)
		require.Equal(t, "person_attribution_changed", event.Code)
	case <-time.After(2 * time.Second):
		t.Fatal("no withdrawal while model is silent")
	}
	<-work.Done()
	close(pending)
	_, ok := <-events
	require.False(t, ok)
}

func TestPersonaAbstentionWithRelatedButInsufficientPassages(t *testing.T) {
	for _, test := range []struct {
		text string
		gap  bool
		want bool
	}{
		{"无法判断。", true, true},
		{"无法判断", false, false},
		{"无法判断。这是没有出处的个人承诺。", true, false},
		{"没有依据但我认为这一定是真的。", true, false},
	} {
		gate := &answerCitationGate{persona: true, libraryInsufficient: test.gap, hasEvidence: true, librarySources: 2}
		require.Empty(t, gate.Write(test.text))
		verified, ok := gate.Flush()
		require.Equal(t, test.want, ok)
		if test.want {
			require.Equal(t, personaCannotJudge+"。", verified)
		} else {
			require.Empty(t, verified)
		}
	}
}

func TestPersonaValidatesEveryRenderedSource(t *testing.T) {
	for _, tc := range []struct {
		chunks []string
		valid  bool
	}{
		{[]string{"背景。[库内 S1] ", "另一句。[库", "内 S2] 和 [E", "1]"}, true},
		{[]string{"背景。[库内 S1] 后文见 [库内 S3]"}, false},
		{[]string{"背景。[库内 S1] ", "后文见 [", "E", "2]"}, false},
		{[]string{"[库内 S1] 后文见 [E0]"}, false},
		{[]string{"[库内 S1] 后文见 [E01]"}, false},
		{[]string{"[库内 S1] 后文见 [库内 S23"}, false},
		{[]string{"[库内 S1] [English] 也是正文。"}, true},
	} {
		gate := answerCitationGate{persona: true, hasEvidence: true, librarySources: 2, externalSources: 1}
		var visible strings.Builder
		for _, chunk := range tc.chunks {
			visible.WriteString(gate.Write(chunk))
		}
		tail, ok := gate.Flush()
		require.Equal(t, tc.valid, ok, tc.chunks)
		if ok {
			require.Equal(t, strings.Join(tc.chunks, ""), visible.String()+tail)
		}
		for _, bad := range []string{"[库内 S3]", "[E2]", "[E0]", "[E01]", "[库内 S23"} {
			require.NotContains(t, visible.String(), bad)
		}
	}
}

func TestPreparedPersonaAnswerRequiresExactCurrentPersonEvidence(t *testing.T) {
	h := contentsearch.Hit{Text: "我不赞成无限制加班。", SourceKind: "transcript", SourceVersion: "v2", PersonID: uintPtr(9), AttributionStatus: "confirmed"}
	a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{{Answer: "我不赞成。", Quote: "无限制加班", Source: 1}}}
	require.NotEmpty(t, a.directAnswer(9, []contentsearch.Hit{h}))
	require.Empty(t, a.directAnswer(10, []contentsearch.Hit{h}))
	h.AttributionStatus = "draft"
	require.Empty(t, a.directAnswer(9, []contentsearch.Hit{h}))
	h.AttributionStatus = "confirmed"
	a.Paragraphs[0].Quote = "其他人的话"
	require.Empty(t, a.directAnswer(9, []contentsearch.Hit{h}))
	a.Paragraphs[0].Quote = "无限制加班"
	a.Paragraphs[0].Answer = "我不赞成 [库内 S10]"
	require.Empty(t, a.directAnswer(9, []contentsearch.Hit{h}))
}

func TestMergeComparisonHitsProtectsOriginalsAndAlternatesAdditionalSources(t *testing.T) {
	var initial []contentsearch.Hit
	for i := 0; i < 10; i++ {
		initial = append(initial, contentsearch.Hit{EpisodeID: 1, SourceVersion: "v1", FragmentOrder: i})
	}
	lhs := contentsearch.Hit{EpisodeID: 2, SourceVersion: "v1", FragmentOrder: 0}
	rhs := contentsearch.Hit{EpisodeID: 3, SourceVersion: "v1", FragmentOrder: 0}
	out := mergeComparisonHits(initial, comparisonPlan{Supported: []int{9, 9, -1, 11}, Missing: []contentsearch.ComparisonSide{{Episode: 2}, {Episode: 3}}}, [][]contentsearch.Hit{{initial[0], lhs}, {rhs, rhs}}, 10, 3)
	require.Equal(t, []contentsearch.Hit{initial[8], lhs, rhs, initial[0], initial[1], initial[2], initial[3], initial[4], initial[5], initial[6]}, out)
	require.Equal(t, initial[:3], mergeComparisonHits(initial, comparisonPlan{}, nil, 3, 3))
}

func TestCatalogCoverageRequiresExplicitVerdictAndTwoDifferentEpisodes(t *testing.T) {
	hits := []contentsearch.Hit{{EpisodeID: 4}, {EpisodeID: 4}, {EpisodeID: 7}}
	p := comparisonPlan{FullySupported: true, Missing: []contentsearch.ComparisonSide{}, Supported: []int{1, 2, 3}}
	require.True(t, p.coversComparison(hits))
	for _, numbers := range [][]int{nil, {1}, {1, 2}, {1, 4}, {-1, 3}} {
		p.Supported = numbers
		require.False(t, p.coversComparison(hits))
	}
	p.Supported = []int{1, 3}
	p.FullySupported = false
	require.False(t, p.coversComparison(hits))
	p.FullySupported = true
	p.Missing = nil
	require.False(t, p.coversComparison(hits))
	p.Missing = []contentsearch.ComparisonSide{{Episode: 7, Query: "缺失的一方"}}
	require.False(t, p.coversComparison(hits))
}

func TestVerifiedComparisonReusesOnlyAnUnqualifiedCompleteRequest(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		selection                 string
		notes, complete, reassess bool
	}{
		{name: "plain", complete: true},
		{name: "selection", selection: "培训", complete: true, reassess: true},
		{name: "authorized note", notes: true, complete: true, reassess: true},
		{name: "partial index", reassess: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			person := personidentity.PersonView{ID: 9, DisplayName: "张三", Status: "confirmed", ConfirmedSpeech: 2}
			people := &fakePeopleModule{listed: personidentity.EpisodePeople{EpisodeID: 81, People: []personidentity.PersonView{person}}, ids: []uint{81, 82}}
			search := &fakeSearchModule{result: contentsearch.Result{
				Hits: []contentsearch.Hit{
					{EpisodeID: 81, PersonID: uintPtr(9), SourceKind: "transcript", SourceVersion: "v1", Text: "先培训。", AttributionStatus: "confirmed"},
					{EpisodeID: 82, PersonID: uintPtr(9), SourceKind: "transcript", SourceVersion: "v1", Text: "后来辅导。", AttributionStatus: "confirmed"},
				}, Coverage: contentsearch.Coverage{Complete: tc.complete, Semantic: "ready", Comparison: "verified"},
			}}
			rt := newFakeRuntime(fakeExecution{deltas: []string{"先培训 [库内 S1]。后来辅导 [库内 S2]。"}})
			s, err := NewService(&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: "先培训。", PrivateNotes: "读者想法。"}}, rt, t.TempDir(), WithLibrary(people, search))
			require.NoError(t, err)
			request := QuestionRequest{EpisodeID: 81, TargetPersonID: 9, Question: "两期分别怎么讲培训？", Selection: tc.selection, IncludePrivateNote: tc.notes}
			if tc.selection != "" {
				request.SelectionSource = SelectionSourceTranscript
			}
			stream, err := s.Ask(context.Background(), request)
			require.NoError(t, err)
			for event := range stream {
				require.NotEqual(t, EventTypeError, event.Type, event.Message)
			}
			count := 0
			for _, r := range rt.Requests() {
				if strings.Contains(string(r.OutputSchema), `"sufficient"`) {
					count++
				}
			}
			if tc.reassess {
				require.Equal(t, 1, count)
			} else {
				require.Zero(t, count)
			}
		})
	}
}

func TestLibraryEvidenceSeparatesCitationFromEpisodeNumber(t *testing.T) {
	evidence := formatLibraryEvidence([]contentsearch.Hit{
		{EpisodeID: 987654, EpisodeTitle: "第42期 交接", FragmentOrder: 321, Text: "我负责交接。"},
		{EpisodeID: 123456, EpisodeTitle: "新计划", FragmentOrder: 33, Text: "我负责计划。"},
	})
	require.NotContains(t, evidence, "987654")
	require.NotContains(t, evidence, "123456")
	require.Contains(t, evidence, "第42期 交接")
	require.Contains(t, evidence, "[S1]")
	require.Contains(t, evidence, "[S2]")
	require.Contains(t, evidence, "片段 321")
	require.Contains(t, evidence, "不得推断期数")
}

func TestPersonaGapDistinguishesOffTopicFromMissingSources(t *testing.T) {
	const guidance = "主题与问题无关"
	hits := []contentsearch.Hit{{SourceKind: "transcript", Text: "只讨论如何核对原话。"}}
	prompt := func(h []contentsearch.Hit, sufficient bool) string {
		return buildPersonaAnswerPrompt(QuestionRequest{}, EpisodeContext{}, personidentity.PersonView{}, contentsearch.Result{Hits: h}, researchResult{}, sufficient)
	}
	require.Contains(t, prompt(hits, false), guidance)
	require.NotContains(t, prompt(nil, false), guidance)
	require.NotContains(t, prompt(hits, true), guidance)
}
