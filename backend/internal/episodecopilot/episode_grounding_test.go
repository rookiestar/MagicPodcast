package episodecopilot

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/codexruntime"
)

func TestEpisodeAnswersDirectlyWithVerifiedSelectedLine(t *testing.T) {
	const quote = "冲刺只限发布前几天，并非每周加班。"
	loader := &fakeContextLoader{context: EpisodeContext{
		EpisodeID: 41, Transcript: "先讨论休息安排。\n" + quote, PrivateNotes: "不应发送的私人备注",
	}}
	rt := newFakeRuntime(fakeExecution{
		result: json.RawMessage(`{"decision":"quote","local_quotes":[{"source":"transcript","line":2,"quote":"` + quote + `"}]}`),
	})
	service, err := NewService(loader, rt, t.TempDir())
	require.NoError(t, err)
	stream, err := service.Ask(context.Background(), QuestionRequest{
		EpisodeID: 41, Question: "多久可以冲刺？", Selection: quote, SelectionSource: SelectionSourceTranscript,
	})
	require.NoError(t, err)
	history, complete, failure, answer := observe(stream)
	require.Nil(t, failure)
	require.NotNil(t, complete)
	require.Contains(t, answer.String(), "“"+quote+"” [逐字稿 L2]")
	require.Contains(t, answer.String(), "未搜索网页")
	for _, entry := range history {
		if entry.stage == StageResearchRuntime || entry.stage == StagePublicResearch {
			require.Equal(t, "skipped", entry.state)
		}
	}
	calls := rt.Requests()
	require.Len(t, calls, 1)
	require.Empty(t, calls[0].ToolRestriction.Allowed)
	require.NotContains(t, calls[0].Prompt, loader.context.PrivateNotes)
}

func TestEpisodeRejectsMismatchedQuoteAndRunsFullResearchFlow(t *testing.T) {
	loader := &fakeContextLoader{context: EpisodeContext{
		EpisodeID: 41, ShowNotes: "只收到三个匿名方案，未公布所属公司。",
	}}
	rt := newFakeRuntime(
		fakeExecution{result: json.RawMessage(`{"decision":"quote","local_quotes":[{"source":"show_notes","line":1,"quote":"公布所属公司。"}]}`)},
		fakeExecution{result: json.RawMessage(`{"resources":[],"conflicts":[],"limitations":[]}`)},
		fakeExecution{deltas: []string{"节目未公开公司名。 [Show Notes L1]"}},
	)
	service, err := NewService(loader, rt, t.TempDir())
	require.NoError(t, err)
	stream, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 41, Question: "这家公司是哪家？"})
	require.NoError(t, err)
	_, complete, failure, answer := observe(stream)
	require.Nil(t, failure)
	require.NotNil(t, complete)
	require.Contains(t, answer.String(), "节目未公开公司名")
	calls := rt.Requests()
	require.Len(t, calls, 3)
	require.Equal(t, []codexruntime.ToolCapability{codexruntime.ToolWebSearch}, calls[1].ToolRestriction.Allowed)
	require.Empty(t, calls[2].ToolRestriction.Allowed)
}

func TestEpisodeQuotesRejectIncompleteSourceLines(t *testing.T) {
	for _, doc := range []string{
		"[L1] [内容前部已裁剪]\n[L2] 同意上线。\n[L3] 稍后说明条件。",
		"[L1] 前文。\n[L2] 同意上线。\n[L3] [内容后部已裁剪]",
		"[L1] 规则。\n[L2] 只有核对后才同意上线。",
	} {
		require.Empty(t, verifiedEpisodeQuotes([]episodeQuote{{Source: SelectionSourceTranscript, Line: 2, Quote: "同意上线。"}}, "无", doc))
	}
}

