package experts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/airouting"
	"magicpodcast/internal/codexruntime"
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

// Other expert fixtures only need the quote. Chat verifies the exact pair
// carried by the attribution itself, including in the absence of a Wiki.
func bindChatSpeech(env *testEnv, ep, pid uint) {
	key := fmt.Sprintf("%d:%d", ep, pid)
	for i := range env.people.speech[key] {
		env.people.speech[key][i].EpisodeID = ep
		env.people.speech[key][i].PersonID = &pid
	}
}

func newChatFixture(t *testing.T) *chatFixture {
	t.Helper()
	env, ext := extractTestEnv(t)
	bindChatSpeech(env, 2, 3)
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
	bindChatSpeech(f.testEnv, 2, 3)
	turn := f.do(t, ChatRequest{}).Threads[0].Turns[0]
	require.True(t, turn.Stale)
	require.Empty(t, turn.Sources)
	require.NotContains(t, turn.Answer, "仅供当轮")
}

func TestChatEvidenceTimeScopeAndComparisons(t *testing.T) {
	f := newChatFixture(t)
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id=?", 2).Update("published_date", time.Date(2021, 1, 1, 0, 0, 0, 0, time.Local)).Error)
	f.seedEpisode(t, 5, "artifact-1", personView(4, "李四", personidentity.StatusConfirmed, 1, 0))
	f.setSpeech(5, 4, fact(5, 5000, "但现在可以适当扩招。"))
	bindChatSpeech(f.testEnv, 5, 4)
	// Crossed (episode,person) records are not part of either linked pair.
	f.setSpeech(2, 4, fact(6, 6000, "交叉错误一"))
	f.setSpeech(5, 3, fact(7, 7000, "交叉错误二"))
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id=?", 5).Update("published_date", time.Date(2024, 1, 1, 0, 0, 0, 0, time.Local)).Error)
	_, err := f.svc.AddAppearances(t.Context(), f.id, f.reviewTarget(t, f.id, AppearanceSeed{EpisodeID: 5, PersonID: 4}))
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
	f.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) {
		return "现在可以适当扩招 [1]。验证需求之前不要急着扩招 [2]。", nil
	}))
	answer, sources, err = f.svc.AnswerPersona(t.Context(), f.id, "比较两期的扩招判断", 0)
	require.NoError(t, err)
	require.Contains(t, answer, "现在可以适当扩招 [1]。验证需求之前不要急着扩招 [2]。")
	require.Len(t, sources, 2)
	require.NotEqual(t, sources[0].EpisodeID, sources[1].EpisodeID)
	f.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return "伪造 [200]。", nil }))
	answer, sources, err = f.svc.AnswerPersona(t.Context(), f.id, "他怎么说？", 0)
	require.NoError(t, err)
	require.NotContains(t, answer, "伪造")
	require.Empty(t, sources)
}

