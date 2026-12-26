package experts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
)

type chatGeneratorFunc func(context.Context, string) (string, error)

func (f chatGeneratorFunc) Generate(ctx context.Context, prompt string) (string, error) {
	return f(ctx, prompt)
}

type chatFixture struct {
	*testEnv
	id      uint
	prompts []string
}

func newChatFixture(t *testing.T) *chatFixture {
	t.Helper()
	env, ext := extractTestEnv(t)
	f := &chatFixture{testEnv: env, id: prepareExtractedExpert(t, env, ext)}
	env.svc.WithChatGenerator(chatGeneratorFunc(func(_ context.Context, p string) (string, error) {
		f.prompts = append(f.prompts, p)
		if strings.HasPrefix(p, "只起草") {
			return "我们先验证需求。", nil
		}
		return "仅供当轮的回答 [1]。", nil
	}))
	return f
}
func (f *chatFixture) do(t *testing.T, r ChatRequest) ChatWorkspace {
	t.Helper()
	out, err := f.svc.Chat(t.Context(), "alice", f.id, r)
	require.NoError(t, err)
	return out
}
func (f *chatFixture) fail(t *testing.T, r ChatRequest, expected error) {
	t.Helper()
	_, err := f.svc.Chat(t.Context(), "alice", f.id, r)
	require.ErrorIs(t, err, expected)
}
func (f *chatFixture) start(t *testing.T) ChatThread {
	t.Helper()
	w := f.do(t, ChatRequest{Action: "ask", Question: "如何控制扩招？", Topic: "扩张节奏"})
	require.Len(t, w.Threads, 1)
	require.Len(t, w.Threads[0].Turns, 1)
	return w.Threads[0]
}

func TestChatIsolationAndGrounding(t *testing.T) {
	f := newChatFixture(t)
	a := f.start(t)
	require.Equal(t, "actual", a.Turns[0].Mode)
	require.Contains(t, a.Turns[0].Sources[0].URL, "source=artifact-1&fragment=4")
	w := f.do(t, ChatRequest{Action: "ask", Question: "那如果资金有限呢？", ThreadID: a.ID, Mode: "simulate"})
	require.Contains(t, w.Threads[0].Turns[1].Answer, "AI 模拟")
	require.Contains(t, f.prompts[1], "如何控制扩招")
	require.NotContains(t, f.prompts[1], "仅供当轮")
	require.Equal(t, w.Threads, f.do(t, ChatRequest{}).Threads)
	other, err := f.svc.Chat(t.Context(), "bob", f.id, ChatRequest{})
	require.NoError(t, err)
	require.Empty(t, other.Threads)
	_, err = f.svc.Chat(t.Context(), "bob", f.id, ChatRequest{Action: "ask", Question: "你好", ThreadID: a.ID})
	require.ErrorIs(t, err, ErrChatConflict)
	sameName := models.Expert{DisplayName: "李四"}
	require.NoError(t, f.db.Create(&sameName).Error)
	other, err = f.svc.Chat(t.Context(), "alice", sameName.ID, ChatRequest{})
	require.NoError(t, err)
	require.Empty(t, other.Threads)
	require.False(t, f.svc.ChatSourcesCurrent(t.Context(), sameName.ID, a.Turns[0].Sources))
	f.setSpeech(2, 3, fact(4, 40_000, "同一版本上归属已变。"))
	turn := f.do(t, ChatRequest{}).Threads[0].Turns[0]
	require.True(t, turn.Stale)
	require.Empty(t, turn.Sources)
	require.NotContains(t, turn.Answer, "仅供当轮")
}

func TestChatEvidenceTimeScopeAndComparisons(t *testing.T) {
	f := newChatFixture(t)
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id=?", 2).Update("published_date", time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)).Error)
	f.seedEpisode(t, 5, "artifact-1", personView(4, "李四", personidentity.StatusConfirmed, 1, 0))
	f.setSpeech(5, 4, fact(5, 5000, "但现在可以适当扩招。"))
	// Crossed (episode,person) records are not part of either linked pair.
	f.setSpeech(2, 4, fact(6, 6000, "交叉错误一"))
	f.setSpeech(5, 3, fact(7, 7000, "交叉错误二"))
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id=?", 5).Update("published_date", time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)).Error)
	_, err := f.svc.AddAppearances(t.Context(), f.id, []AppearanceSeed{{EpisodeID: 5, PersonID: 4}})
	require.NoError(t, err)
	sources, err := f.svc.ChatSources(t.Context(), f.id, "扩招", "", 0, time.Time{})
	require.NoError(t, err)
	require.Len(t, sources, 3)
	_, _, err = f.svc.AnswerPersona(t.Context(), f.id, "截至2023年，他如何看扩招？", 0)
	require.NoError(t, err)
	require.Contains(t, f.prompts[0], "验证需求")
	require.NotContains(t, f.prompts[0], "现在可以")
	answer, _, err := f.svc.AnswerPersona(t.Context(), f.id, "比较两期的看法", 5)
	require.NoError(t, err)
	require.NotContains(t, f.prompts[1], "验证需求")
	require.Contains(t, answer, "独立原文不足")
	f.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return "前期 [1]，后期 [2]。", nil }))
	answer, sources, err = f.svc.AnswerPersona(t.Context(), f.id, "比较两期的扩招判断", 0)
	require.NoError(t, err)
	require.Contains(t, answer, "前期")
	require.Len(t, sources, 2)
	require.NotEqual(t, sources[0].EpisodeID, sources[1].EpisodeID)
	f.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return "伪造 [200]。", nil }))
	answer, sources, err = f.svc.AnswerPersona(t.Context(), f.id, "他怎么说？", 0)
	require.NoError(t, err)
	require.NotContains(t, answer, "伪造")
	require.Empty(t, sources)
}

