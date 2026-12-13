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