func TestChatDiscardsLateAnswerAfterStatementWithdrawal(t *testing.T) {
	for _, scope := range []uint{0, 2} {
		f := newChatFixture(t)
		var row models.ExpertStatement
		require.NoError(t, f.db.First(&row).Error)
		calls := 0
		f.svc.WithChatGenerator(chatGeneratorFunc(func(ctx context.Context, prompt string) (string, error) {
			calls++
			_, err := f.svc.WithdrawStatement(ctx, f.id, row.ID, "已撤回")
			if err != nil {
				return "", err
			}
			return "错误晚到的归纳 [1]。", nil
		}))
		answer, sources, err := f.svc.AnswerPersona(t.Context(), f.id, "扩招要注意什么？", scope)
		require.ErrorIs(t, err, ErrSourcesChanged)
		require.Empty(t, answer)
		require.Empty(t, sources)
		require.Equal(t, 1, calls)
		after, err := f.svc.PersonaSources(t.Context(), f.id, "扩招", scope)
		require.NoError(t, err)
		for _, src := range after {
			require.NotContains(t, src.Quote, row.Quote)
		}
		view, err := f.svc.Timeline(t.Context(), f.id)
		require.NoError(t, err)
		require.Empty(t, view.Topics)
	}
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

func TestChatConcurrentPreviewCannotOverwriteLaterDecision(t *testing.T) {
	f := newChatFixture(t)
	thread := f.start(t)
	begin, release := make(chan struct{}), make(chan struct{})
	f.svc.WithChatGenerator(chatGeneratorFunc(func(ctx context.Context, _ string) (string, error) {
		close(begin)
		select {
		case <-release:
			return "旧的摘要", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}))
	req := ChatRequest{Action: "preview", ThreadID: thread.ID, TurnIDs: []string{thread.Turns[0].ID}}
	failure := make(chan error, 1)
	go func(r ChatRequest) { _, err := f.svc.Chat(t.Context(), "alice", f.id, r); failure <- err }(req)
	select {
	case <-begin:
	case e := <-failure:
		t.Fatalf("preview failed: %v", e)
	case <-time.After(5 * time.Second):
		t.Fatal("preview did not start")
	}
	req.Text = "来自另一窗口的修订"
	current := f.do(t, req).Preview
	close(release)
	require.ErrorIs(t, <-failure, ErrChatConflict)
	w := f.do(t, ChatRequest{Action: "confirm", Token: current.Token})
	require.Len(t, w.Conclusions, 1)
	require.Equal(t, req.Text, w.Conclusions[0].Text)
}

func TestChatPublicEvidenceAndRetraction(t *testing.T) {
	env, id, now := publicFixture(t)
	bindChatSpeech(env, 2, 3)
	public := models.ExpertPublicSource{ExpertID: id, Kind: "authored", Status: "active", Title: "图书馆与读者", URL: originalPage, Topic: "公共阅读", Quote: "我们应该让每位读者都能使用图书馆。", PublishedAt: "2025-08-19", CheckedAt: *now, Anchor: publicIdentity{Name: "林澄", Key: "江南书院"}.fingerprint()}
	require.NoError(t, env.db.Create(&public).Error)
	env.svc.WithChatGenerator(chatGeneratorFunc(func(_ context.Context, prompt string) (string, error) {
		require.Contains(t, prompt, public.Quote)
		return "赞成公共阅读 [1]", nil
	}))
	w, err := env.svc.Chat(t.Context(), "alice", id, ChatRequest{Action: "ask", Topic: "公共阅读", Question: "他对于公共阅读怎么说？"})
	require.NoError(t, err)
	turn := w.Threads[0].Turns[0]
	require.Len(t, turn.Sources, 1)
	require.Equal(t, "public", turn.Sources[0].Kind)
	require.Equal(t, public.ID, turn.Sources[0].PublicID)
	require.Equal(t, public.URL, turn.Sources[0].URL)
	local, err := env.svc.PersonaSources(t.Context(), id, "这集发生什么", 2)
	require.NoError(t, err)
	require.Len(t, local, 1)
	require.Equal(t, "podcast", local[0].Kind)
	require.NoError(t, env.db.Model(&public).Update("status", "retired").Error)
	require.False(t, env.svc.ChatSourcesCurrent(t.Context(), id, turn.Sources))
	w, err = env.svc.Chat(t.Context(), "alice", id, ChatRequest{})
	require.NoError(t, err)
	require.True(t, w.Threads[0].Turns[0].Stale)
	require.Empty(t, w.Threads[0].Turns[0].Sources)
}

func TestChatSubscriptionSelection(t *testing.T) {
	g := &SubscriptionChat{WorkRoot: t.TempDir()}
	called := 0
	ctx := airouting.WithTask(t.Context(), airouting.Task{ID: "chat", Authorized: func() bool { return true }, Dispatch: func(_ context.Context, step airouting.Step) (airouting.Outcome, error) {
		called++
		require.Equal(t, "chat/response", step.ID)
		require.True(t, step.Persona)
		if called == 1 {
			require.Equal(t, "quick", string(step.Input.Selection.ID))
		} else {
			require.Equal(t, "standard", string(step.Input.Selection.ID))
		}
		require.NotNil(t, step.Input.ToolRestriction)
		require.Empty(t, step.Input.ToolRestriction.Allowed)
		var out airouting.Outcome
		out.Data = []byte(`{"text":"测试"}`)
		return out, nil
	}})
	text, err := g.Generate(ctx, "只用测试数据")
	require.NoError(t, err)
	require.Equal(t, "测试", text)
	_, err = g.Generate(WithChatSelection(ctx, codexruntime.Selection{ID: "standard"}), "单集档位")
	require.NoError(t, err)
	require.Equal(t, 2, called)
}

func TestChatNoSubscriptionFallbackAfterFailedDispatch(t *testing.T) {
	g := &SubscriptionChat{WorkRoot: t.TempDir()}
	failed := errors.New("subscription stopped")
	called := 0
	ctx := airouting.WithTask(t.Context(), airouting.Task{ID: "chat", Authorized: func() bool { return true }, Dispatch: func(_ context.Context, _ airouting.Step) (airouting.Outcome, error) {
		called++
		return airouting.Outcome{}, failed
	}})
	_, err := g.Generate(ctx, "test")
	require.ErrorIs(t, err, failed)
	require.Equal(t, 1, called)
}

type chatPollingPeople struct {
	PeopleSource
	entered   chan struct{}
	returned  chan struct{}
	cancelled bool
}

func (p *chatPollingPeople) ReliableSpeech(ctx Ctx, episodeID, personID uint) ([]personidentity.AttributionFact, error) {
	if p.entered != nil {
		close(p.entered)
		p.entered = nil
		<-p.returned
		select {
		case <-ctx.Done():
			p.cancelled = true
		case <-time.After(40 * time.Millisecond):
		}
	}
	return p.PeopleSource.ReliableSpeech(ctx, episodeID, personID)
}

func TestChatCompletingModelDoesNotInterruptPendingEvidenceRead(t *testing.T) {
	f := newChatFixture(t)
	sources, err := f.svc.ChatSources(t.Context(), f.id, "", "", 0, time.Time{})
	require.NoError(t, err)
	entered, returned := make(chan struct{}), make(chan struct{})
	people := &chatPollingPeople{PeopleSource: f.people, entered: entered, returned: returned}
	f.svc.people = people
	f.svc.WithChatGenerator(chatGeneratorFunc(func(ctx context.Context, _ string) (string, error) {
		defer close(returned)
		select {
		case <-entered:
			return "核对 [1]", nil
		case <-time.After(5 * time.Second):
			return "", errors.New("poll did not start")
		}
	}))
	_, err = f.svc.generate(t.Context(), f.id, "test", sources)
	require.NoError(t, err)
	require.False(t, people.cancelled)
}

func TestChatFollowUpCutoffAndMultipleYears(t *testing.T) {
	f := newChatFixture(t)
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id=?", 2).Update("published_date", time.Date(2023, 5, 1, 0, 0, 0, 0, time.Local)).Error)
	w := f.do(t, ChatRequest{Action: "ask", Question: "截至2022年底，他怎么看扩招？"})
	require.Empty(t, w.Threads[0].Turns[0].Sources)
	w = f.do(t, ChatRequest{Action: "ask", ThreadID: w.ActiveThread, Question: "那他当时为什么这么说？"})
	require.Empty(t, w.Threads[0].Turns[1].Sources)
	w = f.do(t, ChatRequest{Action: "ask", ThreadID: w.ActiveThread, Question: "到现在呢？"})
	require.NotEmpty(t, w.Threads[0].Turns[2].Sources)
	require.Equal(t, 2024, chatBefore("比较2021年和2024年的工作").Year())
	require.Equal(t, 2020, chatBefore("2021年之前的工作").Year())
	require.True(t, chatBefore("2021年之后的工作").IsZero())
}

func TestChatRejectsWrongOrUnboundAttribution(t *testing.T) {
	f := newChatFixture(t)
	original := f.people.speech["2:3"][0]
	other := uint(9)
	for _, change := range []func(*personidentity.AttributionFact){
		func(v *personidentity.AttributionFact) { v.PersonID = nil },
		func(v *personidentity.AttributionFact) { v.PersonID = &other },
		func(v *personidentity.AttributionFact) { v.EpisodeID = other },
		func(v *personidentity.AttributionFact) { v.SourceVersion = "artifact-2" },
		func(v *personidentity.AttributionFact) { v.Status = personidentity.StatusPending },
		func(v *personidentity.AttributionFact) { v.Current = false },
	} {
		changed := original
		change(&changed)
		f.setSpeech(2, 3, changed)
		got, err := f.svc.PersonaSources(t.Context(), f.id, "怎么扩招", 2)
		require.NoError(t, err)
		require.Empty(t, got)
	}
	f.setSpeech(2, 3, original)
	require.NoError(t, f.db.Where("expert_id = ?", f.id).Delete(&models.ExpertStatement{}).Error)
	got, err := f.svc.PersonaSources(t.Context(), f.id, "怎么扩招", 2)
	require.NoError(t, err)
	require.Len(t, got, 1)
}

func TestChatReopensLastConversationWithoutCrossingExperts(t *testing.T) {
	f := newChatFixture(t)
	first := f.start(t)
	second := f.do(t, ChatRequest{Action: "ask", Question: "另一个讨论"}).ActiveThread
	require.NotEqual(t, first.ID, second)
	f.do(t, ChatRequest{Action: "ask", Question: "那成本呢？", ThreadID: first.ID})
	require.Equal(t, first.ID, f.do(t, ChatRequest{}).ActiveThread)
	w := f.do(t, ChatRequest{Action: "ask", Question: "我想把刚才关于成本的讨论沉淀下来", ThreadID: first.ID})
	require.NotNil(t, w.Preview)
	require.Len(t, w.Preview.TurnIDs, 2)
	require.Empty(t, w.Conclusions)
	keep := false
	f.do(t, ChatRequest{Action: "delete_thread", ThreadID: first.ID, KeepConclusions: &keep})
	w = f.do(t, ChatRequest{})
	require.NotEqual(t, first.ID, w.ActiveThread)
	require.Nil(t, w.Preview)
	require.Len(t, w.Threads, 1)
	require.Equal(t, second, w.Threads[0].ID)
}

func TestChatTimeRangeIgnoresDatesInSelection(t *testing.T) {
	f := newChatFixture(t)
	may := time.Date(2023, 5, 1, 0, 0, 0, 0, time.Local)
	january := time.Date(2024, 1, 1, 0, 0, 0, 0, time.Local)
	// 同一绝对时刻在洛杉矶是 4 月 30 日，在上海是 5 月 1 日。
	instant := time.Date(2023, 5, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		published time.Time
		question  string
		included  bool
	}{
		{may, "从2023年以来，他怎么看待扩招？", true},
		{may, "2023年以后，他怎么看待扩招？", false},
		{may.Add(-time.Second), "截至2023年4月底的说法", true},
		{may, "2023年4月底前的说法", false},
		{may, "从2023年5月1日以来，他怎么看待扩招？", true},
		{may.Add(-time.Second), "从2023年5月1日以来，他怎么看待扩招？", false},
		{may.AddDate(0, 0, 1).Add(-time.Second), "截至2023年5月1日，他怎么看待扩招？", true},
		{may.AddDate(0, 0, 1), "截至2023年5月1日，他怎么看待扩招？", false},
		{january.Add(-time.Second), "截至2023年，他怎么看待扩招？", true},
		{january, "截至2023年，他怎么看待扩招？", false},
		{instant, "截至2023年4月，他怎么看待扩招？", instant.Local().Month() == time.April},
		{may, "为什么？\n本集选段（仅作问题背景） 在2020年", true},
	} {
		require.NoError(t, f.db.Model(&models.Episode{}).Where("id=?", 2).Update("published_date", tc.published).Error)
		for _, scope := range []uint{0, 2} {
			got, err := f.svc.PersonaSources(t.Context(), f.id, tc.question, scope)
			require.NoError(t, err)
			if !tc.included {
				require.Empty(t, got, tc.question)
				continue
			}
			require.Len(t, got, 2, tc.question)
			for _, src := range got {
				require.Equal(t, uint(2), src.EpisodeID)
				require.Equal(t, uint(3), src.PersonID)
				require.Equal(t, tc.published.Format(time.RFC3339), src.PublishedAt)
			}
			require.ElementsMatch(t, []string{"我认为验证需求之前不要急着扩招。", "很多公司把工程效率误解为人数问题。"}, []string{got[0].Quote, got[1].Quote})
		}
	}
}

func TestChatWithdrawalCheckMustSucceedBeforeServingOriginalSpeech(t *testing.T) {
	f := newChatFixture(t)
	ev, err := f.svc.chatEvidence(t.Context(), f.id, 2)
	require.NoError(t, err)
	require.NotEmpty(t, ev.sources)
	require.NoError(t, f.db.Exec("ALTER TABLE expert_statements RENAME TO unavailable_statements").Error)
	require.False(t, f.svc.ChatSourcesCurrent(t.Context(), f.id, ev.sources))
	_, err = f.svc.PersonaSources(t.Context(), f.id, "扩张", 2)
	require.Error(t, err)
}

func TestChatOneQuoteCanCompareOptionsButNotSeparateInterviews(t *testing.T) {
	f := newChatFixture(t)
	f.setSpeech(2, 3, fact(1, 0, "和线下培训相比，我更愿意做线上课程。"))
	bindChatSpeech(f.testEnv, 2, 3)
	for _, q := range []struct {
		question  string
		needsMore bool
	}{
		{"他如何比较线上和线下培训？", false},
		{"本期谈的线上和线下培训分别指什么？", false},
		{"本集里这两种方式有什么不同？", false},
		{"本期与上期分别谈到了什么？", true},
		{"对比本期和上一集的培训方案", true},
		{"对比本期和往期的看法", true},
		{"本次节目谈到的两种方案分别指什么？", false},
		{"对比本期和上次访谈", true},
		{"本次节目和此前的访谈分别谈了什么？", true},
		{"与之前相比，他对线下培训的看法有什么不同？", true},
		{"对比两次采访，他都谈到了线上课程吗？", true},
	} {
		answer, _, err := f.svc.AnswerPersona(t.Context(), f.id, q.question, 0)
		require.NoError(t, err)
		require.Equal(t, q.needsMore, strings.Contains(answer, "独立原文不足"))
	}
}

func TestChatFirsthandChangeRemainsVerbatim(t *testing.T) {
	f := newChatFixture(t)
	const text = "我以前只做线下，现在也开了线上课。"
	f.setSpeech(2, 3, fact(1, 0, text))
	bindChatSpeech(f.testEnv, 2, 3)
	answer, sources, err := f.svc.AnswerPersona(t.Context(), f.id, "对比两期，授课方式如何变化？", 0)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	require.Contains(t, answer, text)
	require.Contains(t, answer, "无法据此推断跨期变化")
	require.NotContains(t, answer, "仅供当轮")
}

// A simple stance check is still a factual question in simulation mode.
// Section labels and invented caveats can make the entire response unverifiable.
func TestSimulationAnswersGroundedQuestionsWithoutInventingHypotheses(t *testing.T) {
	env, _ := extractTestEnv(t)
	const quote = "此前我反对临时搬迁，现在我支持临时搬迁。"
	env.setSpeech(2, 3, fact(4, 40000, quote))
	bindChatSpeech(env, 2, 3)
	expert, err := env.svc.Create(t.Context(), CreateRequest{DisplayName: "案例甲", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
	require.NoError(t, err)
	env.svc.WithChatGenerator(chatGeneratorFunc(func(_ context.Context, p string) (string, error) {
		require.Contains(t, p, "核对态度、事实或前后变化")
		require.Contains(t, p, "保留完整语境")
		require.NotContains(t, p, "先交代依据，再明确写出假设")
		return "此前我反对临时搬迁，现在我支持临时搬迁[1]。", nil
	}))
	answer, sources, err := env.svc.AnswerPersona(t.Context(), expert.ID, "他现在反对临时搬迁吗？", 0)
	require.NoError(t, err)
	require.Contains(t, answer, "现在我支持临时搬迁[1]")
	require.NotContains(t, answer, "暂时无法核对")
	require.Len(t, sources, 1)
	require.Equal(t, quote, sources[0].Quote)

	env.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) {
		return "他现在反对临时搬迁[1]。", nil
	}))
	for _, scope := range []uint{0, 2} {
		answer, sources, err = env.svc.AnswerPersona(t.Context(), expert.ID, "他现在反对临时搬迁吗？", scope)
		require.NoError(t, err)
		require.NotContains(t, answer, "他现在反对临时搬迁")
		require.Contains(t, answer, "暂时无法核对")
		require.Len(t, sources, 1)
	}
}

func TestExpertClaimNeedsItsOwnEvidence(t *testing.T) {
	f := newChatFixture(t)
	ctx := t.Context()
	var row models.ExpertStatement
	require.NoError(t, f.db.First(&row).Error)
	_, err := f.svc.WithdrawStatement(ctx, f.id, row.ID, "撤销后核查引用")
	require.NoError(t, err)
	const bogus = "验证需求之前应该立刻全面扩招 [1]。"
	const accurate = "很多公司把工程效率误解为人数问题 [1]。"
	for _, scope := range []uint{0, 2} {
		for _, reply := range []string{
			bogus,
			"很多公司把人数翻倍就应该立刻全面扩招 [1]。",
			"很多公司把工程效率误解为人数问题，所以应该立刻全面扩招 [1]。",
			accurate,
		} {
			f.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return reply, nil }))
			answer, sources, err := f.svc.AnswerPersona(ctx, f.id, "他怎么看工程效率？", scope)
			require.NoError(t, err)
			require.Len(t, sources, 1)
			require.Equal(t, 9, sources[0].FragmentOrder)
			require.NotContains(t, answer, "立刻全面扩招")
			if reply == accurate {
				require.Contains(t, answer, accurate)
			} else {
				require.Contains(t, answer, "暂时无法核对")
			}
		}
	}
}