func TestChatRevocationWhileGeneratingAndTimeout(t *testing.T) {
	f := newChatFixture(t)
	f.svc.WithChatGenerator(chatGeneratorFunc(func(ctx context.Context, _ string) (string, error) {
		require.NoError(t, f.db.Model(&models.ExpertAppearance{}).Where("expert_id=?", f.id).Update("status", models.ExpertAppearanceWithdrawn).Error)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(5 * time.Second):
			return "未取消 [1]", nil
		}
	}))
	f.fail(t, ChatRequest{Action: "ask", Question: "你好"}, ErrSourcesChanged)
	require.Empty(t, f.do(t, ChatRequest{}).Threads)
	require.NoError(t, f.db.Model(&models.ExpertAppearance{}).Where("expert_id=?", f.id).Update("status", models.ExpertAppearanceActive).Error)
	f.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return "", context.DeadlineExceeded }))
	a := f.start(t)
	require.Contains(t, a.Turns[0].Answer, "超时")
	f.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return "", errors.New("private error") }))
	f.fail(t, ChatRequest{Action: "ask", Question: "你好"}, ErrChatUnavailable)
}

func TestChatIntentAndExplicitVersion(t *testing.T) {
	f := newChatFixture(t)
	a := f.start(t)
	for _, q := range []string{"总结一下", "很好", "确认", "我不想保存", "不要把第二点记下来", "请解释「把第二点记下来」", "如果我说把第二点记下来会怎样？"} {
		out := f.do(t, ChatRequest{Action: "ask", ThreadID: a.ID, Question: q})
		require.Nil(t, out.Preview)
		require.Empty(t, out.Conclusions)
	}
	out := f.do(t, ChatRequest{Action: "ask", ThreadID: a.ID, Question: "记下来"})
	require.NotEmpty(t, out.Notice)
	require.Nil(t, out.Preview)
	out = f.do(t, ChatRequest{Action: "ask", ThreadID: a.ID, Question: "把第二点记下来"})
	require.NotNil(t, out.Preview)
	require.Empty(t, out.Conclusions)
	require.Contains(t, f.prompts[len(f.prompts)-1], "把第二点记下来")
	first := out.Preview
	req := ChatRequest{Action: "preview", ThreadID: a.ID, TurnIDs: first.TurnIDs, Topic: "扩张节奏", Text: "私密决策：先招两人", Conditions: "资金充足时"}
	second := f.do(t, req).Preview
	require.NotEqual(t, first.Token, second.Token)
	f.fail(t, ChatRequest{Action: "confirm", Token: first.Token}, ErrChatConflict)
	f.fail(t, ChatRequest{Action: "confirm", Token: second.Token, Text: "偷偷改写"}, ErrChatConflict)
	confirm := ChatRequest{Action: "confirm", Token: second.Token}
	w := f.do(t, confirm)
	require.Nil(t, w.Preview)
	require.Len(t, w.Conclusions, 1)
	require.Equal(t, w.Conclusions, f.do(t, confirm).Conclusions)
	require.Equal(t, req.Text, w.Conclusions[0].Text)
	require.False(t, w.Conclusions[0].ConfirmedAt.IsZero())
	w = f.do(t, ChatRequest{Action: "ask", Question: "我们上次怎么定的？"})
	require.Contains(t, w.Threads[0].Turns[0].Answer, req.Text)
	_, _, err := f.svc.AnswerPersona(t.Context(), f.id, "他本人说过什么", 0)
	require.NoError(t, err)
	require.NotContains(t, f.prompts[len(f.prompts)-1], "私密决策")
	w = f.do(t, ChatRequest{Action: "delete_conclusion", ConclusionID: second.ID, Revision: 1})
	require.Empty(t, w.Conclusions)
	require.NotContains(t, w.Threads[0].Turns[0].Answer, req.Text)
	require.Empty(t, f.do(t, confirm).Conclusions)
}

