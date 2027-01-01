package experts

import (
	"context"
	"testing"
	"time"

	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"

	"github.com/stretchr/testify/require"
)

func TestWithdrawalMixedSpeechAcrossTimelineAndAnswers(t *testing.T) {
	const original = "在需求验证之前不要急着扩招。"
	const second = "第二轮试验只测试渠道。"
	const third = "每个月审查现金流。"
	for _, stage := range []string{"added emphasis", "combined emphasis", "punctuation changed", "order changed", "full passage", "same quote twice", "partial extraction"} {
		t.Run(stage, func(t *testing.T) {
			env, ext := extractTestEnv(t)
			expert, err := env.svc.Create(t.Context(), CreateRequest{DisplayName: "李四", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
			require.NoError(t, err)
			speech := "我认为" + original + second + third
			env.setSpeech(2, 3, fact(4, 40000, speech))
			bindChatSpeech(env, 2, 3)
			ext.outputs = append(ext.outputs, statementOutput("用工", original, original, []int{4}))
			_, err = env.svc.ExtractStatements(t.Context(), expert.ID, 2)
			require.NoError(t, err)
			var record models.ExpertStatement
			require.NoError(t, env.db.Where("expert_id=?", expert.ID).First(&record).Error)
			_, err = env.svc.WithdrawStatement(t.Context(), expert.ID, record.ID, "归纳有误")
			require.NoError(t, err)
			switch stage {
			case "added emphasis", "combined emphasis":
				correctedSpeech := "在需求验证之前千万不要急着扩招。"
				if stage == "combined emphasis" {
					correctedSpeech = "在需求验证之前千万不要太急着扩招。"
				}
				env.setSpeech(2, 3, fact(4, 40000, "我认为"+correctedSpeech))
				ext.outputs = append(ext.outputs, statementOutput("用工", "验证需求前不应急于扩招。", correctedSpeech, []int{4}))
				timeline, err := env.svc.RebuildStatements(t.Context(), expert.ID)
				require.NoError(t, err)
				require.Empty(t, timeline.Topics)
			case "punctuation changed":
				env.setSpeech(2, 3, fact(4, 40000, "我认为在需求验证之前，不要急着扩招！"))
			case "order changed":
				require.NoError(t, env.db.Model(&record).Update("source_version", "prior").Error)
				env.setSpeech(2, 3, fact(12, 40000, "我认为在需求验证之前不要急着扩招！"))
			case "partial extraction":
				ext.outputs = append(ext.outputs, statementOutput("渠道", second, second, []int{4}))
				env.setSpeech(2, 3, fact(4, 40000, speech+"另有说明。"))
				current, e := env.svc.RebuildStatements(t.Context(), expert.ID)
				require.NoError(t, e)
				require.Len(t, current.Topics, 1)
				require.Len(t, current.Topics[0].Statements, 1)
				require.Equal(t, second, current.Topics[0].Statements[0].Quote)
			case "full passage", "same quote twice":
				out := statementOutput("用工", "在需求验证之前不要急着扩招。", speech, []int{4})
				for _, independent := range []string{second, third} {
					cite := independent
					if stage == "full passage" {
						cite = speech
					}
					out.Statements = append(out.Statements, statementOutput("独立意见", independent, cite, []int{4}).Statements...)
				}
				ext.outputs = append(ext.outputs, out)
				env.setSpeech(2, 3, fact(4, 40000, speech+"此外另有说明。"))
			}
			bindChatSpeech(env, 2, 3)
			if stage == "full passage" || stage == "same quote twice" {
				after, e := env.svc.RebuildStatements(t.Context(), expert.ID)
				require.NoError(t, e)
				require.Len(t, after.Topics, 1)
				require.Len(t, after.Topics[0].Statements, 2)
				for _, st := range after.Topics[0].Statements {
					require.NotContains(t, st.Quote, "扩招")
				}
			}
			for _, scope := range []uint{0, 2} {
				sources, e := env.svc.PersonaSources(t.Context(), expert.ID, "扩招和渠道、现金流分别怎么看？", scope)
				require.NoError(t, e)
				var quotes []string
				for _, x := range sources {
					require.NotContains(t, x.Quote, "扩招")
					require.Equal(t, uint(2), x.EpisodeID)
					quotes = append(quotes, x.Quote)
				}
				if stage == "partial extraction" {
					require.True(t, env.svc.ChatSourcesCurrent(t.Context(), expert.ID, sources))
					env.svc.WithChatGenerator(chatGeneratorFunc(func(_ context.Context, prompt string) (string, error) {
						require.NotContains(t, prompt, "扩招")
						require.Contains(t, prompt, third)
						return third + " [1]。", nil
					}))
					answer, refs, e := env.svc.AnswerPersona(t.Context(), expert.ID, "现金流", scope)
					require.NoError(t, e)
					require.Contains(t, answer, "现金流")
					require.NotEmpty(t, refs)
					require.Equal(t, third, refs[0].Quote)
					for _, ref := range sources {
						require.Contains(t, ref.URL, "fragment=4")
						if ref.Quote == second {
							require.Equal(t, "渠道", ref.Topic)
						} else {
							require.Empty(t, ref.Topic)
						}
					}
				}
				if stage == "full passage" || stage == "same quote twice" || stage == "partial extraction" {
					require.ElementsMatch(t, []string{second, third}, quotes)
				} else {
					require.Empty(t, quotes)
				}
			}
			var row models.ExpertStatement
			require.NoError(t, env.db.First(&row, record.ID).Error)
			require.Equal(t, models.ExpertStatementWithdrawn, row.Status)
			require.Equal(t, original, row.Quote)
		})
	}
}

func TestWithdrawalResizedOnBothSides(t *testing.T) {
	old := models.ExpertStatement{ExpertID: 1, EpisodeID: 2, PersonID: 3, SourceVersion: "stable", FragmentOrders: "[4]", Statement: "扩招前先做验证。", Quote: "我认为在没有验证需求前不能扩大团队"}
	next := old
	next.Quote = "在没有验证需求前不能扩大团队，还得先看市场。"
	next.Statement = "在没有验证需求前不能扩大团队。"
	require.True(t, withdrawnClaim([]models.ExpertStatement{old}, next))
	next.Quote = "目前没有证据表明团队不能扩大。"
	next.Statement = next.Quote
	require.False(t, withdrawnClaim([]models.ExpertStatement{old}, next))
}

func TestWithdrawalDoesNotHideAnotherSentenceInsideAnOldQuote(t *testing.T) {
	const first = "我要先核对预算。"
	const second = "我们也应该核实需求。"
	retired := models.ExpertStatement{ExpertID: 1, EpisodeID: 2, PersonID: 3, SourceVersion: "v1", FragmentOrders: "[2]", Quote: first + second, Statement: first}
	replacement := retired
	replacement.Quote = second
	replacement.Statement = second
	next, visible := statementAfterWithdrawals([]models.ExpertStatement{retired}, replacement)
	require.True(t, visible)
	require.Equal(t, second, next.Quote)
	replacement.Quote = first
	replacement.Statement = "我要先核对预算。"
	_, visible = statementAfterWithdrawals([]models.ExpertStatement{retired}, replacement)
	require.False(t, visible)
}

func TestWithdrawalAndHistoryAreOneDecision(t *testing.T) {
	for _, operation := range []string{"cancelled", "no longer current", "history write interrupted", "double submit", "stale restore"} {
		t.Run(operation, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			env, ext := extractTestEnv(t)
			id := prepareExtractedExpert(t, env, ext)
			var row models.ExpertStatement
			require.NoError(t, env.db.First(&row).Error)
			count := func() int64 {
				var n int64
				require.NoError(t, env.db.Model(&models.ExpertOperation{}).Where("expert_id=? AND kind=?", id, models.ExpertOperationWithdrawStatement).Count(&n).Error)
				return n
			}
			switch operation {
			case "cancelled":
				stop()
			case "no longer current":
				require.NoError(t, env.db.Exec("CREATE TRIGGER no_current BEFORE UPDATE OF status ON expert_statements BEGIN SELECT RAISE(IGNORE); END").Error)
			case "history write interrupted":
				require.NoError(t, env.db.Exec("CREATE TRIGGER no_history BEFORE INSERT ON expert_operations BEGIN SELECT RAISE(ABORT,'interrupted'); END").Error)
			case "stale restore":
				require.NoError(t, env.db.Model(&row).Update("status", models.ExpertStatementStale).Error)
				_, err := env.svc.RestoreStatement(ctx, id, row.ID)
				require.ErrorIs(t, err, ErrSourcesChanged)
				require.NoError(t, env.db.First(&row, row.ID).Error)
				require.Equal(t, models.ExpertStatementStale, row.Status)
				return
			}
			_, err := env.svc.WithdrawStatement(ctx, id, row.ID, "不准确")
			if operation == "double submit" {
				require.NoError(t, err)
				_, err = env.svc.WithdrawStatement(ctx, id, row.ID, "重复确认")
				require.ErrorIs(t, err, ErrSourcesChanged)
				require.EqualValues(t, 1, count())
				require.NoError(t, env.db.First(&row, row.ID).Error)
				require.Equal(t, "不准确", row.WithdrawnReason)
				_, err = env.svc.RestoreStatement(ctx, id, row.ID)
				require.NoError(t, err)
				_, err = env.svc.RestoreStatement(ctx, id, row.ID)
				require.ErrorIs(t, err, ErrSourcesChanged)
				return
			}
			require.Error(t, err)
			require.Zero(t, count())
			require.NoError(t, env.db.First(&row, row.ID).Error)
			require.Equal(t, models.ExpertStatementActive, row.Status)
			require.Empty(t, row.WithdrawnReason)
		})
	}
}

// Hold a real rebuild at its generator boundary. Other requests can store
// personal conclusions, reject the stale split preview and withdraw evidence.
type pendingRebuild802 struct {
	started chan struct{}
	resume  chan struct{}
	output  ExtractOutput
}

func (p pendingRebuild802) Extract(ctx context.Context, _ ExtractInput) (ExtractOutput, error) {
	close(p.started)
	select {
	case <-ctx.Done():
		return ExtractOutput{}, ctx.Err()
	case <-p.resume:
		return p.output, nil
	}
}

func TestUndoSplitRacingRebuildKeepsPrivateConclusionAndWithdrawal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	env, ext := extractTestEnv(t)
	other := personView(8, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 3, "artifact-1", other)
	old, err := env.svc.Create(ctx, CreateRequest{DisplayName: "李四", Appearances: env.reviewed(t, AppearanceSeed{EpisodeID: 2, PersonID: 3}, AppearanceSeed{EpisodeID: 3, PersonID: 8})})
	require.NoError(t, err)
	var move models.ExpertAppearance
	require.NoError(t, env.db.First(&move, "expert_id=? AND episode_id=?", old.ID, 2).Error)
	_, err = env.svc.Split(ctx, old.ID, SplitRequest{AppearanceIDs: []uint{move.ID}, NewExpert: &CreateRequest{DisplayName: "另一个李四"}})
	require.NoError(t, err)
	require.NoError(t, env.db.First(&move, move.ID).Error)
	require.NotEqual(t, old.ID, move.ExpertID)
	id := move.ExpertID
	undo, err := env.svc.PreviewUndo(ctx, old.ID)
	require.NoError(t, err)
	require.NotNil(t, undo.Operation)
	require.False(t, undo.Blocked)
	first, second := "验证需求之前不要急着扩招。", "每个月审查现金流。"
	env.setSpeech(2, 3, fact(4, 40000, "我认为"+first))
	bindChatSpeech(env, 2, 3)
	ext.outputs = append(ext.outputs, statementOutput("扩张节奏", first, first, []int{4}))
	_, err = env.svc.ExtractStatements(ctx, id, 2)
	require.NoError(t, err)
	var original models.ExpertStatement
	require.NoError(t, env.db.First(&original, "expert_id=?", id).Error)
	env.svc.WithChatGenerator(chatGeneratorFunc(func(_ context.Context, _ string) (string, error) { return "先核对原话 [1]。", nil }))
	fixture := chatFixture{testEnv: env, id: id}
	thread := fixture.start(t)
	require.NotEmpty(t, thread.Turns[0].Sources)
	const private = "我的原决定：我会先核对内部预算。"
	draft := fixture.do(t, ChatRequest{Action: "preview", ThreadID: thread.ID, TurnIDs: []string{thread.Turns[0].ID}, Attribution: "personal", Text: private}).Preview
	require.NotNil(t, draft)
	saved := fixture.do(t, ChatRequest{Action: "confirm", Token: draft.Token})
	require.Len(t, saved.Conclusions, 1)
	require.Equal(t, private, saved.Conclusions[0].Text)
	full := "我认为" + first + second
	env.setSpeech(2, 3, fact(4, 40000, full))
	bindChatSpeech(env, 2, 3)
	out := statementOutput("人员节奏", first, full, []int{4})
	out.Statements = append(out.Statements, statementOutput("资金计划", second, full, []int{4}).Statements...)
	work := pendingRebuild802{started: make(chan struct{}), resume: make(chan struct{}), output: out}
	env.svc.WithStatementExtractor(work)
	done := make(chan error, 1)
	go func() { _, err := env.svc.RebuildStatements(ctx, id); done <- err }()
	select {
	case <-work.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err = env.svc.Undo(ctx, old.ID, undo.Operation.ID)
	require.ErrorIs(t, err, ErrSourcesChanged)
	_, err = env.svc.WithdrawStatement(ctx, id, original.ID, "重新核对")
	require.NoError(t, err)
	close(work.resume)
	require.NoError(t, <-done)
	after, err := env.svc.Timeline(ctx, id)
	require.NoError(t, err)
	require.Len(t, after.Topics, 1)
	require.Len(t, after.Topics[0].Statements, 1)
	require.Equal(t, second, after.Topics[0].Statements[0].Quote)
	for _, scope := range []uint{0, 2} {
		refs, err := env.svc.PersonaSources(ctx, id, "扩招与现金流", scope)
		require.NoError(t, err)
		require.Len(t, refs, 1)
		require.Equal(t, second, refs[0].Quote)
		require.Equal(t, uint(2), refs[0].EpisodeID)
		require.Equal(t, uint(3), refs[0].PersonID)
		require.Equal(t, 4, refs[0].FragmentOrder)
		require.False(t, env.svc.ChatSourcesCurrent(ctx, id, thread.Turns[0].Sources))
		env.svc.WithChatGenerator(chatGeneratorFunc(func(_ context.Context, prompt string) (string, error) {
			require.NotContains(t, prompt, private)
			require.NotContains(t, prompt, "急着扩招")
			return second + " [1]。", nil
		}))
		ans, sources, err := env.svc.AnswerPersona(ctx, id, "资金如何管？", scope)
		require.NoError(t, err)
		require.Len(t, sources, 1)
		require.Contains(t, ans, "每个月审查现金流")
		require.NotContains(t, ans, "扩招")
	}
	state := fixture.do(t, ChatRequest{})
	require.Len(t, state.Conclusions, 1)
	require.Equal(t, private, state.Conclusions[0].Text)
	require.Equal(t, saved.Conclusions[0].Revision, state.Conclusions[0].Revision)
	require.True(t, state.Conclusions[0].Stale)
	require.Empty(t, state.Conclusions[0].Sources)
	require.True(t, state.Threads[0].Turns[0].Stale)
	require.Empty(t, state.Threads[0].Turns[0].Sources)
	otherView, err := env.svc.Chat(ctx, "bob", id, ChatRequest{})
	require.NoError(t, err)
	require.Empty(t, otherView.Conclusions)
	require.NoError(t, env.db.First(&move, move.ID).Error)
	require.Equal(t, id, move.ExpertID)
}

func TestWithdrawalPreservesIndependentOriginalWithoutExtractedHint(t *testing.T) {
	const first = "验证需求之前不要急着扩招。"
	const second = "我建议每周核对库存数量。"
	for _, tc := range []struct {
		name, speech, want string
	}{
		{"separate", "我认为" + first + second, second},
		{"separate before", second + "我认为" + first, second},
		{"same sentence", "我认为验证需求之前不要急着扩招，而且" + second, ""},
		{"repeated", first + second + "我认为" + first, ""},
		{"reported speech", "对方说：“" + first + second + "”", ""},
		{"no source position", first + second, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := newChatFixture(t)
			f.setSpeech(2, 3, fact(4, 40_000, tc.speech))
			bindChatSpeech(f.testEnv, 2, 3)
			var old models.ExpertStatement
			require.NoError(t, f.db.First(&old).Error)
			if tc.name == "no source position" {
				require.NoError(t, f.db.Model(&old).Update("fragment_orders", "[]").Error)
			}
			before, err := f.svc.PersonaSources(ctx, f.id, "库存数量", 2)
			require.NoError(t, err)
			require.Len(t, before, 1)
			after, err := f.svc.WithdrawStatement(ctx, f.id, old.ID, "不是本人观点")
			require.NoError(t, err)
			require.Empty(t, after.Topics)
			require.False(t, f.svc.ChatSourcesCurrent(ctx, f.id, before))
			for _, scope := range []uint{0, 2} {
				refs, err := f.svc.PersonaSources(ctx, f.id, "库存数量", scope)
				require.NoError(t, err)
				for _, src := range refs {
					require.NotContains(t, src.Quote, "扩招")
				}
				if tc.want == "" {
					require.Empty(t, refs)
					continue
				}
				require.NotEmpty(t, refs)
				require.Equal(t, tc.want, refs[0].Quote)
				require.Contains(t, refs[0].URL, "source=artifact-1&fragment=4")
				require.True(t, f.svc.ChatSourcesCurrent(ctx, f.id, refs))
				f.svc.WithChatGenerator(chatGeneratorFunc(func(ctx context.Context, prompt string) (string, error) {
					require.NotContains(t, prompt, "扩招")
					require.Contains(t, prompt, second)
					return second + " [1]。", nil
				}))
				answer, cited, err := f.svc.AnswerPersona(ctx, f.id, "库存数量", scope)
				require.NoError(t, err)
				require.Contains(t, answer, "库存数量")
				require.NotContains(t, answer, "扩招")
				require.NotEmpty(t, cited)
				require.Equal(t, tc.want, cited[0].Quote)
			}
		})
	}
}

