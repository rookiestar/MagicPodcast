package episodecopilot

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/contentsearch"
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

func TestPersonaStanceGateWithholdsReversedCitedSentences(t *testing.T) {
	h := confirmedUtterance("我不赞成无限制加班。")
	gate := newPersonaStanceGate([]contentsearch.Hit{h})
	var visible strings.Builder
	for _, chunk := range []string{"关于加班费，我的立场是明确的：", "我赞成无限制加班 [库内 S1]。", "这一条与上面的立场一致。\n"} {
		visible.WriteString(gate.Write(chunk))
	}
	visible.WriteString(gate.Flush())
	// The poisoned sentence carries its uncited lead-in: without a sentence
	// boundary they form one sentence and are withheld together.
	require.Equal(t, "这一条与上面的立场一致。\n", visible.String())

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
	// The whole sentence with its trailing citation is withheld; only the
	// leftover bare delimiter sentence remains.
	require.Equal(t, "。", withheld)
	// Two citations in one sentence: contradicting either one withholds.
	gate2 := newPersonaStanceGate([]contentsearch.Hit{negated, affirmed})
	mixed := gate2.Write("我赞成无限制加班，也赞成给加班费 [库内 S1] [库内 S2]。\n")
	require.Equal(t, "\n", mixed)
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
		{"double episode mention", "那期的说法和后来那集的说法一致吗？", true},
		{"cross-instance reference with weak cue", "这两次分别关心什么？", true},
		{"another-instance reference with weak cue", "另一次聊到项目时，你分别关心什么？", true},
		{"other-person reference with weak cue", "另一位做产品的人怎么找机会？两边的侧重分别是什么？", true},
		{"negatives: bare twice without instance reference", "他说过两次想创业，你怎么回应的？", false},
		{"negatives: climate change", "他怎么看气候变化？", false},
		{"negatives: separately list", "他把这几个观点分别展开讲了吗？", false},
		{"negatives: compare two options", "他觉得 A 和 B 相比哪个好？", false},
		{"negatives: change of mind in one episode", "节目后半段他的语气有什么变化？", false},
		{"negatives: later part only", "后来他聊到的投资部分讲了什么？", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, comparisonQuestion(tc.query), tc.query)
		})
	}
}
