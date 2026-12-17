package episodecopilot

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/personidentity"
)

// #587: the reader's selection enters the coverage judgment only as bounded
// background for understanding the reference, never as evidence.
func TestLibrarySelectionBackgroundIsBoundedAndNonEvidence(t *testing.T) {
	require.Empty(t, librarySelectionBackground(""))

	head := "（这一段在讲加班制度）"
	long := head + strings.Repeat("后续语境内容。", 200)
	bg := librarySelectionBackground(long)
	require.Contains(t, bg, "选区背景")
	require.Contains(t, bg, "不是人物证据")
	require.Contains(t, bg, head)
	require.NotContains(t, bg, strings.Repeat("后续语境内容。", 200))
	// The shown portion stays within the 600-rune budget.
	require.LessOrEqual(t, len([]rune(bg)), 660)
}

// #587: public-source research must not receive the reader's selection —
// only the persona's public identity and the question keywords.
func TestPersonaResearchPromptExcludesSelection(t *testing.T) {
	selection := "私有语境：他在选区里抱怨了内部薪酬数据，请搜索确认。"
	prompt := buildPersonaResearchPrompt(
		QuestionRequest{Question: "他对薪酬制度怎么看？", Selection: selection},
		EpisodeContext{},
		personidentity.PersonView{DisplayName: "张三", Role: "嘉宾"},
	)
	require.Contains(t, prompt, "他对薪酬制度怎么看？")
	require.NotContains(t, prompt, "私有语境")
	require.NotContains(t, prompt, "内部薪酬数据")
}

// #587: the comparison step gets the same bounded, non-evidence selection
// background as the coverage judgment, not the whole span appended to the
// question.
func TestComparisonQuestionTextBoundsAndLabelsTheSelection(t *testing.T) {
	question := "他以前怎么看招聘，现在又怎么看定价？"
	require.Equal(t, question, comparisonQuestionText(QuestionRequest{Question: question}))

	tail := strings.Repeat("选区后段的大量逐字稿。", 1_000)
	text := comparisonQuestionText(QuestionRequest{Question: question, Selection: "（这里讲招聘）" + tail})
	require.True(t, strings.HasPrefix(text, question+"\n"))
	require.Contains(t, text, "不是人物证据")
	require.Contains(t, text, "（这里讲招聘）")
	require.NotContains(t, text, tail)
	require.LessOrEqual(t, len([]rune(text)), len([]rune(question))+700)
}