func TestWithdrawalSurvivesMinorTranscriptCorrection(t *testing.T) {
	const oldText = "在需求验证之前不要急着扩招。"
	old := models.ExpertStatement{ExpertID: 1, EpisodeID: 2, PersonID: 3, SourceVersion: "v1", FragmentOrders: "[4]", StartMS: 40000, Statement: oldText, Quote: oldText}
	removed := []models.ExpertStatement{old}
	for _, sample := range []struct {
		quote  string
		hidden bool
	}{
		{"在需求验证之前千万不要急着扩招。", true},
		{"在需求验证之前千万不要太急着扩招。", true},
		{"在需求验证之前千万别过于急着扩招。", true},
		{"在需求验证之前千万不要那么急着扩招。", true},
		{"在需求验证之前千万不要太急着降价。", false},
		{"在需求验证之前千万别过于急着降价。", false},
		{"在需求验证之前不要那么急着扩招。", true},
		{"在需求验证之前千万别急着扩招。", true},
		{"在需求验证之前别那么急着扩招。", true},
		{"在需求验证之前千万不要急着降价。", false},
		{"在需求验证之前千万要急着扩招。", false},
		{"在需求验证之前不要太急着扩招。", true},
		{"在需求验证之前不要过于急着扩招。", true},
		{"在需求验证之前别急着扩招。", true},
		{"在需求验证之前要急着扩招。", false},
		{"在需求验证之前不要急着降价。", false},
		// A narrower object inside the same literal quotation is ambiguous.
		// Preserve the existing hold until there is separate supporting speech.
		{"在需求验证之前不要急着扩招海外员工。", true},
		{"在需求验证之前不要急着招海外员工。", false},
		{"在需求验证之前不要急着开设分公司。", false},
	} {
		row := old
		row.Statement = "验证需求前不应急于扩招。"
		row.Quote = sample.quote
		require.Equal(t, sample.hidden, withdrawnClaim(removed, row), sample.quote)
		row.FragmentOrders = "[8]"
		row.StartMS = 90000
		require.False(t, withdrawnClaim(removed, row))
	}
}

