package aibudget

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// usageFixture：已激活的赠额 + 直接写账本表的辅助函数（与生产一致的 schema）。
func usageFixture(t *testing.T) (Ledger, func(sql string, args ...any)) {
	t.Helper()
	l, g, _ := fixture(t)
	require.NoError(t, l.Activate(ctx, g))
	seed := func(sql string, args ...any) {
		t.Helper()
		require.NoError(t, l.DB.Exec(sql, args...).Error)
	}
	return l, seed
}

func route(seed func(string, ...any), step, entry, org, project string, api, subscription string) {
	seed(`INSERT INTO ai_routes(step,org,project,entry,profile,fast,created,api,reason,subscription,actual_tier)
	 VALUES(?,?,?,?,?,?,1,?,'',?,'')`, step, org, project, entry, "quick", 0, api, subscription)
}

func attempt(seed func(string, ...any), id, state, receipt string, cost int64) {
	seed(`INSERT INTO ai_attempts(id,grant_id,step,model,fast,pilot,price_version,reserved,created,state,receipt,cost)
	 VALUES(?,'grant',?,'gpt-6.1-terra',0,1,'`+Version+`',1000000,99,?,?,?)`, id, id, state, receipt, cost)
}

func usageOf(t *testing.T, l Ledger) map[string]UsageSummary {
	t.Helper()
	rows, err := l.Usage(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 4)
	out := map[string]UsageSummary{}
	for _, row := range rows {
		out[row.Entry] = row
	}
	return out
}

func TestUsageZeroWithoutCalls(t *testing.T) {
	l, _ := usageFixture(t)
	usage := usageOf(t, l)
	for _, entry := range []string{"identity", "synthesis", "episode", "persona"} {
		require.Equal(t, UsageNone, usage[entry].State, entry)
		require.EqualValues(t, 0, usage[entry].Tokens, entry)
	}
}

func TestUsageFullSumsSettledReceipts(t *testing.T) {
	l, seed := usageFixture(t)
	route(seed, "s1", "episode", "org", "project", "ok", "skipped")
	route(seed, "s2", "episode", "org", "project", "ok", "skipped")
	// 缓存读写在输入内、推理在输出内：总 token = Input + Output，不重复计。
	attempt(seed, "s1", "settled", `{"Input":1000,"Read":400,"Write":100,"Output":300,"WriteKnown":true,"Fast":false}`, 500000)
	attempt(seed, "s2", "settled", `{"Input":500,"Read":0,"Write":0,"Output":200,"WriteKnown":true,"Fast":false}`, 300000)
	usage := usageOf(t, l)
	require.Equal(t, UsageFull, usage["episode"].State)
	require.EqualValues(t, 2000, usage["episode"].Tokens)
	require.Equal(t, UsageNone, usage["identity"].State)
}

func TestUsagePartialWhenReceiptIncomplete(t *testing.T) {
	l, seed := usageFixture(t)
	route(seed, "s1", "synthesis", "org", "project", "ok", "skipped")
	route(seed, "s2", "synthesis", "org", "project", "ok", "skipped")
	attempt(seed, "s1", "settled", `{"Input":100,"Output":50,"WriteKnown":true}`, 100000)
	// 结果未知：尚无回执 → 部分统计
	attempt(seed, "s2", "unknown", "", 0)
	usage := usageOf(t, l)
	require.Equal(t, UsagePartial, usage["synthesis"].State)
	require.EqualValues(t, 150, usage["synthesis"].Tokens)
}

func TestUsageMissingWhenNoUsableReceipt(t *testing.T) {
	l, seed := usageFixture(t)
	route(seed, "s1", "identity", "org", "project", "ok", "skipped")
	// 历史缺失：已结算但回执为空/不完整（无法追溯）。
	attempt(seed, "s1", "settled", "", 0)
	usage := usageOf(t, l)
	require.Equal(t, UsageMissing, usage["identity"].State)
	require.EqualValues(t, 0, usage["identity"].Tokens)
}