func TestChatEditUndoAndDeletion(t *testing.T) {
	for _, keep := range []bool{true, false} {
		f := newChatFixture(t)
		a := f.start(t)
		r := ChatRequest{Action: "preview", ThreadID: a.ID, TurnIDs: []string{a.Turns[0].ID}, Text: "先验证"}
		draft := f.do(t, r).Preview
		require.Nil(t, f.do(t, ChatRequest{Action: "cancel", Token: draft.Token}).Preview)
		f.fail(t, ChatRequest{Action: "confirm", Token: draft.Token}, ErrChatConflict)
		draft = f.do(t, r).Preview
		c := f.do(t, ChatRequest{Action: "confirm", Token: draft.Token}).Conclusions[0]
		r.Operation = "append"
		r.ConclusionID = c.ID
		r.Revision = c.Revision
		r.Text = "再招聘"
		draft = f.do(t, r).Preview
		require.Equal(t, c.Text, draft.PreviousText)
		require.Equal(t, "先验证\n再招聘", draft.Text)
		f.do(t, ChatRequest{Action: "confirm", Token: draft.Token})
		f.fail(t, r, ErrChatConflict)
		w := f.do(t, ChatRequest{Action: "undo", ConclusionID: c.ID, Revision: 2})
		require.Equal(t, "先验证", w.Conclusions[0].Text)
		require.EqualValues(t, 3, w.Conclusions[0].Revision)
		f.fail(t, ChatRequest{Action: "delete_thread", ThreadID: a.ID}, ErrInvalidExpertRequest)
		w = f.do(t, ChatRequest{Action: "delete_thread", ThreadID: a.ID, KeepConclusions: &keep})
		require.Empty(t, w.Threads)
		if keep {
			require.True(t, w.Conclusions[0].OriginDeleted)
			require.Empty(t, w.Conclusions[0].TurnIDs)
			require.Empty(t, w.Conclusions[0].ThreadID)
			require.Empty(t, w.Conclusions[0].Sources[0].Quote)
			require.False(t, w.Conclusions[0].Stale)
			f.setSpeech(2, 3)
			require.True(t, f.do(t, ChatRequest{}).Conclusions[0].Stale)
		} else {
			require.Empty(t, w.Conclusions)
		}
		var row models.ExpertChatWorkspace
		require.NoError(t, f.db.First(&row).Error)
		require.NotContains(t, row.Payload, a.Turns[0].Question)
		require.NotContains(t, row.Payload, "再招聘")
	}
}

func TestChatOriginalOnlyAndRecheck(t *testing.T) {
	f := newChatFixture(t)
	a := f.start(t)
	req := ChatRequest{Action: "preview", ThreadID: a.ID, TurnIDs: []string{a.Turns[0].ID}, Text: "这只是我的猜想", Attribution: "expert"}
	f.fail(t, req, ErrInvalidExpertRequest)
	req.Text = a.Turns[0].Sources[0].Quote
	p := f.do(t, req).Preview
	f.do(t, ChatRequest{Action: "confirm", Token: p.Token})
	req.Attribution = "personal"
	req.Text = "我的选择"
	p = f.do(t, req).Preview
	f.do(t, ChatRequest{Action: "confirm", Token: p.Token})
	p = f.do(t, req).Preview
	f.setSpeech(2, 3)
	f.fail(t, ChatRequest{Action: "confirm", Token: p.Token}, ErrChatConflict)
	w := f.do(t, ChatRequest{})
	require.True(t, w.Conclusions[0].Stale)
	require.Equal(t, "我的选择", w.Conclusions[0].Text)
	require.True(t, w.Conclusions[1].Stale)
	require.NotContains(t, w.Conclusions[1].Text, req.Text)
	require.Nil(t, w.Preview)
}

func TestChatConversationOnlyAndSplit(t *testing.T) {
	f := newChatFixture(t)
	f.setSpeech(2, 3)
	a := f.start(t)
	p := f.do(t, ChatRequest{Action: "preview", ThreadID: a.ID, TurnIDs: []string{a.Turns[0].ID}, Text: "私密计划"}).Preview
	w := f.do(t, ChatRequest{Action: "confirm", Token: p.Token})
	require.Empty(t, w.Conclusions[0].Sources)
	require.NoError(t, f.db.Create(&models.ExpertOperation{ExpertID: f.id, Kind: models.ExpertOperationSplitAppearances, Payload: `{"target_id":200}`}).Error)
	w = f.do(t, ChatRequest{Action: "ask", Question: "我们上次怎么定的？"})
	require.True(t, w.Conclusions[0].Stale)
	require.NotContains(t, w.Threads[0].Turns[0].Answer, "私密计划")
}
