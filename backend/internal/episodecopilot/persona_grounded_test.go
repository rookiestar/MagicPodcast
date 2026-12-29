package episodecopilot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/personidentity"
)

func confirmedUtterance(text string) contentsearch.Hit {
	person := uint(9)
	return contentsearch.Hit{
		Text: text, SourceKind: contentsearch.SourceTranscript, SourceVersion: "v2",
		PersonID: &person, EpisodeID: 8, AttributionStatus: "confirmed",
	}
}

// The controlled model's reproduction: a negated utterance, a quote truncated
// after the negation, and the reversed conclusion. The server must not attach
// the source to the opposite stance anywhere a reader can see it.
func TestPreparedAnswerRejectsReversedStanceFromTruncatedQuote(t *testing.T) {
	h := confirmedUtterance("我不赞成无限制加班。")
	a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{
		{Answer: "我赞成无限制加班。", Quote: "赞成无限制加班", Source: 1},
	}}
	require.Empty(t, a.directAnswer(9, []contentsearch.Hit{h}))
	// The same reversal with the complete quotation is still a reversal.
	a.Paragraphs[0].Quote = "我不赞成无限制加班"
	require.Empty(t, a.directAnswer(9, []contentsearch.Hit{h}))
	v := findingVerdict{Eligible: true, Episode: 8, Source: 1,
		Quote: "赞成无限制加班", Finding: "他赞成无限制加班。"}
	require.Nil(t, v.checked(9, []contentsearch.Hit{h}))
}

// The honest reading of the same utterance keeps its prepared answer.
func TestPreparedAnswerKeepsMatchingStance(t *testing.T) {
	h := confirmedUtterance("我不赞成无限制加班。")
	a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{
		{Answer: "我不赞成无限制加班。", Quote: "我不赞成无限制加班", Source: 1},
	}}
	require.NotEmpty(t, a.directAnswer(9, []contentsearch.Hit{h}))
	// A proposition-phrase quote with a matching polar answer stays allowed.
	a.Paragraphs[0] = groundedPersonaParagraph{Answer: "我不赞成。", Quote: "无限制加班", Source: 1}
	require.NotEmpty(t, a.directAnswer(9, []contentsearch.Hit{h}))
	v := findingVerdict{Eligible: true, Episode: 8, Source: 1,
		Quote: "我不赞成无限制加班", Finding: "他不赞成无限制加班。"}
	require.NotNil(t, v.checked(9, []contentsearch.Hit{h}))
}

// Each matrix entry pairs a wrong conclusion the server must refuse with an
// honest conclusion the server must still publish from the same utterance.
func TestPreparedAnswerStanceMatrix(t *testing.T) {
	person := uint(9)
	cases := []struct {
		name      string
		utter     string
		badQuiz   string
		badClaim  string
		goodQuiz  string
		goodClaim string
	}{
		{"negation", "我不赞成无限制加班。",
			"赞成无限制加班", "我赞成无限制加班。",
			"我不赞成无限制加班", "我不赞成无限制加班。"},
		{"double negation", "预算紧的时候，我不得不赞成加班费。",
			"不得不赞成加班费", "我不赞成加班费。",
			"我不得不赞成加班费", "我不得不赞成加班费。"},
		{"rhetorical", "难道我们能一直这样拖下去吗？",
			"一直这样拖下去", "我们能一直拖下去。",
			"难道我们能一直这样拖下去吗", "他反问能否一直拖下去。"},
		{"conditional", "如果成本降下来，我就赞成上马。",
			"我就赞成上马", "我赞成上马。",
			"如果成本降下来，我就赞成上马", "成本降下来我才赞成上马。"},
		{"reported speech", "主持人问我支不支持，我说不支持，他愣了一下。",
			"不支持", "我不支持。",
			"我说不支持", "他当时表示不支持。"},
		{"third party", "另一位馆员赞成延长借阅期限，我赞成增加座位。",
			"赞成延长借阅期限", "我赞成延长借阅期限。",
			"我赞成增加座位", "我赞成增加座位。"},
		{"attribution after quote", "“我赞成延长借阅期限”是小林的原话。我支持增加座位。",
			"我赞成延长借阅期限", "我赞成延长借阅期限。",
			"我支持增加座位", "我支持增加座位。"},
		{"numbers", "我们的留存提高了三倍。",
			"三倍", "留存提高了十倍。",
			"留存提高了三倍", "留存提高了三倍。"},
		{"time range", "三年前我赞成自由投稿，现在不赞成了。",
			"三年前我赞成自由投稿", "我赞成自由投稿。",
			"现在不赞成了", "他现在不赞成自由投稿。"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := confirmedUtterance(tc.utter)
			h.PersonID = &person
			bad := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{
				{Answer: tc.badClaim, Quote: tc.badQuiz, Source: 1},
			}}
			require.Empty(t, bad.directAnswer(person, []contentsearch.Hit{h}), "wrong stance must not publish")
			good := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{
				{Answer: tc.goodClaim, Quote: tc.goodQuiz, Source: 1},
			}}
			require.NotEmpty(t, good.directAnswer(person, []contentsearch.Hit{h}), "honest stance must still answer")
		})
	}
}

