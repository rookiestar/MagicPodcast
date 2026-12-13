package contentsearch

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// #587: the question and the reader's selection keep separate spaces in the
// rerank request. A long selection must not crowd the candidate passages out
// of the worker's model input, so the question field carries the question
// only and the selection rides in its own field for the worker to bound.
func TestRankPayloadKeepsQuestionAndSelectionSeparate(t *testing.T) {
	question := "他为什么反对无限制加班？"
	selection := strings.Repeat("这里指他谈到加班制度的那一段，", 40) + "请结合这段语境回答。"
	payload := rankPayload(
		Request{Query: question, QueryContext: selection},
		[]string{"候选原话甲", "候选原话乙"},
		map[string][]string{},
		[2][]int{},
	)
	require.Equal(t, "rerank", payload["op"])
	require.Equal(t, question, payload["query"])
	require.Equal(t, selection, payload["query_context"])
	require.NotContains(t, payload["query"], "这里指他谈到加班制度")
	require.Contains(t, payload["query_context"], "这里指他谈到加班制度")
}

func TestRankPayloadWithoutSelectionOmitsContextFieldContent(t *testing.T) {
	payload := rankPayload(Request{Query: "加班"}, []string{"原话"}, map[string][]string{}, [2][]int{})
	require.Equal(t, "加班", payload["query"])
	require.Empty(t, payload["query_context"])
}
