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
	case result, open := <-done.result:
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
	out := mergeComparisonHits(original, comparisonPlan{Supported: []int{1}, Missing: []contentsearch.ComparisonSide{{Episode: 303}}}, sides, 10, 3)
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
	out = mergeComparisonHits(shared[:1], comparisonPlan{Supported: []int{1}, Missing: []contentsearch.ComparisonSide{{Episode: 502}}}, [][]contentsearch.Hit{{shared[1]}}, 10, 3)
	require.Len(t, out, 2)
}

func TestMergeComparisonHitsMembershipStableUnderSideOrder(t *testing.T) {
	hit := func(episode uint, order int, text string) contentsearch.Hit {
		return contentsearch.Hit{EpisodeID: episode, SourceVersion: "v1", FragmentOrder: order, Text: text,
			SourceKind: contentsearch.SourceTranscript, AttributionStatus: "confirmed"}
	}
	original := []contentsearch.Hit{hit(1, 1, "首轮原文。")}
	side := []contentsearch.Hit{hit(2, 2, "补查第一。"), hit(3, 3, "补查第二。"), hit(2, 4, "同集另一段。")}
	forward := mergeComparisonHits(original, comparisonPlan{Missing: []contentsearch.ComparisonSide{{}}}, [][]contentsearch.Hit{side}, 10, 3)
	reversed := mergeComparisonHits(original, comparisonPlan{Missing: []contentsearch.ComparisonSide{{}}}, [][]contentsearch.Hit{{side[2], side[1], side[0]}}, 10, 3)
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

func TestFindingKeepsReportedAmountAndQuestion(t *testing.T) {
	h := confirmedUtterance("如果预算能到 20 亿欧元，团队能留住客户吗？")
	v := findingVerdict{Eligible: true, Episode: 8, Source: 1, Quote: h.Text}
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"他问，如果预算能到 20 亿欧元，团队是否能留住客户。", true},
		{"他问，如果预算能到二十亿欧元，团队是否能留住客户。", false},
		{"他问，如果预算能到 2 亿欧元，团队是否能留住客户。", false},
		{"他断言，如果预算能到 20 亿欧元，团队就能留住客户。", false},
	} {
		v.Finding = tc.text
		require.Equal(t, tc.want, v.checked(9, []contentsearch.Hit{h}) != nil, tc.text)
	}
}

func TestComparisonFindingUsesOnlySpeakerEvidence(t *testing.T) {
	rt := newFakeRuntime(fakeExecution{block: true})
	svc, err := NewService(&fakeContextLoader{}, rt, t.TempDir())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := confirmedUtterance("如果预算能到 20 亿欧元，团队能留住客户吗？")
	h.PublishedAt = "2025-04-02"
	h.EpisodeTitle = "市场与团队"
	h.ContextBefore = "主持人自己的判断"
	h.ContextAfter = "其他人的看法"
	done := svc.startComparisonFinding(ctx, QuestionRequest{TargetPersonID: 9, ProfileID: "balanced", Question: "两期各自问了什么？"}, []contentsearch.Hit{h})
	require.NotNil(t, done)
	require.Eventually(t, func() bool { return len(rt.Requests()) == 1 }, time.Second, time.Millisecond)
	cancel()
	<-done.result
	prompt := rt.Requests()[0].Prompt
	require.NotContains(t, prompt, h.ContextBefore)
	require.NotContains(t, prompt, h.ContextAfter)
	for _, field := range []string{"S1", h.EpisodeTitle, h.Text, h.PublishedAt} {
		require.Contains(t, prompt, field)
	}
}

func TestFindingChecksTheQuotedSentenceAtItsClosingPunctuation(t *testing.T) {
	for _, tc := range []struct {
		source, quote, claim string
		want                 bool
	}{
		{"我赞成错峰上班。你还有别的意见吗？", "我赞成错峰上班。", "他赞成错峰上班。", true},
		{"我赞成错峰上班吗？我想想。", "我赞成错峰上班吗？", "他赞成错峰上班。", false},
		{"我赞成错峰上班吗？我想想。", "我赞成错峰上班吗", "他赞成错峰上班。", false},
		{"我赞成错峰上班吗？我想想。", "我赞成错峰上班吗？", "他问自己是否赞成错峰上班。", true},
		{"赞成错峰上班？我不。", "赞成错峰上班？", "他赞成错峰上班。", false},
	} {
		h := confirmedUtterance(tc.source)
		v := findingVerdict{Eligible: true, Episode: 8, Source: 1, Quote: tc.quote, Finding: tc.claim}
		require.Equal(t, tc.want, v.checked(9, []contentsearch.Hit{h}) != nil, tc.source)
	}
}