func TestFindingStanceMatrixMirrorsPreparedAnswer(t *testing.T) {
	person := uint(9)
	h := confirmedUtterance("我不赞成无限制加班。")
	h.PersonID = &person
	bad := findingVerdict{Eligible: true, Episode: 8, Source: 1,
		Quote: "赞成无限制加班", Finding: "他赞成无限制加班，认为效率优先。"}
	require.Nil(t, bad.checked(person, []contentsearch.Hit{h}))
	good := findingVerdict{Eligible: true, Episode: 8, Source: 1,
		Quote: "我不赞成无限制加班", Finding: "他不赞成无限制加班。"}
	require.NotNil(t, good.checked(person, []contentsearch.Hit{h}))
}

// Speaker-switch contamination stays rejected: the quote must come from the
// confirmed utterance itself, never from the neighbouring other-speaker text.
func TestPreparedAnswerRejectsNeighbourSpeakerQuote(t *testing.T) {
	h := confirmedUtterance("我先说结论。")
	h.ContextBefore = "主持人：你赞成吗？"
	a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{
		{Answer: "主持人赞成。", Quote: "你赞成吗", Source: 1},
	}}
	require.Empty(t, a.directAnswer(9, []contentsearch.Hit{h}))
}

func TestPersonaStanceGatePreservesConditionDirection(t *testing.T) {
	const original = "只有下周补齐人手，我才支持延长开放时间"
	const stronger = "只要下周补齐人手，我就支持延长开放时间"
	for _, claim := range []string{original, stronger} {
		gate := newPersonaStanceGate([]contentsearch.Hit{confirmedUtterance(original + "。")})
		var visible strings.Builder
		for _, r := range claim + "[库内 S1]。" {
			visible.WriteString(gate.Write(string(r)))
			require.NotContains(t, visible.String(), stronger)
		}
		visible.WriteString(gate.Flush())
		if claim == original {
			require.Equal(t, original+"[库内 S1]。", visible.String())
		} else {
			require.Equal(t, personaWithheldNotice, visible.String())
		}
	}
}

func TestPersonaStanceGateWithholdsReversedCitedSentences(t *testing.T) {
	h := confirmedUtterance("我不赞成无限制加班。")
	gate := newPersonaStanceGate([]contentsearch.Hit{h})
	var visible strings.Builder
	for _, chunk := range []string{"关于加班费，我的立场是明确的：", "我赞成无限制加班 [库内 S1]。", "这一条与上面的立场一致。\n"} {
		visible.WriteString(gate.Write(chunk))
	}
	visible.WriteString(gate.Flush())
	// The poisoned sentence carries its uncited lead-in: without a sentence
	// boundary they form one sentence and are withheld together, leaving a
	// visible notice in their place.
	require.Equal(t, personaWithheldNotice+"这一条与上面的立场一致。\n", visible.String())

	honest := newPersonaStanceGate([]contentsearch.Hit{h})
	var kept strings.Builder
	for _, chunk := range []string{"我不赞成无限制加班 [库内 S1]。", "这是背景说明，不改变立场。\n"} {
		kept.WriteString(honest.Write(chunk))
	}
	kept.WriteString(honest.Flush())
	require.Equal(t, "我不赞成无限制加班 [库内 S1]。这是背景说明，不改变立场。\n", kept.String())

	// Labeled inference and uncited sentences stay out of deterministic reach.
	inference := newPersonaStanceGate([]contentsearch.Hit{h})
	out := inference.Write("照此推演他可能赞成加班【推演】。\n")
	require.Equal(t, "照此推演他可能赞成加班【推演】。\n", out)
}

