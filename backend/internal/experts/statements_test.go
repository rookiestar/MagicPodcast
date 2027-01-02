package experts

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
)

// scriptedExtractor 可控的整理替身：先按序消费错误，再按序消费输出（两条独立序列）。
type scriptedExtractor struct {
	outputs  []ExtractOutput
	errs     []error
	calls    int
	errIndex int
	outIndex int
	inputs   []ExtractInput
}

func (s *scriptedExtractor) Extract(_ context.Context, in ExtractInput) (ExtractOutput, error) {
	s.calls++
	s.inputs = append(s.inputs, in)
	if s.errIndex < len(s.errs) {
		err := s.errs[s.errIndex]
		s.errIndex++
		return ExtractOutput{}, err
	}
	if s.outIndex < len(s.outputs) {
		out := s.outputs[s.outIndex]
		s.outIndex++
		return out, nil
	}
	return ExtractOutput{}, nil
}

func statementOutput(topic, statement, quote string, orders []int) ExtractOutput {
	// 与真实模型一致：整数数组的 JSON 编码。
	raw, err := json.Marshal(orders)
	if err != nil {
		panic(err)
	}
	return ExtractOutput{Statements: []ExtractedStatement{{
		Topic: topic, Kind: models.ExpertStatementViewpoint,
		Statement: statement, Quote: quote, FragOrdersRaw: json.RawMessage(raw),
	}}}
}

func extractTestEnv(t *testing.T) (*testEnv, *scriptedExtractor) {
	t.Helper()
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 2, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	env.setSpeech(2, 3,
		fact(4, 40_000, "我认为验证需求之前不要急着扩招。"),
		fact(9, 95_000, "很多公司把工程效率误解为人数问题。"),
	)
	ext := &scriptedExtractor{}
	env.svc.WithStatementExtractor(ext)
	return env, ext
}

// 建档 + 指纹一致的整理。
func prepareExtractedExpert(t *testing.T, env *testEnv, ext *scriptedExtractor) uint {
	t.Helper()
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)
	ext.outputs = append(ext.outputs, statementOutput("扩张节奏", "验证需求之前不要急着扩招，先小步验证。",
		"验证需求之前不要急着扩招。", []int{4}))
	_, err = env.svc.ExtractStatements(context.Background(), detail.ID, 2)
	require.NoError(t, err)
	return detail.ID
}

func TestExtractStatementsGrounding(t *testing.T) {
	env, ext := extractTestEnv(t)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)
	// 引文改写：未逐字出现 → 整理被拒绝且不落库。
	ext.outputs = append(ext.outputs, statementOutput("扩张节奏", "验证需求之前不要急着扩招。",
		"验证需求之前应该慢慢扩招。", []int{4}))
	_, err = env.svc.ExtractStatements(context.Background(), detail.ID, 2)
	require.ErrorIs(t, err, ErrStatementGrounding)
	timeline, err := env.svc.Timeline(context.Background(), detail.ID)
	require.NoError(t, err)
	require.Empty(t, timeline.Topics)
	require.Len(t, timeline.Extractions, 1)
	require.Equal(t, models.ExpertExtractionFailed, timeline.Extractions[0].Status)
	require.Contains(t, timeline.Extractions[0].LastError, "逐字定位")

	// 合法引文 → 落库并可读。
	ext.outputs = append(ext.outputs, statementOutput("扩张节奏", "验证需求之前不要急着扩招，先小步验证。",
		"验证需求之前不要急着扩招。", []int{4}))
	_, err = env.svc.ExtractStatements(context.Background(), detail.ID, 2)
	require.NoError(t, err)
	timeline, err = env.svc.Timeline(context.Background(), detail.ID)
	require.NoError(t, err)
	require.Len(t, timeline.Topics, 1)
	require.Equal(t, "扩张节奏", timeline.Topics[0].Topic)
	require.Len(t, timeline.Topics[0].Statements, 1)
	view := timeline.Topics[0].Statements[0]
	require.Equal(t, []int{4}, view.FragOrders)
	require.EqualValues(t, 40_000, view.StartMS)
	require.True(t, view.Valid)
	require.Equal(t, models.ExpertStatementActive, view.Status)
}

