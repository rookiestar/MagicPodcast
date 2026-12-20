package models

// ReportEpisodeInclusionsCreateTableSQL 与迁移 45 保持单一事实来源：显式 DDL
// 保证升级重放与迁移契约完全一致，全新安装由 baseline AutoMigrate 建出同构
// 表结构（含 BaseModel 各列与 deleted_at 索引）。
const ReportEpisodeInclusionsCreateTableSQL = `CREATE TABLE IF NOT EXISTS "report_episode_inclusions" (
	"id" integer PRIMARY KEY AUTOINCREMENT,
	"workflow_id" integer NOT NULL,
	"episode_id" integer NOT NULL,
	"report_id" integer NOT NULL,
	"job_id" integer,
	"trigger_kind" text NOT NULL DEFAULT '',
	"created_at" datetime,
	"updated_at" datetime,
	"deleted_at" datetime
)`

// ReportEpisodeInclusionsIndexSQLs 按定序创建全部索引（唯一去重键在前）。
var ReportEpisodeInclusionsIndexSQLs = []string{
	`CREATE UNIQUE INDEX IF NOT EXISTS "idx_report_episode_inclusions_workflow_episode" ON "report_episode_inclusions"("workflow_id","episode_id")`,
	`CREATE INDEX IF NOT EXISTS "idx_report_episode_inclusions_report_id" ON "report_episode_inclusions"("report_id")`,
	`CREATE INDEX IF NOT EXISTS "idx_report_episode_inclusions_job_id" ON "report_episode_inclusions"("job_id")`,
	`CREATE INDEX IF NOT EXISTS "idx_report_episode_inclusions_deleted_at" ON "report_episode_inclusions"("deleted_at")`,
}

// ReportEpisodeInclusion 记录工作流对单集的一次正式收录（#756 §01）。
//
// 用途：同一工作流的正式报告只推荐同一集一次；晚到单集自然进入下一份
// 符合条件的报告时依赖本表跨期去重。手动运行不写收录，因此手动试跑后
// 下一期定时报告仍可正常收录同一集。
//
// 历史兼容：升级迁移会把既有官方轮次报告（cron / cron-catchup /
// compensation）中带真实单集 ID 的结构化条目登记为已收录，避免首轮扩展
// 抓取重新推荐；缺少结构化条目的旧报告证据不足，不登记。
type ReportEpisodeInclusion struct {
	BaseModel

	WorkflowID uint `gorm:"not null;uniqueIndex:idx_report_episode_inclusions_workflow_episode" json:"workflow_id"`
	EpisodeID  uint `gorm:"not null;uniqueIndex:idx_report_episode_inclusions_workflow_episode" json:"episode_id"`
	// ReportID/JobID 指向收录发生的那份正式报告与任务，便于巡检回查。
	ReportID uint `gorm:"not null;index" json:"report_id"`
	JobID    uint `gorm:"index" json:"job_id"`
	// Trigger 记录收录时的触发方式（cron / cron-catchup / compensation）。
	// 列名避开 SQLite 关键字 trigger。
	Trigger string `gorm:"column:trigger_kind;size:32;not null;default:''" json:"trigger"`
}

// TableName 指定表名
func (ReportEpisodeInclusion) TableName() string {
	return "report_episode_inclusions"
}

// OfficialReportTrigger 判断触发方式是否属于正式定时链路（写入跨期收录去重）。
// 手动运行按既有入口出报告，独立于正式定时与漏跑追赶的去重范围。
func OfficialReportTrigger(triggeredBy string) bool {
	switch triggeredBy {
	case "cron", "cron-catchup", "compensation":
		return true
	default:
		return false
	}
}