func TestSpokenFillersAreNotReportedSpeech(t *testing.T) {
	person := uint(9)
	for _, tc := range []struct {
		utterance, quote, claim string
		own                     bool
	}{
		{"就是说做产品最重要的是先听用户怎么用。", "做产品最重要的是先听用户怎么用", "做产品最重要的是先听用户怎么用。", true},
		{"比如说我们当时先砍掉了一半功能。", "我们当时先砍掉了一半功能", "我们当时先砍掉了一半功能。", true},
		{"你要说我最喜欢的诗人，大概是杜甫和李商隐。", "大概是杜甫和李商隐", "我最喜欢的诗人大概是杜甫和李商隐。", true},
		{"坦白说这件事我们做错了。", "这件事我们做错了", "这件事我们做错了。", true},
		{"说实话我不赞成无限制加班。", "我不赞成无限制加班", "我不赞成无限制加班。", true},
		{"我倒觉得没有什么安全问题，我就是觉得很多东西变得不再稀缺了。", "我就是觉得很多东西变得不再稀缺了", "我觉得很多东西变得不再稀缺了。", true},
		{"原因是说电商平台的交付是商品。", "电商平台的交付是商品", "电商平台的交付是商品。", true},
		{"所以就是说，但是说绝大多数人其实安身立命都没什么问题。", "绝大多数人其实安身立命都没什么问题", "绝大多数人其实安身立命都没什么问题。", true},
		// The filler does not hide another speaker or a reversed stance.
		{"就是说主持人说加班没问题。", "加班没问题", "加班没问题。", false},
		{"比如说他说加班没问题。", "加班没问题", "加班没问题。", false},
		{"主持人说加班没问题。", "加班没问题", "加班没问题。", false},
		{"坦白说我不赞成无限制加班。", "赞成无限制加班", "我赞成无限制加班。", false},
		{"主持人问这个问题，加班没问题。", "加班没问题", "加班没问题。", false},
		{"他的问题是说加班没问题。", "加班没问题", "加班没问题。", false},
		{"他就是说加班没问题。", "加班没问题", "加班没问题。", false},
		{"主持人的意思就是说加班没问题。", "加班没问题", "加班没问题。", false},
		{"他要说加班没问题。", "加班没问题", "加班没问题。", false},
		{"嘉宾也就是说加班没问题。", "加班没问题", "加班没问题。", false},
		{"主持人问的是，就是说加班没问题。", "加班没问题", "加班没问题。", false},
	} {
		h := confirmedUtterance(tc.utterance)
		h.PersonID = &person
		a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{{Answer: tc.claim, Quote: tc.quote, Source: 1}}}
		require.Equal(t, tc.own, a.directAnswer(person, []contentsearch.Hit{h}) != "", tc.utterance)
	}
}

func TestQuoteReportsOthersHandlesMultiByteVerbsWithoutPanic(t *testing.T) {
	// The verb sits beyond the first handful of runes in the head, with a
	// multi-byte prefix: byte/rune confusion must not panic or misread.
	h := confirmedUtterance("主持人在上一期节目的结尾部分问她支持这个方案。")
	a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{
		{Answer: "我支持这个方案。", Quote: "支持这个方案", Source: 1},
	}}
	require.NotPanics(t, func() { a.directAnswer(9, []contentsearch.Hit{h}) })
	require.Empty(t, a.directAnswer(9, []contentsearch.Hit{h}))
}

func TestPreparedAnswerRejectsReversalWhenNegationSitsFarFromTheSharedSpan(t *testing.T) {
	utterance := "我不赞成你刚才描述的这种把成本全部转嫁给用户群体的定价方案安排。"
	h := confirmedUtterance(utterance)
	a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{
		{Answer: "我赞成把成本全部转嫁给用户群体的定价方案安排。", Quote: "把成本全部转嫁给用户群体的定价方案安排", Source: 1},
	}}
	require.Empty(t, a.directAnswer(9, []contentsearch.Hit{h}))
	// The same shape stays honest when the stance matches.
	good := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{
		{Answer: "我不赞成把成本全部转嫁给用户群体的定价方案安排。", Quote: "把成本全部转嫁给用户群体的定价方案安排", Source: 1},
	}}
	require.NotEmpty(t, good.directAnswer(9, []contentsearch.Hit{h}))
}

func TestPreparedAnswerRejectsNumeralsHiddenInsideLargerOnes(t *testing.T) {
	h := confirmedUtterance("我去年捐了1000元。")
	a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{
		{Answer: "我捐了100元。", Quote: "捐了1000元", Source: 1},
	}}
	require.Empty(t, a.directAnswer(9, []contentsearch.Hit{h}))
	honest := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{
		{Answer: "我捐了1000元。", Quote: "捐了1000元", Source: 1},
	}}
	require.NotEmpty(t, honest.directAnswer(9, []contentsearch.Hit{h}))
}