func TestFindingQuestionSeparatesSubjectFromPredicate(t *testing.T) {
	h := confirmedUtterance("我想问的是，没有执照的人，经过培训，是否可以申请现场实习名额？")
	v := findingVerdict{Eligible: true, Episode: 8, Source: 1, Quote: h.Text}
	for _, tc := range []struct {
		claim string
		want  bool
	}{
		{"他问，没有执照的人经过培训，是否可以申请现场实习名额。", true},
		{"他问，没有执照的人经过培训，是否不可以申请现场实习名额。", false},
		{"他问，没有经验的人经过培训，是否可以申请现场实习名额。", false},
		{"他问，没有执照的人经过培训，是否禁止申请现场实习名额。", false},
		{"他断言，没有执照的人经过培训，可以申请现场实习名额。", false},
	} {
		v.Finding = tc.claim
		require.Equal(t, tc.want, v.checked(9, []contentsearch.Hit{h}) != nil, tc.claim)
	}
}

func TestFindingSubjectCannotHideDenial(t *testing.T) {
	question := "没有执照的人，经过培训，是否可以申请现场实习名额？"
	h := confirmedUtterance(question + "不。")
	v := findingVerdict{Eligible: true, Episode: 8, Source: 1, Quote: question, Finding: "他问，没有执照的人经过培训，是否可以申请现场实习名额。"}
	require.Nil(t, v.checked(9, []contentsearch.Hit{h}))
}

func TestComparisonGateKeepsOnlyRevalidatedFindingForSameSentenceSource(t *testing.T) {
	h := confirmedUtterance("我不赞成把客户资料直接交给外包公司。")
	h.PublishedAt = "2025-05-06"
	other := h
	other.EpisodeID = 19
	other.Text = "我谈到过资料保管。"
	hits := []contentsearch.Hit{other, h}
	checked := findingVerdict{Eligible: true, Episode: 8, Source: 1, Quote: h.Text, Finding: "他不赞成把客户资料直接交给外包公司。"}
	original := checked.checked(9, []contentsearch.Hit{h})
	require.NotNil(t, original)
	f := original.locate(hits)
	require.NotNil(t, f)
	require.Equal(t, 2, f.Source)
	const label = "【发布于2025-05-06】"
	const reversed = "我赞成把客户资料直接交给外包公司。"
	const marker = " [库内 S2]"
	for _, tc := range []struct {
		sentence string
		finding  *LibraryFinding
		want     string
	}{
		{label + reversed + marker, f, label + f.Text + marker},
		{label + reversed + marker, nil, personaWithheldNotice},
		{"【发布于2025-06-06】" + reversed + marker, f, personaWithheldNotice},
		{label + reversed + marker + " [库内 S1]", f, personaWithheldNotice},
		{label + reversed + marker, &LibraryFinding{Source: 1, Text: f.Text}, personaWithheldNotice},
		{label + reversed + marker, &LibraryFinding{Source: 2, Text: reversed}, personaWithheldNotice},
		{label + reversed + marker, &LibraryFinding{Source: 2, Text: "https://example.org"}, personaWithheldNotice},
		{label + h.Text + marker, f, label + h.Text + marker},
	} {
		g := newPersonaStanceGate(hits)
		g.finding = tc.finding
		var got string
		for _, ch := range tc.sentence {
			got += g.Write(string(ch))
		}
		got += g.Flush()
		require.Equal(t, tc.want, got)
	}
}

func TestFindingChecksNegatedConclusionAgainstItsOwnClause(t *testing.T) {
	for _, tc := range []struct {
		source, claim string
		want          bool
	}{
		{"我当时在外地看项目的时候，肯定不会去啊。", "他回忆当时在外地看项目的时候，他肯定不会去。", true},
		{"他提到过每年举办展览的协会，都在反思说当初不该搬走，对吧？", "他转述每年举办展览的协会的反思，当初不该搬走。", true},
		{"我当时在外地看项目的时候，肯定会去。", "他回忆当时在外地看项目的时候，他肯定不会去。", false},
		{"我当时在外地看项目的时候，并不是肯定不会去。", "他回忆当时在外地看项目的时候，他肯定不会去。", false},
		{"我当时在外地看项目的时候，肯定不会去国外。", "他回忆当时在外地看项目的时候，他肯定不会去。", false},
		{"我当时在外地看项目的时候，记者说，肯定不会去。", "他回忆当时在外地看项目的时候，他肯定不会去。", false},
		{"我当时在外地看项目的时候，肯定不会去吗？", "他回忆当时在外地看项目的时候，他肯定不会去。", false},
		{"我当时在外地看项目的时候，肯定不会去。", "他回忆当时在外地看项目的时候，他肯定不会去别处。", false},
	} {
		h := confirmedUtterance(tc.source)
		v := findingVerdict{Eligible: true, Episode: 8, Source: 1, Quote: h.Text, Finding: tc.claim}
		require.Equal(t, tc.want, v.checked(9, []contentsearch.Hit{h}) != nil, tc.claim)
	}
}

