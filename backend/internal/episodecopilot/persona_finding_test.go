package episodecopilot

import (
	"context"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/contentsearch"
	"testing"
	"time"
)

func TestComparisonFindingFollowsTheCurrentQuotedSource(t *testing.T) {
	owner := uint(12)
	other := uint(25)
	a := contentsearch.Hit{EpisodeID: 8, PersonID: &owner, SourceVersion: "artifact-7", SourceKind: "transcript", FragmentOrder: 33, AttributionStatus: "confirmed", Text: "当时先问的是谁会买单，还要不要继续。"}
	b := a
	b.FragmentOrder = 21
	b.Text = "另一期资料"
	v := findingVerdict{Eligible: true, Episode: 8, Source: 1, Quote: "先问的是谁会买单", Finding: "他先问谁会买单。"}
	preview := v.checked(owner, []contentsearch.Hit{a, b})
	require.NotNil(t, preview)
	require.Equal(t, &LibraryFinding{Text: v.Finding, Source: 2}, preview.locate([]contentsearch.Hit{b, a}))
	require.Nil(t, preview.locate([]contentsearch.Hit{b}))
	for _, change := range []func(*contentsearch.Hit){
		func(h *contentsearch.Hit) { h.PersonID = &other }, func(h *contentsearch.Hit) { h.SourceVersion = "artifact-8" },
		func(h *contentsearch.Hit) { h.Text += "修订" }, func(h *contentsearch.Hit) { h.AttributionStatus = "pending" },
		func(h *contentsearch.Hit) { h.SourceKind = "private_note" },
	} {
		h := a
		change(&h)
		require.Nil(t, preview.locate([]contentsearch.Hit{h}))
	}
	v.Quote = "编出来的一句话"
	require.Nil(t, v.checked(owner, []contentsearch.Hit{a}))
	v.Quote = "先问的是谁会买单"
	v.Eligible = false
	require.Nil(t, v.checked(owner, []contentsearch.Hit{a}))
}

func TestComparisonFindingBusyAndCallerCancellation(t *testing.T) {
	rt := newFakeRuntime(fakeExecution{block: true})
	service, err := NewService(&fakeContextLoader{}, rt, t.TempDir())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := QuestionRequest{TargetPersonID: 12, ProfileID: "balanced", Question: "两期分别讨论了什么？"}
	done := service.startComparisonFinding(ctx, q, nil)
	require.NotNil(t, done)
	require.Eventually(t, func() bool { return len(rt.Requests()) == 1 }, time.Second, time.Millisecond)
	require.Nil(t, service.startComparisonFinding(ctx, q, nil))
	cancel()
	select {
	case result, open := <-done:
		require.False(t, open)
		require.Nil(t, result)
	case <-time.After(time.Second):
		t.Fatal("optional finding continued after cancellation")
	}
	require.Len(t, rt.CancelledExecutions(), 1)
	require.Empty(t, service.comparisonDraft)
}

func TestComparisonFindingIsVisibleBeforeFullPlanAndRetainsItsOriginal(t *testing.T) {
	owner := uint(3)
	h := contentsearch.Hit{PersonID: &owner, EpisodeID: 7, SourceKind: "transcript", SourceVersion: "artifact-2", FragmentOrder: 8, Text: "这是对需求的提问。", AttributionStatus: "confirmed"}
	b := h
	b.FragmentOrder = 20
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	optional := make(chan *comparisonFinding, 1)
	shown := make(chan *LibraryFinding, 1)
	finish := watchComparisonFinding(ctx, cancel, optional, []contentsearch.Hit{b, h}, func(f *LibraryFinding) error { shown <- f; return nil })
	optional <- &comparisonFinding{hit: h, text: "他问的是需求。"}
	select {
	case got := <-shown:
		require.Equal(t, 2, got.Source)
	case <-time.After(time.Second):
		t.Fatal("still waiting for the unrelated full plan")
	}
	found, err := finish()
	require.NoError(t, err)
	require.Equal(t, 1, found.locate([]contentsearch.Hit{h, b}).Source)
	require.Nil(t, found.locate([]contentsearch.Hit{b}))
	require.NoError(t, ctx.Err())
}

func TestFinishingComparisonDoesNotWaitForAnOptionalFinding(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	optional := make(chan *comparisonFinding)
	called := make(chan bool, 1)
	finish := watchComparisonFinding(ctx, cancel, optional, nil, func(*LibraryFinding) error { called <- true; return nil })
	done := make(chan struct{})
	go func() { defer close(done); finish() }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("complete answer blocked on optional finding")
	}
	require.Empty(t, called)
}