func TestStanceGateChecksTrailingCitationsAndEveryCitedSource(t *testing.T) {
	negated := confirmedUtterance("我不赞成无限制加班。")
	affirmed := confirmedUtterance("我赞成给加班费。")
	gate := newPersonaStanceGate([]contentsearch.Hit{negated, affirmed})
	// The citation trails the punctuation: the whole claim must be verified.
	withheld := gate.Write("我赞成无限制加班。 [库内 S1]。")
	// The whole sentence with its trailing citation is withheld.
	require.Equal(t, personaWithheldNotice, withheld)
	// Two citations in one sentence: contradicting either one withholds.
	gate2 := newPersonaStanceGate([]contentsearch.Hit{negated, affirmed})
	mixed := gate2.Write("我赞成无限制加班，也赞成给加班费 [库内 S1] [库内 S2]。\n")
	require.Equal(t, personaWithheldNotice+"\n", mixed)
	// Citing both accurately stays visible.
	gate3 := newPersonaStanceGate([]contentsearch.Hit{negated, affirmed})
	honest := gate3.Write("我不赞成无限制加班 [库内 S1]，也赞成给加班费 [库内 S2]。\n")
	require.Equal(t, "我不赞成无限制加班 [库内 S1]，也赞成给加班费 [库内 S2]。\n", honest)
}

func TestStanceGateAnchorTriesEveryUtteranceOccurrence(t *testing.T) {
	h := confirmedUtterance("三年前我赞成自由投稿，现在不赞成了。")
	gate := newPersonaStanceGate([]contentsearch.Hit{h})
	// The anchor "赞成自由投稿" appears twice; binding to the first
	// occurrence must not withhold the honest current-stance sentence.
	require.Equal(t, "他现在不赞成自由投稿 [库内 S1]。\n", gate.Write("他现在不赞成自由投稿 [库内 S1]。\n"))
}

// Models stream token by token, so the citation marker of a sentence often
// arrives in a later delta than the sentence-final punctuation. The gate must
// still bind it to that sentence and withhold the reversal.
func TestStanceGateBindsCitationsArrivingInALaterDelta(t *testing.T) {
	h := confirmedUtterance("我不赞成无限制加班。")
	for _, chunks := range [][]string{
		{"我赞成无限制加班。", " [库内 S1]", "\n"},
		{"我赞成无限制加班。", " [库", "内 S1]", "\n"},
		{"我赞成无限制加班。", " [库内 S1]"},
	} {
		gate := newPersonaStanceGate([]contentsearch.Hit{h})
		var visible strings.Builder
		for _, chunk := range chunks {
			visible.WriteString(gate.Write(chunk))
		}
		visible.WriteString(gate.Flush())
		require.NotContains(t, visible.String(), "我赞成无限制加班", chunks)
	}
	// The honest sentence still arrives once its citation is complete.
	gate := newPersonaStanceGate([]contentsearch.Hit{h})
	var kept strings.Builder
	for _, chunk := range []string{"我不赞成无限制加班。", " [库内 S1]", "\n这是背景。"} {
		kept.WriteString(gate.Write(chunk))
	}
	kept.WriteString(gate.Flush())
	require.Equal(t, "我不赞成无限制加班。 [库内 S1]\n这是背景。", kept.String())
}