func TestExtractStatementsIdempotent(t *testing.T) {
	env, ext := extractTestEnv(t)
	expertID := prepareExtractedExpert(t, env, ext)
	callsBefore := ext.calls
	// 同指纹重跑：幂等跳过，不调用模型。
	_, err := env.svc.ExtractStatements(context.Background(), expertID, 2)
	require.NoError(t, err)
	require.Equal(t, callsBefore, ext.calls)
	timeline, err := env.svc.Timeline(context.Background(), expertID)
	require.NoError(t, err)
	require.Len(t, timeline.Topics[0].Statements, 1, "不重复落库")
}

func TestExtractFingerprintChangeMarksStaleAndRebuilds(t *testing.T) {
	env, ext := extractTestEnv(t)
	expertID := prepareExtractedExpert(t, env, ext)

	// 发言内容变化（换版/改判）→ stale，需要重算。
	env.setSpeech(2, 3,
		fact(4, 40_000, "我认为验证需求之前不要急着扩招，尤其是现金流紧的时候。"),
		fact(9, 95_000, "很多公司把工程效率误解为人数问题。"),
	)
	timeline, err := env.svc.Timeline(context.Background(), expertID)
	require.NoError(t, err)
	require.Len(t, timeline.Extractions, 1)
	require.True(t, timeline.Extractions[0].Stale)
	require.Equal(t, 1, timeline.NeedsRecompute)

	// 重建：只重算该出场；产出新版本。
	ext.outputs = append(ext.outputs, statementOutput("扩张节奏", "现金流紧张时更要小步验证需求。",
		"不要急着扩招，尤其是现金流紧的时候。", []int{4}))
	timeline, err = env.svc.RebuildStatements(context.Background(), expertID)
	require.NoError(t, err)
	require.Zero(t, timeline.NeedsRecompute)
	require.Len(t, timeline.Topics[0].Statements, 1)
	require.Contains(t, timeline.Topics[0].Statements[0].Statement, "现金流")
}

func TestRebuildPreservesUserWithdrawals(t *testing.T) {
	env, ext := extractTestEnv(t)
	expertID := prepareExtractedExpert(t, env, ext)
	timeline, err := env.svc.Timeline(context.Background(), expertID)
	require.NoError(t, err)
	statementID := timeline.Topics[0].Statements[0].ID

	timeline, err = env.svc.WithdrawStatement(context.Background(), expertID, statementID, "我不认同这条归纳")
	require.NoError(t, err)
	require.Empty(t, timeline.Topics, "撤销后观点退出时间线")

	// 重建不复活用户撤销的语句。
	ext.outputs = append(ext.outputs, statementOutput("扩张节奏", "验证需求之前不要急着扩招。",
		"验证需求之前不要急着扩招。", []int{4}))
	env.setSpeech(2, 3,
		fact(4, 40_000, "我认为验证需求之前不要急着扩招。尤其是在早期。"),
		fact(9, 95_000, "很多公司把工程效率误解为人数问题。"),
	)
	timeline, err = env.svc.RebuildStatements(context.Background(), expertID)
	require.NoError(t, err)
	require.Empty(t, timeline.Topics, "用户撤销的语句不得在重建中复活")

	// 恢复后重新可见。
	timeline, err = env.svc.RestoreStatement(context.Background(), expertID, statementID)
	require.NoError(t, err)
	require.NotEmpty(t, timeline.Topics)
	require.Len(t, timeline.Topics[0].Statements, 1, "恢复后重新可见")
}