func TestEpisodeFollowUpComposesAttributionWithoutWeb(t *testing.T) {
	const transcript = "我是李明。\n我只接受发布前几天冲刺。\n我是张三。\n长期加班撑不住。"
	loader := &fakeContextLoader{context: EpisodeContext{EpisodeID: 41, Transcript: transcript}}
	rt := newFakeRuntime(
		fakeExecution{result: json.RawMessage(`{"decision":"compose","local_quotes":[{"source":"transcript","line":2,"quote":"我只接受发布前几天冲刺。"},{"source":"transcript","line":4,"quote":"长期加班撑不住。"}]}`)},
		fakeExecution{deltas: []string{"两人都没有接受每周加班。李明只接受发布前几天冲刺 [逐字稿 L1-L2]，张三说长期加班撑不住 [逐字稿 L3-L4]。"}},
	)
	service, err := NewService(loader, rt, t.TempDir())
	require.NoError(t, err)
	stream, err := service.Ask(context.Background(), QuestionRequest{
		EpisodeID: 41, Question: "那两人分别怎么说？",
		PreviousTurn: &PreviousTurn{Question: "他们都接受每周加班吗？", Answer: "谈的是不同时间范围。"},
	})
	require.NoError(t, err)
	_, complete, failure, body := observe(stream)
	require.Nil(t, failure)
	require.NotNil(t, complete)
	require.Contains(t, body.String(), "李明只接受")
	require.Contains(t, body.String(), "张三说")
	require.Contains(t, body.String(), "未搜索网页")
	calls := rt.Requests()
	require.Len(t, calls, 2)
	for _, c := range calls {
		require.Empty(t, c.ToolRestriction.Allowed)
	}
	require.Contains(t, calls[0].Prompt, "他们都接受每周加班吗")
}

func TestPublicResourcesRequireReadOriginalAndExcerpt(t *testing.T) {
	input := []researchResource{
		{Title: "未读页面", URL: "https://example.com/unread", Quote: "搜索结果摘要。"},
		{Title: "没有原文", URL: "https://example.com/no-quote", OriginalRead: true, Quote: "   "},
		{Title: "原文", URL: "https://example.com/original", OriginalRead: true, Quote: "已读页面正文中的短引文。"},
	}
	got := validatePublicResources(input, time.Time{})
	require.Len(t, got, 1)
	require.Equal(t, input[2].Quote, got[0].Quote)
}

func TestOrdinaryAnswerRejectsUnverifiedExternalMarkerAfterLocalEvidence(t *testing.T) {
	gate := newAnswerCitationGate(QuestionRequest{}, EpisodeContext{Transcript: "节目里的原话。"}, researchResult{})
	require.Contains(t, gate.Write("节目里的原话。 [逐字稿 L1]"), "[逐字稿 L1]")
	require.Empty(t, gate.Write("[E"))
	require.Empty(t, gate.Write("2]"))
	_, valid := gate.Flush()
	require.False(t, valid)
}

func TestQuoteFromAnotherSourceComposesWithSelectedSource(t *testing.T) {
	const note = "本期回顾项目发布。"
	const transcript = "发布日是五月一日。"
	loader := &fakeContextLoader{context: EpisodeContext{EpisodeID: 41, ShowNotes: note, Transcript: transcript}}
	rt := newFakeRuntime(
		fakeExecution{result: json.RawMessage(`{"decision":"quote","local_quotes":[{"source":"transcript","line":1,"quote":"发布日是五月一日。"}]}`)},
		fakeExecution{deltas: []string{"选区提到项目发布 [Show Notes L1]。实际日期是五月一日 [逐字稿 L1]。"}},
	)
	service, err := NewService(loader, rt, t.TempDir())
	require.NoError(t, err)
	stream, err := service.Ask(context.Background(), QuestionRequest{
		EpisodeID: 41, Question: "是哪一天发布的？", Selection: note, SelectionSource: SelectionSourceShowNotes,
	})
	require.NoError(t, err)
	_, complete, failure, answer := observe(stream)
	require.Nil(t, failure)
	require.NotNil(t, complete)
	require.Contains(t, answer.String(), "[Show Notes L1]")
	require.Contains(t, answer.String(), "[逐字稿 L1]")
	require.Len(t, rt.Requests(), 2)
	for _, c := range rt.Requests() {
		require.Empty(t, c.ToolRestriction.Allowed)
	}
}