func TestRejectedCurrentSourceCancelsTheConcurrentComparison(t *testing.T) {
	owner := uint(4)
	h := contentsearch.Hit{PersonID: &owner, EpisodeID: 2, SourceKind: "transcript", SourceVersion: "v2", AttributionStatus: "confirmed", Text: "这段原话稍后被撤销。"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	optional := make(chan *comparisonFinding, 1)
	finish := watchComparisonFinding(ctx, cancel, optional, []contentsearch.Hit{h}, func(*LibraryFinding) error { return contentsearch.ErrStaleDocument })
	optional <- &comparisonFinding{hit: h, text: "旧回答"}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("continued after source validation failed")
	}
	finding, err := finish()
	require.Nil(t, finding)
	require.ErrorIs(t, err, contentsearch.ErrStaleDocument)
}

func TestMergeComparisonHitsCountsRepublishedRecordingOnce(t *testing.T) {
	utterance := "同一份录音里的原话，讲的是创业初期的现金流。"
	dup := func(episode uint) contentsearch.Hit {
		return contentsearch.Hit{EpisodeID: episode, SourceVersion: "v1", FragmentOrder: 4, Text: utterance,
			SourceKind: contentsearch.SourceTranscript, AttributionStatus: "confirmed"}
	}
	original := []contentsearch.Hit{dup(101)}
	// The supplementary corpus re-introduces the same recording under a second
	// episode id plus one genuinely different passage.
	sides := [][]contentsearch.Hit{{dup(202), {EpisodeID: 303, SourceVersion: "v1", FragmentOrder: 8,
		Text: "另一期的不同观点，谈的是后期扩张。", SourceKind: contentsearch.SourceTranscript, AttributionStatus: "confirmed"}}}
	out := mergeComparisonHits(original, []int{1}, sides, 10)
	counts := map[string]int{}
	for _, hit := range out {
		counts[hit.Text]++
	}
	require.Equal(t, 1, counts[utterance], "republished recording must appear once")
	require.Equal(t, 1, counts["另一期的不同观点，谈的是后期扩张。"])
	// A sufficiency plan claiming both duplicate entries cannot stand in for
	// two episodes even when the controlled model marks it fully supported.
	genuine := func(episode uint, text string) contentsearch.Hit {
		return contentsearch.Hit{EpisodeID: episode, SourceVersion: "v1", FragmentOrder: 2, Text: text,
			SourceKind: contentsearch.SourceTranscript, AttributionStatus: "confirmed"}
	}
	hits := []contentsearch.Hit{genuine(401, "第一期：我先赞成小步试错。"), genuine(402, "第二期：我后来反对盲目扩张。")}
	dupPairPlan := comparisonPlan{FullySupported: true, Supported: []int{1, 1}, Missing: []contentsearch.ComparisonSide{}}
	require.False(t, dupPairPlan.coversComparison(hits))
	independent := comparisonPlan{FullySupported: true, Supported: []int{1, 2}, Missing: []contentsearch.ComparisonSide{}}
	require.True(t, independent.coversComparison(hits))
	// Shared opening lines across genuinely different episodes both survive.
	opening := "大家好。"
	shared := []contentsearch.Hit{
		genuine(501, opening+"第一期谈产品。"),
		genuine(502, opening+"第二期谈融资。"),
	}
	plan := comparisonPlan{FullySupported: true, Supported: []int{1, 2}, Missing: []contentsearch.ComparisonSide{}}
	require.True(t, plan.coversComparison(shared))
	out = mergeComparisonHits(shared[:1], []int{1}, [][]contentsearch.Hit{{shared[1]}}, 10)
	require.Len(t, out, 2)
}

func TestMergeComparisonHitsMembershipStableUnderSideOrder(t *testing.T) {
	hit := func(episode uint, order int, text string) contentsearch.Hit {
		return contentsearch.Hit{EpisodeID: episode, SourceVersion: "v1", FragmentOrder: order, Text: text,
			SourceKind: contentsearch.SourceTranscript, AttributionStatus: "confirmed"}
	}
	original := []contentsearch.Hit{hit(1, 1, "首轮原文。")}
	side := []contentsearch.Hit{hit(2, 2, "补查第一。"), hit(3, 3, "补查第二。"), hit(2, 4, "同集另一段。")}
	forward := mergeComparisonHits(original, nil, [][]contentsearch.Hit{side}, 10)
	reversed := mergeComparisonHits(original, nil, [][]contentsearch.Hit{{side[2], side[1], side[0]}}, 10)
	set := func(hits []contentsearch.Hit) map[string]bool {
		out := map[string]bool{}
		for _, h := range hits {
			out[h.Text] = true
		}
		return out
	}
	require.Equal(t, set(forward), set(reversed))
	require.Len(t, forward, 4)
}