func TestExtractionFailureThenResume(t *testing.T) {
	env, ext := extractTestEnv(t)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	ext.outputs = append(ext.outputs, statementOutput("扩张节奏", "验证需求之前不要急着扩招。",
		"验证需求之前不要急着扩招。", []int{4}))
	ext.errs = append(ext.errs, errors.New("runtime 超时"))
	_, err = env.svc.ExtractStatements(context.Background(), detail.ID, 2)
	require.Error(t, err)
	timeline, err := env.svc.Timeline(context.Background(), detail.ID)
	require.NoError(t, err)
	require.Equal(t, models.ExpertExtractionFailed, timeline.Extractions[0].Status)
	require.Contains(t, timeline.Extractions[0].LastError, "超时")

	// 恢复：重试成功。
	_, err = env.svc.ExtractStatements(context.Background(), detail.ID, 2)
	require.NoError(t, err)
	timeline, err = env.svc.Timeline(context.Background(), detail.ID)
	require.NoError(t, err)
	require.Equal(t, models.ExpertExtractionCompleted, timeline.Extractions[0].Status)
	require.Len(t, timeline.Topics, 1)
}

func TestInvalidFactsImmediateExitAndObserver(t *testing.T) {
	env, ext := extractTestEnv(t)
	_ = prepareExtractedExpert(t, env, ext)
	expertID := func() uint {
		list, err := env.svc.List(context.Background(), ListQuery{})
		require.NoError(t, err)
		require.NotEmpty(t, list.Items[0].LatestView)
		require.NotEmpty(t, list.TopicCounts)
		return list.Items[0].ID
	}()

	// 人物确认失效：时间线立即退出该语句（读时判定）。
	view := env.people.episodes[2]
	view.People[0].Status = personidentity.StatusPending
	env.people.episodes[2] = view
	timeline, err := env.svc.Timeline(context.Background(), expertID)
	require.NoError(t, err)
	require.Empty(t, timeline.Topics, "人物确认失效后观点立即退出")
	list, err := env.svc.List(context.Background(), ListQuery{})
	require.NoError(t, err)
	require.Empty(t, list.Items[0].LatestView)
	require.Empty(t, list.TopicCounts)

	require.True(t, timeline.Extractions[0].Stale || timeline.Extractions[0].Status == models.ExpertExtractionStale || timeline.Extractions[0].Status == models.ExpertExtractionCompleted)

	// 观察者：人物事实变化回调把整理状态标 stale（等待重算）。
	env.svc.PersonFactsChanged(2)
	timeline, err = env.svc.Timeline(context.Background(), expertID)
	require.NoError(t, err)
	require.Equal(t, models.ExpertExtractionStale, timeline.Extractions[0].Status)
}

func TestRelationLabelsInTimeline(t *testing.T) {
	env, ext := extractTestEnv(t)
	_ = prepareExtractedExpert(t, env, ext)

	// 第二个同议题出场：重申/条件差异标签。
	known2 := personView(8, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 3, "artifact-2", known2)
	env.setSpeech(3, 8, fact(2, 20_000, "现金流紧张时验证需求之前不要急着扩招。"))
	list, err := env.svc.List(context.Background(), ListQuery{})
	require.NoError(t, err)
	detail, err := env.svc.AddAppearances(context.Background(), list.Items[0].ID, env.reviewTarget(t, list.Items[0].ID, AppearanceSeed{EpisodeID: 3, PersonID: 8}))
	require.NoError(t, err)
	ext.outputs = append(ext.outputs, statementOutput("扩张节奏", "现金流紧张时更要坚持先验证需求再扩张。",
		"现金流紧张时验证需求之前不要急着扩招。", []int{2}))
	_, err = env.svc.ExtractStatements(context.Background(), detail.ID, 3)
	require.NoError(t, err)
	timeline, err := env.svc.Timeline(context.Background(), detail.ID)
	require.NoError(t, err)
	require.Len(t, timeline.Topics, 1)
	statements := timeline.Topics[0].Statements
	require.Len(t, statements, 2)
	require.Contains(t, []string{"重申", "条件差异", "表述变化 · 分歧待核对"}, statements[1].RelationLabel)
}