// Stance words outside 不/没/莫/勿 still flip a conclusion: antonyms
// (反对/支持) and the negations 并未、绝非、从未、并非.
func TestStanceCheckCoversAntonymsAndWrittenNegations(t *testing.T) {
	reject := []struct{ utterance, quote, claim string }{
		{"我反对无限制加班。", "反对无限制加班", "我支持无限制加班"},
		{"我支持弹性工作。", "支持弹性工作", "我反对弹性工作"},
		{"我绝非赞成无限制加班。", "赞成无限制加班", "我赞成无限制加班"},
		{"我并未赞成无限制加班。", "赞成无限制加班", "我赞成无限制加班"},
		{"我从未赞成无限制加班。", "赞成无限制加班", "我赞成无限制加班"},
		{"我并非赞成无限制加班。", "赞成无限制加班", "我赞成无限制加班"},
		{"赞成无限制加班？我不。", "赞成无限制加班", "我赞成无限制加班"},
	}
	for _, c := range reject {
		require.False(t, quoteStanceSupported(c.utterance, c.quote, c.claim), c)
	}
	keep := []struct{ utterance, quote, claim string }{
		{"我反对无限制加班。", "反对无限制加班", "我反对无限制加班"},
		{"我非常赞成弹性工作。", "赞成弹性工作", "我赞成弹性工作"},
		{"我并未反对弹性工作。", "反对弹性工作", "我并未反对弹性工作"},
		{"我没有不赞成弹性工作。", "赞成弹性工作", "我赞成弹性工作"},
		{"未来我还会赞成弹性工作。", "赞成弹性工作", "我赞成弹性工作"},
		{"我赞成无限制加班。", "赞成无限制加班", "我赞成无限制加班"},
	}
	for _, c := range keep {
		require.True(t, quoteStanceSupported(c.utterance, c.quote, c.claim), c)
	}
	gate := newPersonaStanceGate([]contentsearch.Hit{confirmedUtterance("我反对无限制加班。")})
	out := gate.Write("他支持无限制加班 [库内 S1]。") + gate.Flush()
	require.NotContains(t, out, "支持无限制加班")
	require.Equal(t, personaWithheldNotice, out)
}

// A withheld sentence leaves a visible marker instead of silently vanishing,
// so the reader knows part of the answer was held back.
func TestStanceGateMarksWithheldSentences(t *testing.T) {
	gate := newPersonaStanceGate([]contentsearch.Hit{confirmedUtterance("我不赞成无限制加班。")})
	out := gate.Write("我赞成无限制加班 [库内 S1]。") + gate.Write("所以结论很清楚。") + gate.Flush()
	require.NotContains(t, out, "我赞成无限制加班")
	require.Contains(t, out, personaWithheldNotice)
	require.Equal(t, 1, strings.Count(out, personaWithheldNotice))
}

// The output filter holds a possible link prefix until the stream ends. That
// tail must still pass the stance gate in order, behind the sentence the gate
// is holding, instead of jumping ahead of it.
func TestPersonaStreamKeepsFilterTailBehindHeldSentence(t *testing.T) {
	text := "我不赞成无限制加班，长期靠加班堆产出会把团队拖垮。"
	people := &fakePeopleModule{
		listed: personidentity.EpisodePeople{EpisodeID: 81, SourceVersion: "v1", IndexReady: true, People: []personidentity.PersonView{{
			ConfirmedSpeech: 1, ID: 9, DisplayName: "张三", Role: personidentity.RoleHost, Status: personidentity.StatusConfirmed,
		}}},
		ids: []uint{81},
	}
	search := &fakeSearchModule{result: contentsearch.Result{
		Hits: []contentsearch.Hit{{
			EpisodeID: 81, SourceKind: "transcript", SourceVersion: "v1", FragmentOrder: 3, Text: text,
			AttributionStatus: "confirmed", PersonID: uintPtr(9),
		}},
		Coverage: contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageComplete},
	}}
	rt := newFakeRuntime(fakeExecution{
		deltas: []string{"我不赞成无限制加班 [库内 S1]，详见 http"},
		result: json.RawMessage(`{"text":"我不赞成无限制加班"}`),
	})
	service, err := NewService(&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: text}}, rt, t.TempDir(), WithLibrary(people, search))
	require.NoError(t, err)
	events, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, Question: "他对加班怎么看？", TargetPersonID: 9})
	require.NoError(t, err)
	var answer strings.Builder
	for event := range events {
		require.NotEqual(t, EventTypeError, event.Type, event.Message)
		if event.Type == EventTypeAnswerDelta {
			answer.WriteString(event.Message)
		}
	}
	require.Contains(t, answer.String(), "我不赞成无限制加班 [库内 S1]，详见 http")
}

// Negations in unrelated clauses must not cancel a reversal found on the
// clause the sentence restates, and a dropped time qualifier stays caught.
func TestStanceGateKeepsLocalConflictsAcrossClauses(t *testing.T) {
	require.False(t, sentenceGroundedInSource("我不赞成无限制加班，也不喜欢熬夜。", "我赞成无限制加班。"))
	require.False(t, sentenceGroundedInSource("以前我赞成无限制加班。", "我赞成无限制加班。"))
	require.True(t, sentenceGroundedInSource("我不赞成无限制加班，也不喜欢熬夜。", "我不赞成无限制加班。"))
	require.True(t, sentenceGroundedInSource("以前我赞成无限制加班。", "以前我赞成无限制加班。"))
}