func TestWithdrawalKeepsLaterReversalAndNamesake(t *testing.T) {
	ctx := t.Context()
	env, ext := extractTestEnv(t)
	const earlier = "验证需求之前不要急着扩招。"
	const later = "现在情况改变了，我支持扩大招募范围。"
	env.setSpeech(2, 3, fact(4, 40000, earlier), fact(5, 50000, later))
	bindChatSpeech(env, 2, 3)
	id := prepareExtractedExpert(t, env, ext)
	var row models.ExpertStatement
	require.NoError(t, env.db.Where("expert_id=?", id).First(&row).Error)
	_, err := env.svc.WithdrawStatement(ctx, id, row.ID, "归纳不当")
	require.NoError(t, err)
	refs, err := env.svc.PersonaSources(ctx, id, "招募", 2)
	require.NoError(t, err)
	require.Len(t, refs, 1)
	require.Equal(t, later, refs[0].Quote)
	require.Equal(t, 5, refs[0].FragmentOrder)

	env.seedEpisode(t, 7, "artifact-1", personView(8, "李四", personidentity.StatusConfirmed, 2, 0))
	env.setSpeech(7, 8, fact(4, 40000, earlier))
	bindChatSpeech(env, 7, 8)
	other, err := env.svc.Create(ctx, CreateRequest{DisplayName: "李四", Appearances: []AppearanceSeed{{EpisodeID: 7, PersonID: 8}}})
	require.NoError(t, err)
	require.NotEqual(t, id, other.ID)
	otherRefs, err := env.svc.PersonaSources(ctx, other.ID, "扩招", 0)
	require.NoError(t, err)
	require.Len(t, otherRefs, 1)
	require.Equal(t, earlier, otherRefs[0].Quote)
	require.Equal(t, uint(8), otherRefs[0].PersonID)
	require.False(t, env.svc.ChatSourcesCurrent(ctx, id, otherRefs))
}

func TestWithdrawalDoesNotRetryPartialHintsAsRawSpeech(t *testing.T) {
	const old = "在需求验证之前不要急着扩招。"
	const topic = "我认为每月应该复核预算。"
	const cash = "现金流需要单独检查。"
	const safe = "客服排班必须提前公布。"
	src := ChatSource{SourceVersion: "current", FragmentOrder: 4, EpisodeID: 2, PersonID: 3}
	removed := []models.ExpertStatement{{ExpertID: 1, EpisodeID: 2, PersonID: 3, Quote: old, Statement: old, SourceVersion: "current", FragmentOrders: "[4]"}}
	speech := old + topic + cash + safe
	hints := []models.ExpertStatement{{Quote: "每月应该复核预算。现金流需要单独"}}
	require.Equal(t, []string{safe}, independentSentences(src, speech, removed, hints))
	require.Empty(t, independentSentences(src, speech+topic+cash, removed, hints))
}