func TestExtractionUnavailableWithoutExtractor(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)
	_, err = env.svc.ExtractStatements(context.Background(), detail.ID, 2)
	require.ErrorIs(t, err, ErrExtractionUnavailable)
	_, err = env.svc.RebuildStatements(context.Background(), detail.ID)
	require.ErrorIs(t, err, ErrExtractionUnavailable)
}

func TestRebuildDoesNotRestoreResizedWithdrawal(t *testing.T) {
	env, ext := extractTestEnv(t)
	id := prepareExtractedExpert(t, env, ext)
	before, err := env.svc.Timeline(t.Context(), id)
	require.NoError(t, err)
	old := before.Topics[0].Statements[0]
	_, err = env.svc.WithdrawStatement(t.Context(), id, old.ID, "观点归纳有误")
	require.NoError(t, err)
	output := statementOutput("扩张节奏", "验证需求之前不要急着扩招，先小步验证。", "我认为验证需求之前不要急着扩招。", []int{4})
	other := statementOutput("工程效率", "很多公司把工程效率误解为人数问题。", "很多公司把工程效率误解为人数问题。", []int{9})
	output.Statements = append(output.Statements, other.Statements...)
	ext.outputs = append(ext.outputs, output)
	env.setSpeech(2, 3, fact(4, 40_000, "我认为验证需求之前不要急着扩招。尤其是在早期。"), fact(9, 95_000, "很多公司把工程效率误解为人数问题。"))
	after, err := env.svc.RebuildStatements(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, after.Topics, 1)
	require.Equal(t, "工程效率", after.Topics[0].Statements[0].Topic)
}

func TestExpertRejectsReversedStanceAcrossEntrypoints(t *testing.T) {
	ctx := t.Context()
	env, ext := extractTestEnv(t)
	env.setSpeech(2, 3, fact(4, 40_000, "我不赞成无限制加班。"))
	bindChatSpeech(env, 2, 3)
	expert, err := env.svc.Create(ctx, CreateRequest{DisplayName: "李四", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
	require.NoError(t, err)
	ext.outputs = append(ext.outputs, statementOutput("工作时长", "他赞成无限制加班。", "赞成无限制加班。", []int{4}))
	_, err = env.svc.ExtractStatements(ctx, expert.ID, 2)
	require.ErrorIs(t, err, ErrStatementGrounding)
	env.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return "他赞成无限制加班 [1]。", nil }))
	for _, scope := range []uint{0, 2} {
		answer, refs, err := env.svc.AnswerPersona(ctx, expert.ID, "他赞成无限制加班吗？", scope)
		require.NoError(t, err)
		require.NotContains(t, answer, "他赞成无限制加班")
		require.Contains(t, answer, "我不赞成无限制加班")
		require.Len(t, refs, 1)
	}
}