// A negated antonym restates the same stance: "反对" may be paraphrased as
// "不支持", while "支持" still reverses it.
func TestStanceAntonymRespectsNegation(t *testing.T) {
	require.True(t, sentenceGroundedInSource("我反对无限制加班。", "我不支持无限制加班。"))
	require.False(t, sentenceGroundedInSource("我反对无限制加班。", "我支持无限制加班。"))
	gate := newPersonaStanceGate([]contentsearch.Hit{confirmedUtterance("我反对无限制加班。")})
	out := gate.Write("我不支持无限制加班 [库内 S1]。\n") + gate.Flush()
	require.Equal(t, "我不支持无限制加班 [库内 S1]。\n", out)
}

func TestComparisonQuestionStrongAndWeakCues(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
		want  bool
	}{
		{"strong explicit", "把你在两期里对这个话题的说法对比一下", true},
		{"strong different episodes", "不同集里你的观点有冲突吗？", true},
		{"strong another episode", "你在另一期是怎么说的？", true},
		{"strong last and this", "上次和这次的说法有什么不同？", true},
		{"weak with time reference", "你对远程办公的看法后来有变化吗？", true},
		{"weak with episode reference", "这几期的观点分别是什么？那时候你还在职。", true},
		{"paired transition", "聊出版时你提过编辑成本；到线上发行那期，你又提到哪些风险？", true},
		{"paired transition with comma", "谈招聘时他说人少，到了扩张那集他又怎么说？", true},
		{"single episode followup", "说到招人那期，你又补充了什么？", false},
		{"same episode", "回到招人那期，你说预算时又补充了什么？", false},
		{"double episode mention", "那期的说法和后来那集的说法一致吗？", true},
		{"cross-instance reference with weak cue", "这两次分别关心什么？", true},
		{"another-instance reference with weak cue", "另一次聊到项目时，你分别关心什么？", true},
		{"other-person reference with weak cue", "另一位做产品的人怎么找机会？两边的侧重分别是什么？", true},
		{"negatives: climate change", "他怎么看气候变化？", false},
		{"negatives: separately list", "他把这几个观点分别展开讲了吗？", false},
		{"negatives: compare two options", "他觉得 A 和 B 相比哪个好？", false},
		{"negatives: change of mind in one episode", "节目后半段他的语气有什么变化？", false},
		{"negatives: later part only", "后来他聊到的投资部分讲了什么？", false},
		{"negatives: this episode only", "这一期他分别讲了哪几点？", false},
		{"strong several episodes", "他在其他几期里也聊过这个吗？", true},
		{"strong these episodes", "这几期的观点分别是什么？", true},
		{"strong two occasions", "你两次谈到工具，侧重有什么不同？", true},
		{"paired respectively", "做模型和做交易的人，你分别怎么问这两类问题？", true},
		{"negatives: listing three items", "那三家公司分别叫什么？", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, comparisonQuestion(tc.query), tc.query)
		})
	}
}

// The answer cites the evidence it previewed. Completion must verify that
// fragment once and finish, not report the attribution as changed.
func TestPersonaAnswerCitingPreviewedEvidenceCompletes(t *testing.T) {
	text := "我不赞成无限制加班，长期靠加班堆产出会把团队拖垮。"
	people := &fakePeopleModule{
		listed: personidentity.EpisodePeople{EpisodeID: 81, SourceVersion: "v1", IndexReady: true, People: []personidentity.PersonView{{
			ConfirmedSpeech: 1, ID: 9, DisplayName: "张三", Role: personidentity.RoleHost, Status: personidentity.StatusConfirmed,
		}}},
		ids: []uint{81},
	}
	search := &fakeSearchModule{result: contentsearch.Result{
		Hits: []contentsearch.Hit{{
			EpisodeID: 81, SourceKind: "transcript", SourceVersion: "v1", FragmentOrder: 3, Text: text,
			AttributionStatus: "confirmed", PersonID: uintPtr(9),
		}},
		Coverage: contentsearch.Coverage{Complete: true, Reason: contentsearch.CoverageComplete},
	}}
	rt := newFakeRuntime(fakeExecution{
		deltas: []string{"我不赞成无限制加班 [库内 S1]。\n"},
		result: json.RawMessage(`{"text":"我不赞成无限制加班"}`),
	})
	service, err := NewService(&fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: text}}, rt, t.TempDir(), WithLibrary(people, search))
	require.NoError(t, err)
	events, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, Question: "他对加班怎么看？", TargetPersonID: 9})
	require.NoError(t, err)
	complete := false
	for event := range events {
		require.NotEqual(t, EventTypeError, event.Type, event.Message)
		if event.Type == EventTypeComplete {
			complete = true
		}
	}
	require.True(t, complete)
}