func TestFindingBindsNegativeClauseToSpeakerAndContext(t *testing.T) {
	const report = "我听参加社区活动的志愿者们说，去年的，都在反思说当时不应该关门。但当时许多人确实提前结束了活动。"
	const recalled = "那时候社区活动已经结束了，我当时在想说，哪怕他现在来找我，我也不会去呀。"
	for _, tc := range []struct {
		name, source, claim string
		want                bool
	}{
		{"reported decision followed by explanation", report, "他听参加社区活动的志愿者们反思，去年那会儿不应该关门，当时许多人提前结束了活动。", true},
		{"attribution joined", report, "他听参加社区活动的志愿者们反思当时不应该关门，当时许多人确实提前结束了活动。", true},
		{"attribution with speech verb", report, "他听参加社区活动的志愿者们反思说，当时不应该关门，那时许多人提前结束了活动。", true},
		{"lost attribution", report, "他听参加社区活动的志愿者们当时不应该关门，当时许多人确实提前结束了活动。", false},
		{"unrelated speaker", report, "他说当地的商家反思当时不应该关门，当时许多人确实提前结束了活动。", false},
		{"changed time", report, "他听参加社区活动的志愿者们反思，今年那会儿不应该关门，当时许多人提前结束了活动。", false},
		{"missing attribution", report, "他听参加社区活动的志愿者们讨论，去年那会儿不应该关门，当时许多人提前结束了活动。", false},
		{"changed object", report, "他听参加社区活动的志愿者们反思，去年那会儿不应该关窗，当时许多人提前结束了活动。", false},
		{"same opening invented ending", report, "他听参加社区活动的志愿者们反思，去年那会儿不应该关门，当时许多人离开了公司。", false},
		{"reversed explanation", report, "他听参加社区活动的志愿者们反思，去年那会儿不应该关门，当时许多人推迟了活动。", false},
		{"uncertain explanation", "我听参加社区活动的志愿者们说，去年，都在反思说当时不应该关门。但当时许多人可能提前结束了活动。", "他听参加社区活动的志愿者们反思，当时不应该关门，当时许多人提前结束了活动。", false},
		{"new qualification", report, "他听参加社区活动的志愿者们反思，去年那会儿不应该关门，所有人都应该辞职。", false},
		{"self report", recalled, "他回想，社区活动已经结束了，哪怕对方来找他，他也不会去。", true},
		{"implied object stays implicit", "我见过小王，社区活动已经结束了，哪怕他现在来找我，我也不会帮呀。", "他回想，社区活动已经结束了，哪怕小王当时来找他，他也不会帮。", true},
		{"added object from context", "我见过小王，社区活动已经结束了，哪怕他现在来找我，我也不会帮呀。", "他回想，社区活动已经结束了，哪怕小王当时来找他，他也不会帮小王。", false},
		{"dropped condition", recalled, "他回想，社区活动已经结束了，他也不会去。", false},
		{"different actor", recalled, "他回想，社区活动已经结束了，哪怕对方来找他，对方也不会去。", false},
		{"different action", recalled, "他回想，社区活动已经结束了，哪怕对方来找他，他也不会走。", false},
		{"question", "社区活动已经结束了，我也不会去呀？", "他回想，社区活动已经结束了，他也不会去。", false},
		{"reported speaker", "社区活动已经结束了，嘉宾说，我也不会去呀。", "他回想，社区活动已经结束了，他也不会去。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := confirmedUtterance(tc.source)
			v := findingVerdict{Eligible: true, Episode: 8, Source: 1, Quote: h.Text, Finding: tc.claim}
			require.Equal(t, tc.want, v.checked(9, []contentsearch.Hit{h}) != nil)
		})
	}
}

func TestFindingShortConditionalDecisionTiedWithIntro(t *testing.T) {
	const source = "我见过小林，我当时在想说，哪怕他现在来找我，我也不会去呀。"
	h := confirmedUtterance(source)
	for _, tc := range []struct {
		text string
		ok   bool
	}{
		{"他当时在想，哪怕小林那时来找他，他也不会去。", true},
		{"他当时在想，哪怕小林那时来找他，他也不会去呀。", true},
		{"他当时在想，哪怕对方那时来找他，他也不会去。", true},
		{"他当时在想，哪怕老刘那时来找他，他也不会去。", false},
		{"他当时在想，他也不会去。", false},
		{"他当时在想，哪怕小林那时拒绝他，他也不会去。", false},
		{"他当时在想，哪怕小林那时来找他，他也不会走。", false},
		{"他当时在想，哪怕小林那时来找他，他也不会去学校。", false},
		{"他当时在想，哪怕小林那时来找他，小林也不会去。", false},
	} {
		v := findingVerdict{Eligible: true, Episode: 8, Source: 1, Quote: source, Finding: tc.text}
		require.Equal(t, tc.ok, v.checked(9, []contentsearch.Hit{h}) != nil, tc.text)
	}
}