func TestFullSourceCannotJustifyUnqualifiedStance(t *testing.T) {
	for _, sample := range []struct{ source, claim string }{
		{"只有全体同意，我才支持增加预算。", "他才支持增加预算"},
		{"如果成本减半，我就支持新工厂扩产。", "如果成本翻倍，他就支持新工厂扩产"},
		{"小李支持减少试用期，我没有表态。", "他支持减少试用期"},
		{"2023年我支持缩短交付时间，今天我反对。", "他现在支持缩短交付时间"},
		{"主持人问我是否支持提前开业，我还没想好。", "他支持提前开业"},
		{"假如预算翻倍，我才赞成建设新工厂。", "他赞成建设新工厂"},
		{"过去我支持直接扩大招生名额，现在我反对。", "他现在支持直接扩大招生名额"},
		{"对方主张无限增加采购额度，我只支持分期付款。", "他主张无限增加采购额度"},
	} {
		t.Run(sample.source, func(t *testing.T) {
			ctx := t.Context()
			env, ext := extractTestEnv(t)
			env.setSpeech(2, 3, fact(4, 40_000, sample.source))
			bindChatSpeech(env, 2, 3)
			expert, err := env.svc.Create(ctx, CreateRequest{DisplayName: "李四", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
			require.NoError(t, err)
			ext.outputs = append(ext.outputs, statementOutput("决策", sample.claim+"。", sample.source, []int{4}))
			_, err = env.svc.ExtractStatements(ctx, expert.ID, 2)
			require.ErrorIs(t, err, ErrStatementGrounding)
			env.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return sample.claim + " [1]。", nil }))
			for _, scope := range []uint{0, 2} {
				answer, refs, err := env.svc.AnswerPersona(ctx, expert.ID, sample.claim+"吗？", scope)
				require.NoError(t, err)
				require.NotContains(t, answer, sample.claim)
				require.Contains(t, answer, sample.source)
				require.Len(t, refs, 1)
			}
		})
	}
}

func TestExpertDoesNotAdoptAnotherSpeakersBudgetClaim(t *testing.T) {
	ctx := t.Context()
	env, ext := extractTestEnv(t)
	env.setSpeech(2, 3, fact(4, 40_000, "小陈认为应该追加预算，我没有这个主张。"))
	bindChatSpeech(env, 2, 3)
	expert, err := env.svc.Create(ctx, CreateRequest{DisplayName: "李四", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
	require.NoError(t, err)
	ext.outputs = append(ext.outputs, statementOutput("预算决策", "他认为应该追加预算。", "应该追加预算", []int{4}))
	_, err = env.svc.ExtractStatements(ctx, expert.ID, 2)
	require.ErrorIs(t, err, ErrStatementGrounding)
	env.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return "他认为应该追加预算 [1]。", nil }))
	for _, scope := range []uint{0, 2} {
		answer, refs, err := env.svc.AnswerPersona(ctx, expert.ID, "他认为应该追加预算吗？", scope)
		require.NoError(t, err)
		require.NotContains(t, answer, "他认为应该追加预算")
		require.Contains(t, answer, "小陈认为应该追加预算，我没有这个主张。")
		require.Len(t, refs, 1)
	}
}

type withdrawDuringExtraction struct {
	t   *testing.T
	svc *Service
	old models.ExpertStatement
}

func (w withdrawDuringExtraction) Extract(ctx context.Context, _ ExtractInput) (ExtractOutput, error) {
	_, err := w.svc.WithdrawStatement(ctx, w.old.ExpertID, w.old.ID, "撤回错误归纳")
	require.NoError(w.t, err)
	out := statementOutput("招聘", "验证需求之前不要急着扩招。", "我认为验证需求之前不要急着扩招", []int{4})
	other := statementOutput("扩张节奏", "先测试渠道。", "先测试渠道。", []int{4})
	out.Statements = append(out.Statements, other.Statements...)
	return out, nil
}

func TestWithdrawalDuringExtractionPreservesIndependentClaim(t *testing.T) {
	env, ext := extractTestEnv(t)
	id := prepareExtractedExpert(t, env, ext)
	var old models.ExpertStatement
	require.NoError(t, env.svc.db.First(&old).Error)
	env.setSpeech(2, 3, fact(4, 40_000, "我认为验证需求之前不要急着扩招。先测试渠道。"))
	bindChatSpeech(env, 2, 3)
	env.svc.WithStatementExtractor(withdrawDuringExtraction{t, env.svc, old})
	after, err := env.svc.RebuildStatements(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, after.Topics, 1)
	require.Len(t, after.Topics[0].Statements, 1)
	require.Equal(t, "先测试渠道。", after.Topics[0].Statements[0].Quote)
	sources, err := env.svc.ChatSources(t.Context(), id, "测试渠道", "", 2, time.Time{})
	require.NoError(t, err)
	require.Len(t, sources, 1)
	require.Equal(t, "先测试渠道。", sources[0].Quote)
	// A historical withdrawal that lost its orders is still recoverable
	// from the literal quote after a transcript version change.
	require.NoError(t, env.svc.db.Model(&old).Updates(map[string]any{"source_version": "v0", "fragment_orders": "[]"}).Error)
	sources, err = env.svc.ChatSources(t.Context(), id, "测试渠道", "", 2, time.Time{})
	require.NoError(t, err)
	require.Len(t, sources, 1)
	require.Equal(t, "先测试渠道。", sources[0].Quote)
}

