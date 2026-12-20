package aibudget

import (
	"context"
	"encoding/json"
)

// #712 T2：按功能汇总真实 OpenAI API token 消耗。只统计直接 API 调用：
// 订阅与其他供应商不经过账本；按同一组织、同一项目的有效用量回执去重，
// 尝试主键唯一，重复回执不会重复计数。不保存提示词或原始回复。

type UsageState string

const (
	// UsageNone：确无 API 调用，展示 0。
	UsageNone UsageState = "none"
	// UsageFull：全部已尝试请求都有完整回执。
	UsageFull UsageState = "full"
	// UsagePartial：部分回执缺失或不完整（在途/结果未知/历史缺失），展示部分统计。
	UsagePartial UsageState = "partial"
	// UsageMissing：有调用但没有任何可用回执，展示「暂无数据」。
	UsageMissing UsageState = "missing"
)

type UsageSummary struct {
	Entry  string
	Tokens int64
	State  UsageState
}

// receiptTokens 优先读取总数，旧回执使用输入加输出（缓存读写在
// 输入内、推理在输出内，均只计一次）。缺少总数时该回执不参与相加。
func receiptTokens(receipt string) (tokens int64, ok bool) {
	if receipt == "" {
		return 0, false
	}
	var u struct {
		Total  *int64 `json:"total_tokens"`
		Input  *int64 `json:"Input"`
		Output *int64 `json:"Output"`
	}
	if json.Unmarshal([]byte(receipt), &u) != nil {
		return 0, false
	}
	if u.Total != nil && *u.Total >= 0 {
		return *u.Total, true
	}
	if u.Input == nil || u.Output == nil {
		return 0, false
	}
	if *u.Input < 0 || *u.Output < 0 {
		return 0, false
	}
	return *u.Input + *u.Output, true
}

// usageScan 聚合单个入口的分母（已尝试请求）与分子（有完整回执）。
type usageScan struct {
	attempted int
	counted   int
	tokens    int64
}

func (u *usageScan) resolve() UsageState {
	switch {
	case u.attempted == 0:
		return UsageNone
	case u.counted == u.attempted:
		return UsageFull
	case u.counted == 0:
		return UsageMissing
	default:
		return UsagePartial
	}
}

// Usage 汇总四个入口的 token 消耗。已发出（在途/结果未知）的请求计入
// 分母；被拒绝而释放的尝试从未产生消耗，不进入统计。
func (l Ledger) Usage(ctx context.Context) ([]UsageSummary, error) {
	var rows []struct {
		Entry   string
		ID      *string
		State   *string
		Receipt *string
	}
	err := l.DB.WithContext(ctx).Raw(`WITH names(entry) AS (VALUES (?),(?),(?),(?))
 SELECT n.entry entry, a.id id, a.state state, a.receipt receipt
 FROM names n
 LEFT JOIN ai_routes r ON r.entry=n.entry AND r.org=? AND r.project=?
 LEFT JOIN ai_attempts a ON a.id=r.step
 AND a.grant_id IN (SELECT id FROM ai_grants WHERE org=? AND project=?)`,
		entryNames[0], entryNames[1], entryNames[2], entryNames[3],
		l.Org, l.Project, l.Org, l.Project).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	scans := map[string]*usageScan{}
	for _, entry := range entryNames {
		scans[entry] = &usageScan{}
	}
	for _, row := range rows {
		scan := scans[row.Entry]
		if scan == nil || row.ID == nil || *row.ID == "" {
			continue
		}
		switch derefString(row.State) {
		case "sent":
			// 已发出但尚无回执：计入分母，拉低完整性。
			scan.attempted++
		case "settled", "unknown":
			scan.attempted++
			if tokens, ok := receiptTokens(derefString(row.Receipt)); ok {
				scan.tokens += tokens
				scan.counted++
			}
		}
	}
	result := make([]UsageSummary, 0, len(entryNames))
	for _, entry := range entryNames {
		scan := scans[entry]
		result = append(result, UsageSummary{Entry: entry, Tokens: scan.tokens, State: scan.resolve()})
	}
	return result, nil
}

func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
