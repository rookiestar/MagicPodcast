package episodecopilot

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/personidentity"
)

func TestQualifiedDirectAnswer(t *testing.T) {
	u := "我觉得阶段性冲刺可以接受，但那只是发布前几天，不是每周都加班。"
	hits := []contentsearch.Hit{confirmedUtterance(u)}
	for _, tc := range []struct {
		a  string
		ok bool
	}{
		{u, true}, {"我觉得阶段性冲刺可以接受，但只限于发布前几天，不是每周都加班。", true},
		{"我每周都加班。", false}, {"我不接受发布前几天的冲刺。", false}, {"我可以接受发布前几天的冲刺，每周都加班。", false},
	} {
		a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{{Quote: "发布前几天", Answer: tc.a, Source: 1}}}
		require.Equal(t, tc.ok, a.directAnswer(9, hits) != "", tc.a)
	}
}
func TestPublicationDateAndQuotedCitation(t *testing.T) {
	h := confirmedUtterance("需求冻结之后不要再塞进范围外功能。")
	h.PublishedAt = "2025-02-01"
	for _, tc := range []struct {
		s  string
		ok bool
	}{
		{"2025 年 2 月 1 日，" + h.Text, true}, {"2025年2月2日，" + h.Text, false},
		{"“需求冻结之后要再塞进范围外功能。”", false}, {"“需求冻结之后要再塞进范围外功能”。", false},
		{"“" + h.Text + "”", true}, {"2025年2月1日，需求冻结之后不要再塞进范围外功能，延期3天。", false},
	} {
		s := tc.s + "[库内 S1]"
		for i := range s {
			g := newPersonaStanceGate([]contentsearch.Hit{h})
			got := g.Write(s[:i]) + g.Write(s[i:]) + g.Flush()
			require.Equal(t, tc.ok, got == s, s)
		}
	}
}

func TestVerifiedPairRetainsEvidenceWhenDraftWouldLoseOneSide(t *testing.T) {
	hits := []contentsearch.Hit{confirmedUtterance("需求冻结之后不要再塞进范围外功能。"), confirmedUtterance("跨团队协作要先写清接口。")}
	hits[1].EpisodeID = 9
	var proof pairedProof
	require.NoError(t, json.Unmarshal([]byte(`{"complete":true,"sides":[{"episode":8,"query":"需求","source":1,"quote":"范围外功能"},{"episode":9,"query":"协作","source":2,"quote":"先写清接口"}]}`), &proof))
	proof.Answer = "需求冻结之后要再塞进范围外功能。[库内 S1]跨团队协作要先写清接口。[库内 S2]"
	plan, prepared, ok := proof.checkedPlan(hits)
	require.True(t, ok && plan.coversComparison(hits))
	require.Empty(t, prepared)
	proof.Answer = "需求冻结之后不要再塞进范围外功能。[库内 S1]跨团队协作要先写清接口。[库内 S2]"
	_, prepared, ok = proof.checkedPlan(hits)
	require.True(t, ok)
	require.Equal(t, proof.Answer, prepared)
	require.True(t, comparisonCitationsComplete(prepared, hits))
	hits[1].EpisodeID = 8
	require.False(t, comparisonCitationsComplete(prepared, hits))
}

func TestVerbatimSentenceInsideLongerUtterance(t *testing.T) {
	const sentence = "报道伦理的底线是核对原话，而不是用摘要代替原文。"
	hits := []contentsearch.Hit{confirmedUtterance("我是赵六。" + sentence + "接下来讲个故事。")}
	a := libraryAssessment{Sufficient: true, Paragraphs: []groundedPersonaParagraph{{Quote: sentence, Answer: sentence, Source: 1}}}
	require.Equal(t, sentence+" [库内 S1]", a.directAnswer(9, hits))
	a.Paragraphs[0].Answer = "报道伦理的底线是核对原话，用摘要代替原文。"
	require.Empty(t, a.directAnswer(9, hits))
	a.Paragraphs[0].Answer = sentence
	a.Gaps = []string{"缺少最近的公开表态"}
	require.Empty(t, a.directAnswer(9, hits))
	a.Gaps = nil
	require.Empty(t, a.directAnswer(8, hits))
	for _, prefix := range []string{"他却说，", "假如"} {
		require.Empty(t, a.directAnswer(9, []contentsearch.Hit{confirmedUtterance(prefix + sentence)}), prefix)
	}
}

func TestCoverageEvidenceKeepsSpeakerAndSourceNumber(t *testing.T) {
	h := confirmedUtterance("长期透支会拖垮团队。")
	h.ContextBefore = "我是另一位嘉宾。"
	other := h
	other.PersonID = uintPtr(4)
	uncertain := h
	uncertain.AttributionStatus = "unknown"
	p := personidentity.PersonView{ID: 9, DisplayName: "张三"}
	require.Equal(t, "无已确认库内发言。", coverageEvidence(p, []contentsearch.Hit{other, uncertain}))
	text := coverageEvidence(p, []contentsearch.Hit{other, h, uncertain, confirmedUtterance("另一句。")})
	require.Contains(t, text, `[S2] 已确认说话人 "张三" 的原文："长期透支会拖垮团队。"`)
	require.Contains(t, text, "[S4]")
	require.NotContains(t, text, "[S1]")
	require.NotContains(t, text, "[S3]")
	require.Greater(t, strings.Index(text, h.ContextBefore), strings.Index(text, "[S4]"))
}