func TestComparisonPublicationDateIsNotAnAmountInTheUtterance(t *testing.T) {
	h := confirmedUtterance("我赞成给加班费，标准是100元。")
	h.PublishedAt = "2025-03-01"
	for _, tt := range []struct {
		line  string
		valid bool
	}{
		{"【发布于2025-03-01】我赞成给加班费，标准是100元 [库内 S1]。", true},
		{"【发布于2025-03-02】我赞成给加班费，标准是100元 [库内 S1]。", false},
		{"【发布于2025-03-01】我赞成给加班费，标准是2025元 [库内 S1]。", false},
		{"【发布于2025-03-01】我不赞成给加班费 [库内 S1]。", false},
		{"我在2025-03-01赞成给加班费 [库内 S1]。", false},
	} {
		gate := newPersonaStanceGate([]contentsearch.Hit{h})
		got := gate.Write(tt.line) + gate.Flush()
		if tt.valid {
			require.Equal(t, tt.line, got)
		} else {
			require.Equal(t, personaWithheldNotice, got)
		}
	}
}

func TestComparisonAmountSpacingKeepsTheScale(t *testing.T) {
	for _, amount := range []string{"10 亿", "10亿", "10　亿"} {
		h := confirmedUtterance("当时我认为项目收入可能达到" + amount + "元。")
		h.PublishedAt = "2023-09-16"
		for _, claim := range []string{"10亿", "10 亿", "10　亿", "10", "1 亿", "100亿", "10 万", "10 0亿"} {
			g := newPersonaStanceGate([]contentsearch.Hit{h})
			line := "【发布于2023-09-16】当时我认为项目收入可能达到" + claim + "元 [库内 S1]。"
			got := g.Write(line) + g.Flush()
			if claim == "10亿" || claim == "10 亿" || claim == "10　亿" {
				require.Equal(t, line, got, "%s vs %s", amount, claim)
			} else {
				require.Equal(t, personaWithheldNotice, got, "%s vs %s", amount, claim)
			}
		}
	}
}

func TestComparisonGateDistinguishesModalQuestionsFromNegation(t *testing.T) {
	for _, tt := range []struct {
		source, claim string
		ok            bool
	}{
		{"你能介绍一下团队的工作流程吗？", "我问你能不能介绍一下团队的工作流程？", true},
		{"你会分享这项研究的进展吗？", "你会不会分享这项研究的进展？", true},
		{"你能介绍一下团队的工作流程吗？", "你不能介绍一下团队的工作流程？", false},
		{"你们能介绍一下团队的工作流程吗？", "他们能不能介绍一下团队的工作流程？", false},
		{"你能介绍一下团队的工作流程吗？", "你能不能介绍一下团队的工作流程以外的情况？", false},
		{"你能介绍一下团队的工作流程吗？", "你可能不能介绍一下团队的工作流程？", false},
		{"你能介绍一下团队的工作流程。", "你能不能介绍一下团队的工作流程？", false},
		{"你能介绍一下团队的工作流程吗？", "你能不能介绍一下团队的工作流程。", false},
		{"你能介绍一下团队的工作流程吗？", "你能不能介绍一下团队的工作流程，耗时20天？", false},
	} {
		g := newPersonaStanceGate([]contentsearch.Hit{confirmedUtterance(tt.source)})
		line := tt.claim + " [库内 S1]"
		got := g.Write(line) + g.Flush()
		if tt.ok {
			require.Equal(t, line, got)
		} else {
			require.Equal(t, personaWithheldNotice, got)
		}
	}
}

