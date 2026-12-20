package models

import (
	"time"
)

// 巡检异常类别（#756 §04）。
const (
	PatrolKindMissedRun       = "missed_run"       // 漏跑
	PatrolKindDuplicateRun    = "duplicate_run"    // 同周期重复执行
	PatrolKindFeedFailed      = "feed_failed"      // 节目抓取失败
	PatrolKindReportMissing   = "report_missing"   // 任务终态无报告
	PatrolKindLateGap         = "late_gap"         // 晚到核对异常（available_then 证据）
	PatrolKindSummaryFailed   = "summary_failed"   // 摘要失败（含内容拒绝）
	PatrolKindSummaryPartial  = "summary_partial"  // 摘要部分覆盖（服务失败/剔除）
	PatrolKindSlowRun         = "slow_run"         // 慢任务
	PatrolKindBackupTakeover  = "backup_takeover"  // 备用接管（仅诊断记录，不告警）
	PatrolKindWindowShortfall = "window_shortfall" // 来源窗口不足
)

// PatrolStatusOpen / PatrolStatusArchived 巡检项状态：恢复后自动归档，
// 重复出现重新打开。
const (
	PatrolStatusOpen     = "open"
	PatrolStatusArchived = "archived"
)

// WorkflowPatrolFinding 是每日巡检的一条异常记录。同一工作流、同一计划
// 周期、同一类别、同一受影响对象合并为一条（Occurrences 累计），恢复后
// 自动归档，历史不删除。
type WorkflowPatrolFinding struct {
	BaseModel

	WorkflowID uint `gorm:"not null;uniqueIndex:idx_patrol_finding_identity" json:"workflow_id"`
	// CycleKey 是计划周期标识（按工作流时区的计划时刻），漏跑/重复执行
	// 等周期类异常的合并维度；非周期类异常用检查日。
	CycleKey string `gorm:"size:40;not null;uniqueIndex:idx_patrol_finding_identity" json:"cycle_key"`
	Kind     string `gorm:"size:40;not null;uniqueIndex:idx_patrol_finding_identity" json:"kind"`
	// ObjectKey 受影响对象（节目/任务/报告的键，空表示工作流级）。
	ObjectKey string `gorm:"size:120;not null;default:'';uniqueIndex:idx_patrol_finding_identity" json:"object_key"`

	Status      string     `gorm:"size:16;not null;default:open;index" json:"status"`
	Impact      string     `gorm:"type:text" json:"impact"`                         // 实际影响
	Reason      string     `gorm:"type:text" json:"reason"`                         // 判定原因
	LastAction  string     `gorm:"size:200;not null;default:''" json:"last_action"` // 最近动作
	ManualHint  string     `gorm:"type:text" json:"manual_hint"`                    // 仅提示人工处理的说明
	Occurrences int        `gorm:"not null;default:1" json:"occurrences"`
	FirstSeenAt time.Time  `json:"first_seen_at"`
	LastSeenAt  time.Time  `json:"last_seen_at"`
	ResolvedAt  *time.Time `json:"resolved_at,omitempty"`
}

// TableName 指定表名
func (WorkflowPatrolFinding) TableName() string {
	return "workflow_patrol_findings"
}

// PatrolFindingLabels 供执行历史与管理页展示的类别标签。
func PatrolFindingLabels() map[string]string {
	return map[string]string{
		PatrolKindMissedRun:       "漏跑",
		PatrolKindDuplicateRun:    "重复执行",
		PatrolKindFeedFailed:      "节目抓取失败",
		PatrolKindReportMissing:   "报告缺失",
		PatrolKindLateGap:         "晚到核对异常",
		PatrolKindSummaryFailed:   "摘要失败",
		PatrolKindSummaryPartial:  "摘要部分覆盖",
		PatrolKindSlowRun:         "慢任务",
		PatrolKindBackupTakeover:  "备用接管",
		PatrolKindWindowShortfall: "来源窗口不足",
	}
}

// PatrolFindingLabel 返回单个类别的展示标签。
func PatrolFindingLabel(kind string) string {
	if label, ok := PatrolFindingLabels()[kind]; ok {
		return label
	}
	return kind
}