func TestWithdrawalScopeAndLegacyLocation(t *testing.T) {
	old := models.ExpertStatement{ExpertID: 1, EpisodeID: 2, PersonID: 3, SourceVersion: "v1", FragmentOrders: "[4]", Statement: "不宜扩招。", Quote: "验证需求之前不要急着扩招。"}
	removed := []models.ExpertStatement{old}
	for _, quote := range []string{old.Quote, "我认为验证需求之前不要急着扩招。", "验证需求之前不要急着扩招", "验证需求之前，不要急着扩招！"} {
		next := old
		next.Quote = quote
		next.Statement = "别急于增加人手。"
		require.True(t, withdrawnClaim(removed, next), quote)
	}
	next := old
	next.FragmentOrders = "[5]"
	require.False(t, withdrawnClaim(removed, next))
	next = old
	next.PersonID++
	require.False(t, withdrawnClaim(removed, next))
	next = old
	next.Quote = "现在需要扩招。"
	next.Statement = "现在需要扩招。"
	require.False(t, withdrawnClaim(removed, next))
	next = old
	next.FragmentOrders = "[]"
	next.SourceVersion = "v2"
	next.Quote = "验证需求之前不要急着扩招"
	require.True(t, withdrawnClaim(removed, next))
}

func TestStatementNamedConditionIsStillGrounded(t *testing.T) {
	const speech = "只有开齐三个窗口，我才支持延长办事时间。"
	const claim = "支持延长办事时间的条件是开齐三个窗口。"
	env, ext := extractTestEnv(t)
	env.setSpeech(2, 3, fact(4, 40000, speech))
	bindChatSpeech(env, 2, 3)
	master, err := env.svc.Create(t.Context(), CreateRequest{DisplayName: "受访人", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
	require.NoError(t, err)
	ext.outputs = append(ext.outputs, statementOutput("服务时间", claim, speech, []int{4}))
	_, err = env.svc.ExtractStatements(t.Context(), master.ID, 2)
	require.NoError(t, err)
	check := func() {
		view, e := env.svc.Timeline(t.Context(), master.ID)
		require.NoError(t, e)
		require.Len(t, view.Topics, 1)
		require.Len(t, view.Topics[0].Statements, 1)
		got := view.Topics[0].Statements[0]
		require.True(t, got.Valid)
		require.Equal(t, claim, got.Statement)
		require.Equal(t, speech, got.Quote)
		require.Equal(t, []int{4}, got.FragOrders)
		require.Equal(t, int64(40000), got.StartMS)
		require.NotEmpty(t, got.SourceVersion)
		require.Equal(t, uint(2), got.EpisodeID)
		require.Equal(t, uint(3), got.PersonID)
	}
	check()
	// A second fragment triggers extraction with the same grounded quote.
	env.setSpeech(2, 3, fact(4, 40000, speech), fact(6, 55000, "前台工作时间另行公布。"))
	bindChatSpeech(env, 2, 3)
	ext.outputs = append(ext.outputs, statementOutput("服务时间", "只要开齐三个窗口，就支持延长办事时间。", speech, []int{4}))
	_, err = env.svc.ExtractStatements(t.Context(), master.ID, 2)
	require.ErrorIs(t, err, ErrStatementGrounding)
	require.Equal(t, 2, ext.calls)
	check()
}

func TestGroundMixedSpeakerPositions(t *testing.T) {
	for _, tc := range []struct{ name, words, unsupported, snippet, claim, quote string }{
		{"转述先出现", "隔壁学校的主任说：“我支持暂停课后答疑。”我本人反对暂停课后答疑。", "主任主张暂停课后答疑。", "隔壁学校的主任说：“我支持暂停课后答疑。”", "发言者反对暂停课后答疑。", "我本人反对暂停课后答疑。"},
		{"现场提问", "我读一封来信：“你同意取消中午的轮值吗？”我不同意取消中午的轮值。", "提问是否同意中午取消轮值。", "你同意取消中午的轮值吗？", "不同意取消中午的轮值。", "我不同意取消中午的轮值。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			env, ext := extractTestEnv(t)
			env.setSpeech(2, 3, fact(4, 40000, tc.words))
			bindChatSpeech(env, 2, 3)
			master, err := env.svc.Create(ctx, CreateRequest{DisplayName: "虚构策划人", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
			require.NoError(t, err)
			bad := statementOutput("混入的归纳", tc.unsupported, tc.snippet, []int{4})
			good := statementOutput("独立回应", tc.claim, tc.quote, []int{4})
			// A rejected conclusion cannot create an empty success.
			ext.outputs = append(ext.outputs, bad)
			_, err = env.svc.ExtractStatements(ctx, master.ID, 2)
			require.ErrorIs(t, err, ErrStatementGrounding)
			bad.Statements = append(bad.Statements, good.Statements...)
			ext.outputs = append(ext.outputs, bad)
			_, err = env.svc.ExtractStatements(ctx, master.ID, 2)
			require.NoError(t, err)
			view, err := env.svc.Timeline(ctx, master.ID)
			require.NoError(t, err)
			require.Len(t, view.Topics, 1)
			require.Len(t, view.Topics[0].Statements, 1)
			row := view.Topics[0].Statements[0]
			require.True(t, row.Valid)
			require.Equal(t, tc.claim, row.Statement)
			require.Equal(t, tc.quote, row.Quote)
			require.Equal(t, []int{4}, row.FragOrders)
			require.Len(t, view.Extractions, 1)
			require.Equal(t, models.ExpertExtractionCompleted, view.Extractions[0].Status)
			require.Equal(t, int64(1), view.Extractions[0].StatementCount)
			require.Contains(t, view.Extractions[0].LastError, "1 条")
			require.NotContains(t, view.Extractions[0].LastError, tc.unsupported)
			sources, err := env.svc.ChatSources(ctx, master.ID, "独立回应", "", 2, time.Time{})
			require.NoError(t, err)
			for _, x := range sources {
				require.NotContains(t, x.Quote, tc.unsupported)
			}
			require.NotEmpty(t, sources)
			_, err = env.svc.RebuildStatements(ctx, master.ID)
			require.NoError(t, err)
			require.Equal(t, 2, ext.calls)
			current, err := env.svc.Timeline(ctx, master.ID)
			require.NoError(t, err)
			require.Equal(t, view.Extractions[0].LastError, current.Extractions[0].LastError)
			require.Equal(t, row.ID, current.Topics[0].Statements[0].ID)
			_, err = env.svc.WithdrawStatement(ctx, master.ID, row.ID, "已撤回")
			require.NoError(t, err)
			env.setSpeech(2, 3, fact(4, 40000, tc.words), fact(5, 65000, "下一场稍后开始。"))
			bindChatSpeech(env, 2, 3)
			ext.outputs = append(ext.outputs, bad)
			_, err = env.svc.ExtractStatements(ctx, master.ID, 2)
			require.ErrorIs(t, err, ErrStatementGrounding)
			after, err := env.svc.Timeline(ctx, master.ID)
			require.NoError(t, err)
			require.Empty(t, after.Topics)
		})
	}
}

func TestGroundMixedPreservesHistoryAndRequiresLocatableQuotes(t *testing.T) {
	const text = "我支持图书馆保留夜间席位。我反对暂停学校班车。我没同意关闭校门。"
	ctx := t.Context()
	env, ext := extractTestEnv(t)
	env.setSpeech(2, 3, fact(4, 40000, text))
	bindChatSpeech(env, 2, 3)
	master, err := env.svc.Create(ctx, CreateRequest{DisplayName: "示例发言者", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
	require.NoError(t, err)
	const earlier = "我支持图书馆保留夜间席位。"
	const other = "我反对暂停学校班车。"
	good := statementOutput("通学", other, other, []int{4})
	wrong := statementOutput("校门", "同意关闭校门。", "同意关闭校门", []int{4})
	missing := statementOutput("校门", "我同意晚一点关门。", "我同意晚一点关门。", []int{4})
	trial := func(batch ExtractOutput, expected error) TimelineDetail {
		ext.outputs = append(ext.outputs, batch)
		_, err := env.svc.ExtractStatements(ctx, master.ID, 2)
		require.ErrorIs(t, err, expected)
		view, err := env.svc.Timeline(ctx, master.ID)
		require.NoError(t, err)
		return view
	}
	invalid := good
	invalid.Statements = append(invalid.Statements, missing.Statements...)
	require.Empty(t, trial(invalid, ErrStatementGrounding).Topics)
	first := trial(statementOutput("阅览", earlier, earlier, []int{4}), nil)
	require.Len(t, first.Topics, 1)
	previous := first.Topics[0].Statements[0]
	env.setSpeech(2, 3, fact(4, 40000, text), fact(5, 50000, "另一件事下次再谈。"))
	bindChatSpeech(env, 2, 3)
	mixed := good
	mixed.Statements = append(mixed.Statements, wrong.Statements...)
	after := trial(mixed, ErrStatementGrounding)
	require.Len(t, after.Topics, 1)
	require.Len(t, after.Topics[0].Statements, 1)
	require.Equal(t, previous.ID, after.Topics[0].Statements[0].ID)
	require.Equal(t, earlier, after.Topics[0].Statements[0].Quote)
	require.Len(t, after.Extractions, 1)
	require.Equal(t, models.ExpertExtractionFailed, after.Extractions[0].Status)
	// A complete retry can still replace machine-generated rows.
	good.Statements = append(good.Statements, statementOutput("阅览", earlier, earlier, []int{4}).Statements...)
	again := trial(good, nil)
	require.Len(t, again.Topics, 2)
	require.Empty(t, again.Extractions[0].LastError)
}

func TestCorrectionOutsideExcerptSurvivesAttributionChecks(t *testing.T) {
	const excerpt = "我支持取消夜班车"
	const speech = excerpt + "。这句话我收回。"
	ctx := t.Context()
	env, ext := extractTestEnv(t)
	env.setSpeech(2, 3, fact(4, 40000, speech))
	bindChatSpeech(env, 2, 3)
	expert, err := env.svc.Create(ctx, CreateRequest{DisplayName: "虚构嘉宾", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
	require.NoError(t, err)
	ext.outputs = append(ext.outputs, statementOutput("公交", excerpt+"。", excerpt+"。", []int{4}))
	_, err = env.svc.ExtractStatements(ctx, expert.ID, 2)
	require.ErrorIs(t, err, ErrStatementGrounding)
	env.svc.WithChatGenerator(chatGeneratorFunc(func(context.Context, string) (string, error) { return excerpt + " [1]。", nil }))
	for _, scope := range []uint{0, 2} {
		answer, refs, err := env.svc.AnswerPersona(ctx, expert.ID, "他支持取消夜班车吗？", scope)
		require.NoError(t, err)
		require.NotContains(t, answer, excerpt+" [1]")
		require.Contains(t, answer, speech)
		require.Len(t, refs, 1)
		require.Equal(t, speech, refs[0].Quote)
	}
}