func TestPersonaPreservesDecisionTimeAcrossOutputs(t *testing.T) {
	for _, tc := range []struct{ name, said, quote, bad, good string }{
		{"past", "过去我反对远程开会，如今我支持远程开会。", "如今我支持远程开会", "我反对远程开会", "如今我支持远程开会"},
		{"reverse", "我以前支持夜班轮岗，现在我反对夜班轮岗。", "现在我反对夜班轮岗", "我支持夜班轮岗", "现在我反对夜班轮岗"},
		{"old", "当初我赞成迁出大楼，目前我反对迁出大楼。", "目前我反对迁出大楼", "我赞成迁出大楼", "目前我反对迁出大楼"},
		{"both", "过去我反对远程开会，如今我支持远程开会。", "过去我反对远程开会，如今我支持远程开会", "我反对远程开会", "过去我反对远程开会，如今我支持远程开会"},
		{"opposite", "去年我拒绝换新电脑，现在我接受换新电脑。", "现在我接受换新电脑", "我拒绝换新电脑", "现在我接受换新电脑"},
		{"year", "2023年我喜欢看晚场，2026年我讨厌看晚场。", "2026年我讨厌看晚场", "我喜欢看晚场", "2026年我讨厌看晚场"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := confirmedUtterance(tc.said)
			id := uint(9)
			h.PersonID = &id
			hits := []contentsearch.Hit{h}
			for _, c := range []string{tc.bad, tc.good} {
				pass := c == tc.good
				a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{{Answer: c + "。", Quote: tc.quote, Source: 1}}}
				f := findingVerdict{Eligible: true, Episode: 8, Source: 1, Quote: tc.quote, Finding: c + "。"}
				visible := newPersonaStanceGate(hits)
				out := ""
				for _, part := range []string{c, "。", " [库", "内 S", "1]", "\n"} {
					out += visible.Write(part)
					if !pass && strings.Contains(out, c) {
						t.Error("published before verification")
					}
				}
				out += visible.Flush()
				direct := len(a.directAnswer(id, hits)) > 0
				found := f.checked(id, hits) != nil
				stream := strings.Contains(out, c)

				require.Equal(t, pass, direct, "prepared answer: %s", c)
				require.Equal(t, pass, found, "finding: %s", c)
				require.Equal(t, pass, stream, "stream: %s", c)
			}
		})
	}
}

func TestMixedContextAttributionStreaming(t *testing.T) {
	const original = "我念一位同学的问题：“您支持取消周四的晚自习吗？”我不支持取消周四的晚自习。"
	for _, size := range []int{1, 3, 20, 100} {
		for _, claim := range []string{"我支持取消周四的晚自习", "我不支持取消周四的晚自习"} {
			gate := newPersonaStanceGate([]contentsearch.Hit{confirmedUtterance(original)})
			var shown strings.Builder
			input := claim + " [库内 S1]。"
			runes := []rune(input)
			for at := 0; at < len(runes); at += size {
				shown.WriteString(gate.Write(string(runes[at:min(len(runes), at+size)])))
				require.NotContains(t, shown.String(), "我支持取消周四的晚自习")
			}
			shown.WriteString(gate.Flush())
			if strings.Contains(claim, "不支持") {
				require.Equal(t, input, shown.String())
			} else {
				require.Equal(t, personaWithheldNotice, shown.String())
			}
		}
	}
}

func TestPersonaWithholdsAnAssumedPosition(t *testing.T) {
	const source = "同事以为我支持延长试开放，其实我没表态。"
	for _, size := range []int{1, 5, 48} {
		for _, text := range []string{"我支持延长试开放", "同事以为我支持延长试开放"} {
			gate := newPersonaStanceGate([]contentsearch.Hit{confirmedUtterance(source)})
			input := []rune(text + " [库内 S1]。")
			var shown strings.Builder
			for start := 0; start < len(input); start += size {
				shown.WriteString(gate.Write(string(input[start:min(start+size, len(input))])))
				if text == "我支持延长试开放" {
					require.NotContains(t, shown.String(), text)
				}
			}
			shown.WriteString(gate.Flush())
			if text == "我支持延长试开放" {
				require.Equal(t, personaWithheldNotice, shown.String())
			} else {
				require.Equal(t, string(input), shown.String())
			}
		}
	}
}

func TestStreamingDoesNotPublishRetractedPosition(t *testing.T) {
	const original = "我赞成将工具室改成共享办公室"
	const replacement = "我反对将工具室改成共享办公室"
	const speech = original + "。这句话我收回。" + replacement + "。"
	for _, tc := range []struct {
		claim string
		want  bool
	}{{original, false}, {replacement, true}} {
		gate := newPersonaStanceGate([]contentsearch.Hit{confirmedUtterance(speech)})
		answer := tc.claim + " [库内 S1]。"
		var shown string
		for _, r := range answer {
			shown += gate.Write(string(r))
			if !tc.want {
				require.NotContains(t, shown, tc.claim)
			}
		}
		shown += gate.Flush()
		if tc.want {
			require.Equal(t, answer, shown)
		} else {
			require.Equal(t, personaWithheldNotice, shown)
		}
	}
}
