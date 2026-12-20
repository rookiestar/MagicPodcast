package episodecopilot

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/personidentity"
)

type draftFailureRuntime struct {
	*fakeRuntime
	starts atomic.Int32
}

func (r *draftFailureRuntime) CreateExecution(ctx context.Context, req codexruntime.ExecutionRequest) (codexruntime.ExecutionSnapshot, error) {
	if strings.Contains(req.Prompt, comparisonAnswerOpening) {
		r.starts.Add(1)
		return codexruntime.ExecutionSnapshot{}, &codexruntime.RuntimeError{Code: codexruntime.ErrorRuntimeUnavailable, SafeMessage: "private preflight", Retryable: true}
	}
	return r.fakeRuntime.CreateExecution(ctx, req)
}

func TestFailedDraftStartupNotRepeated(t *testing.T) {
	person := personidentity.PersonView{ID: 9, DisplayName: "张三", Status: "confirmed", ConfirmedSpeech: 2}
	people := &fakePeopleModule{listed: personidentity.EpisodePeople{EpisodeID: 81, People: []personidentity.PersonView{person}}, ids: []uint{81, 82}}
	a, b := confirmedUtterance("原先重视培训。"), confirmedUtterance("后来重视辅导。")
	a.EpisodeID, b.EpisodeID = 81, 82
	search := &fakeSearchModule{result: contentsearch.Result{Coverage: contentsearch.Coverage{Complete: true, Semantic: "ready", Comparison: "refined"}, Hits: []contentsearch.Hit{a, b}}}
	rt := &draftFailureRuntime{fakeRuntime: newFakeRuntime()}
	service, err := NewService(&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: "培训。"}}, rt, t.TempDir(), WithLibrary(people, search))
	require.NoError(t, err)
	stream, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, TargetPersonID: 9, ProfileID: "balanced", Question: "两期分别怎么讲培训？"})
	require.NoError(t, err)
	failed := false
	for e := range stream {
		require.NotContains(t, e.Message, "private preflight")
		if e.Type == EventTypeError {
			require.Equal(t, "runtime_unavailable", e.Code)
			failed = true
		}
	}
	require.True(t, failed)
	require.Equal(t, int32(1), rt.starts.Load())
}

func TestPartialProofIsNotACompleteAnswer(t *testing.T) {
	h := confirmedUtterance("我赞成错峰上班。")
	var proof pairedProof
	require.NoError(t, json.Unmarshal([]byte(`{"sides":[{"episode":8,"query":"工作","source":1,"quote":"我赞成错峰上班。"},{"episode":9,"query":"出行","source":0,"quote":""}],"complete":false,"answer":"单方：他赞成错峰上班。"}`), &proof))
	plan, answer, ok := proof.checkedPlan([]contentsearch.Hit{h})
	require.True(t, ok)
	require.Empty(t, answer)
	require.False(t, plan.FullySupported)
	require.Len(t, plan.Missing, 1)
}

func TestTimeoutFindingMustMatchBothSnapshots(t *testing.T) {
	h := confirmedUtterance("我赞成错峰上班。")
	var p pairedProof
	require.NoError(t, json.Unmarshal([]byte(`{"sides":[{"episode":8,"query":"工作","source":1,"quote":"我赞成错峰上班。"},{"episode":9,"query":"出行","source":0,"quote":""}],"complete":false,"answer":"单方：他赞成错峰上班。"}`), &p))
	initial := []contentsearch.Hit{h}
	plan, _, _ := p.checkedPlan(initial)
	require.NotNil(t, plan.partial)
	candidate := plan.partial.checked(9, initial)
	require.NotNil(t, candidate)
	require.Nil(t, plan.partial.checked(10, initial))
	require.Equal(t, 2, candidate.locate([]contentsearch.Hit{{}, h}).Source)
	stale := h
	stale.SourceVersion = "v3"
	require.Nil(t, candidate.locate([]contentsearch.Hit{stale}))
	plan.partial.Finding = "他反对错峰上班。"
	require.Nil(t, plan.partial.checked(9, initial))
	p.Sides[1].Episode = h.EpisodeID
	same, _, _ := p.checkedPlan(initial)
	require.Nil(t, same.partial)
}

func TestBufferedDraftTimingUsesFirstModelDelta(t *testing.T) {
	start := time.Unix(100, 0)
	var m modelTiming
	for _, ev := range []codexruntime.Event{
		{Type: codexruntime.EventStarted, ObservedAt: start.Add(3 * time.Second)},
		{Type: codexruntime.EventProgress, ObservedAt: start.Add(4 * time.Second)},
		{Type: codexruntime.EventOutputDelta, ObservedAt: start.Add(8 * time.Second), Text: "a"},
		{Type: codexruntime.EventOutputDelta, ObservedAt: start.Add(9 * time.Second), Text: "b"},
		{Type: codexruntime.EventTerminal, ObservedAt: start.Add(10 * time.Second)},
	} {
		m.observe(ev)
	}
	require.EqualValues(t, 3000, elapsedMS(start, m.ready))
	require.EqualValues(t, 5000, elapsedMS(m.ready, m.first))
	require.EqualValues(t, 2000, elapsedMS(m.first, m.terminal))
	require.EqualValues(t, -1, elapsedMS(m.ready, time.Time{}))
}

func TestStartupReasonDoesNotExposeHostMessage(t *testing.T) {
	err := &codexruntime.RuntimeError{Code: codexruntime.ErrorRuntimeUnavailable, SafeMessage: "private text"}
	require.Equal(t, "other", startupReason(err))
	err.SafeMessage = "runtime host preflight timed out"
	require.Equal(t, "preflight_timeout", startupReason(err))
	err.SafeMessage = "runtime preflight failed"
	require.Equal(t, "sdk_preflight", startupReason(err))
	err.SafeMessage = "runtime account check failed"
	require.Equal(t, "sdk_account", startupReason(err))
	err.SafeMessage = "runtime catalog check failed"
	require.Equal(t, "sdk_catalog", startupReason(err))
	require.Equal(t, "cancelled", startupReason(context.Canceled))
}

func TestPreparedDraftWaitsForSlotWithoutExceedingLimit(t *testing.T) {
	s := &Service{comparisonDraft: make(chan struct{}, 1)}
	s.comparisonDraft <- struct{}{}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), preparationKey{}, &comparisonPreparation{draft: &codexruntime.AssistantPreparation{}}))
	defer cancel()
	require.False(t, s.acquireComparisonDraft(context.Background()))
	acquired := make(chan bool, 1)
	go func() { acquired <- s.acquireComparisonDraft(ctx) }()
	select {
	case <-acquired:
		t.Fatal("draft skipped or exceeded the occupied slot")
	case <-time.After(20 * time.Millisecond):
	}
	<-s.comparisonDraft
	require.True(t, <-acquired)
	require.Len(t, s.comparisonDraft, 1)
	cancel()
	require.False(t, s.acquireComparisonDraft(ctx))
}