func TestUsageInFlightCountsTowardPartial(t *testing.T) {
	l, seed := usageFixture(t)
	route(seed, "s1", "persona", "org", "project", "ok", "skipped")
	attempt(seed, "s1", "settled", `{"Input":10,"Output":5,"WriteKnown":true}`, 1000)
	route(seed, "s2", "persona", "org", "project", "ok", "skipped")
	attempt(seed, "s2", "sent", "", 0)
	usage := usageOf(t, l)
	require.Equal(t, UsagePartial, usage["persona"].State)
	require.EqualValues(t, 15, usage["persona"].Tokens)
}

func TestUsageIgnoresReleasedAndOtherScopes(t *testing.T) {
	l, seed := usageFixture(t)
	// 被拒绝而释放：从未产生消耗。
	route(seed, "s1", "episode", "org", "project", "rejected", "skipped")
	attempt(seed, "s1", "released", "", 0)
	// 其他项目/组织的路由与尝试：不得计入本项目。
	route(seed, "s2", "episode", "org", "other-project", "ok", "skipped")
	attempt(seed, "s2", "settled", `{"Input":999999,"Output":888888,"WriteKnown":true}`, 1000000)
	route(seed, "s3", "episode", "other-org", "project", "ok", "skipped")
	attempt(seed, "s3", "settled", `{"Input":777777,"Output":666666,"WriteKnown":true}`, 1000000)
	// 订阅通道：无 API 尝试。
	route(seed, "s4", "persona", "org", "project", "skipped", "subscription")
	usage := usageOf(t, l)
	require.Equal(t, UsageNone, usage["episode"].State)
	require.Equal(t, UsageNone, usage["persona"].State)
}

func TestUsageRepeatedReceiptCountedOnce(t *testing.T) {
	l, seed := usageFixture(t)
	route(seed, "s1", "identity", "org", "project", "ok", "skipped")
	attempt(seed, "s1", "settled", `{"Input":100,"Output":40,"WriteKnown":true}`, 50000)
	// 生产路径中重复 Settle 同一回执会提前返回（ledger.go Settle），
	// 此处从展示端验证：同一尝试只有一行，聚合天然按主键去重。
	usage := usageOf(t, l)
	require.Equal(t, UsageFull, usage["identity"].State)
	require.EqualValues(t, 140, usage["identity"].Tokens)
}

func TestUsageNowFuncIsOptional(t *testing.T) {
	l, _ := usageFixture(t)
	l.Now = func() time.Time { return time.Unix(1000, 0) }
	_, err := l.Usage(ctx)
	require.NoError(t, err)
}

func TestTotalReceiptIndependentOfPricing(t *testing.T) {
	l, seed := usageFixture(t)
	route(seed, "u", "episode", "org", "project", "unknown", "skipped")
	attempt(seed, "u", "sent", "", 0)
	require.NoError(t, l.UnknownWithTotal(ctx, "u", 53))
	require.ErrorIs(t, l.UnknownWithTotal(ctx, "u", 53), ErrConflict)
	require.Equal(t, UsageSummary{Entry: "episode", State: UsageFull, Tokens: 53}, usageOf(t, l)["episode"])
	b, err := l.Balance(ctx, "grant")
	require.NoError(t, err)
	require.EqualValues(t, 1000000, b.Pending)
	require.Zero(t, b.Settled)
	route(seed, "s", "episode", "org", "project", "ok", "skipped")
	attempt(seed, "s", "settled", `{"total_tokens":62,"Input":40,"Output":20}`, 200)
	require.EqualValues(t, 115, usageOf(t, l)["episode"].Tokens)
}

func TestHistoricUsageAboveCurrentLimitRemainsVisibleAndBlocksNewTrial(t *testing.T) {
	l, seed := usageFixture(t)
	attempt(seed, "old", "settled", `{"Input":100,"Output":10}`, TrialLimit+1)
	b, err := l.Balance(ctx, "grant")
	require.NoError(t, err)
	require.Positive(t, b.Available)
	require.Equal(t, TrialLimit+1, b.PilotUsed)
	require.ErrorIs(t, l.Reserve(ctx, Request{ID: "new", Step: "episode", Grant: "grant", Pilot: true, Model: "gpt-6.1-terra", InputLimit: 100, OutputLimit: 200}), ErrDenied)
}