func TestExpertExcerptRetainsContext(t *testing.T) {
	require.False(t, expertClaimSupported("我不赞成加班。", "赞成加班", "。"))
	require.False(t, expertClaimSupported("如果订单增长才考虑扩招。", "考虑扩招", "。"))
	require.True(t, expertClaimSupported("我不赞成加班。", "“我不赞成加班”", "。"))
}

func TestExpertCompleteMixedPolarityExcerpt(t *testing.T) {
	sources := []ChatSource{{Quote: "我不赞成加班，但支持提高效率。"}}
	require.True(t, answerSupported("我不赞成加班，但支持提高效率[1]。", sources))
	require.False(t, answerSupported("赞成加班，但支持提高效率[1]。", sources))
}
func TestExpertExplicitSimulationKeepsFactsSeparate(t *testing.T) {
	f := newChatFixture(t)
	const evidence = "我认为验证需求之前不要急着扩招 [1]。"
	const projection = "假设：需求已经稳定。\n推演：可以考虑先试招一人。\n不确定性：还要看预算。"
	for _, tc := range []struct {
		question, reply string
		allow           bool
	}{
		{"请模拟决策，应该如何招聘？", evidence + "\n" + projection, true},
		{"请模拟决策，应该如何招聘？", evidence + "\n假设：需求稳定。\n推演：他认为应该马上全面扩招。\n不确定性：预算未知。", false},
		{"他如何看扩招？", evidence + "\n" + projection, false},
		{"请模拟决策，应该如何招聘？", "应该马上全面扩招 [1]。\n" + projection, false},
		{"请模拟决策，应该如何招聘？", evidence + "\n假设：应该马上全面扩招 [1]。", false},
	} {
		f.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return tc.reply, nil }))
		answer, _, err := f.svc.AnswerPersona(t.Context(), f.id, tc.question, 2)
		require.NoError(t, err)
		require.Equal(t, tc.allow, strings.Contains(answer, projection), tc.question)
		require.NotContains(t, answer, "马上全面扩招")
	}
}
