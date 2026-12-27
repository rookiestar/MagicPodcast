package workflow

import (
	"fmt"
	"slices"
	"sort"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/models"
	"magicpodcast/internal/utils"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ScheduledFetchLookbackDays 返回抓取回看天数（#756 §01）。
//
// 定时轮次把 N 天抓取回看扩展为 N+2 天（日报）或 N+3 天（周报与 14 天
// 范围），即 3、10、17 天，让晚到单集有机会入库。其余天数范围（自定义
// 范围）、「自上次更新」与全量模式保持原合同；非定时轮次同样不扩展。
func ScheduledFetchLookbackDays(days int) int {
	switch days {
	case 1:
		return 3
	case 7:
		return 10
	case 14:
		return 17
	default:
		return days
	}
}

// scheduledFetchLookbackExtended 判断本轮抓取是否扩展回看：仅定时与漏跑
// 追赶轮次、按天窗口且 N ∈ {1, 7, 14}。手动、补偿与自定义范围保持原合同。
func scheduledFetchLookbackExtended(job *models.Job, workflow *models.Workflow) bool {
	if job == nil || workflow == nil {
		return false
	}
	if job.TriggeredBy != "cron" && job.TriggeredBy != "cron-catchup" {
		return false
	}
	if workflow.RulesConfig.TimeRangeMode == "since_last_update" || workflow.RulesConfig.TimeRange <= 0 {
		return false
	}
	switch workflow.RulesConfig.TimeRange {
	case 1, 7, 14:
		return true
	default:
		return false
	}
}

// scheduledLateArrivalEnabled 判断本轮报告是否执行晚到选集：仅正式定时与
// 漏跑追赶轮次、按天窗口（含默认 days 语义）且 N ∈ {1, 7, 14} 时启用。
// 手动、补偿与自定义/自上次更新/全量模式保持原合同。
func scheduledLateArrivalEnabled(job *models.Job, workflow *models.Workflow, mode utils.TimeRangeMode) bool {
	if !scheduledFetchLookbackExtended(job, workflow) {
		return false
	}
	return mode == utils.TimeRangeModeDaily
}

// LateArrivalReason 解释一个晚到候选为何入选或被排除。排除原因供巡检把
// 超期缺口归类核对（#756 §01 / #760）。
type LateArrivalReason string

const (
	// LateArrivalEligible 候选符合全部晚到条件，随本轮报告自然收录。
	LateArrivalEligible LateArrivalReason = "eligible"
	// LateArrivalAlreadyIncluded 该工作流已在既有正式报告中收录过此集。
	LateArrivalAlreadyIncluded LateArrivalReason = "already_included"
	// LateArrivalNoCoveringReport 该集发布后本工作流没有更晚的正式报告
	//（首轮启用或长期空档）：仅当已有正式轮次覆盖且节目早于该集存在（扩展窗口内的首轮补收）
	// 时入选；首次订阅的历史导入不触发。
	LateArrivalNoCoveringReport LateArrivalReason = "no_covering_report"
	// LateArrivalPodcastNotCoveredThen 遗漏期报告发布时节目尚未被覆盖
	//（如首次订阅的历史导入），不触发晚到选集。
	LateArrivalPodcastNotCoveredThen LateArrivalReason = "podcast_not_covered_then"
	// LateArrivalAvailableThen 该集在遗漏期报告选择时已入库、且当期节目
	// 抓取成功，却未入选——异常证据，交巡检核对，不在晚到链路悄悄补收。
	LateArrivalAvailableThen LateArrivalReason = "available_then"
)

// LateArrivalDecision 是单个晚到候选的判定结果。
type LateArrivalDecision struct {
	EpisodeID     uint
	PodcastID     uint
	EffectiveTime time.Time
	Eligible      bool
	Reason        LateArrivalReason
	// CoveringReportID 是遗漏期对应的正式报告（最早一个在其发布之后生成的
	// 报告）；无覆盖报告时为 0。
	CoveringReportID uint
}

// reportSelectionRef 是晚到判定所需的最小报告事实。
type reportSelectionRef struct {
	ReportID uint
	JobID    uint
	Cutoff   time.Time
	// SelectionAt 是该报告选择单集的时刻；旧行回退 GeneratedAt。
	SelectionAt time.Time
}

// episodeEffectiveTime 与 SQL 侧 COALESCE(updated_date, published_date) 保持
// 同一语义，用于窗口比较。
func episodeEffectiveTime(ep *models.Episode) time.Time {
	if ep.UpdatedDate != nil {
		return *ep.UpdatedDate
	}
	return ep.PublishedDate
}

// DecideLateArrivals 对本轮定时报告扩展窗口内的晚到候选逐项判定（#756 §01）。
//
// 晚到候选须同时满足：
//  1. 有效时间在扩展回看窗口 [cutoff-L, 原窗口起点) 内、所属节目本轮抓取成功
//     （调用方保证）、且未在清单专属等非候选状态（查询过滤）；
//  2. 该工作流尚未正式收录（跨期去重，兼容升级前旧报告）；
//  3. 该集发布之后本工作流至少发布过一份正式报告；若无覆盖报告（首轮或长期
//     空档），则要求上一轮已覆盖且节目早于该集存在——扩展窗口本身限制补收范围；
//  4. 遗漏期报告发布时节目已被覆盖（排除首次订阅历史导入）；
//  5. 该集在遗漏期报告选择时尚未入库（首次可用时间晚于选择时刻），或当期
//     对该节目的抓取未成功（来源不可用）。
func (rg *ReportGenerator) DecideLateArrivals(
	workflow *models.Workflow,
	candidates []models.Episode,
) ([]LateArrivalDecision, error) {
	included, err := rg.includedEpisodeIDs(workflow.ID)
	if err != nil {
		return nil, err
	}
	history, err := rg.officialReportSelections(workflow.ID)
	if err != nil {
		return nil, err
	}
	coveredAt, err := rg.podcastCreatedAts(candidatePodcastIDs(candidates))
	if err != nil {
		return nil, err
	}
	executions, err := rg.executionSuccessByJob(historyJobIDs(history), candidatePodcastIDs(candidates))
	if err != nil {
		return nil, err
	}

	// 按报告截止时刻排序，避免晚生成的旧报告误占下一期。
	sort.Slice(history, func(i, j int) bool {
		if !history[i].Cutoff.Equal(history[j].Cutoff) {
			return history[i].Cutoff.Before(history[j].Cutoff)
		}
		return history[i].ReportID < history[j].ReportID
	})

	decisions := make([]LateArrivalDecision, 0, len(candidates))
	for i := range candidates {
		ep := &candidates[i]
		effective := episodeEffectiveTime(ep)
		decision := LateArrivalDecision{
			EpisodeID:     ep.ID,
			PodcastID:     ep.PodcastID,
			EffectiveTime: effective,
		}
		if _, includedAlready := included[ep.ID]; includedAlready {
			decision.Reason = LateArrivalAlreadyIncluded
			decisions = append(decisions, decision)
			continue
		}
		covering := firstCoveringReport(history, effective)
		if covering == nil {
			decision.Reason = LateArrivalNoCoveringReport
			// 空档仅沿用最近正式轮次的实际范围。
			if len(history) > 0 {
				_, member := executions[history[len(history)-1].JobID][ep.PodcastID]
				if createdAt, ok := coveredAt[ep.PodcastID]; member && ok && !createdAt.After(effective) {
					decision.Eligible = true
					decision.Reason = LateArrivalEligible
				}
			}
			decisions = append(decisions, decision)
			continue
		}
		decision.CoveringReportID = covering.ReportID
		success, member := executions[covering.JobID][ep.PodcastID]
		if createdAt, ok := coveredAt[ep.PodcastID]; !member || !ok || createdAt.After(covering.Cutoff) {
			decision.Reason = LateArrivalPodcastNotCoveredThen
			decisions = append(decisions, decision)
			continue
		}
		if ep.CreatedAt.After(covering.SelectionAt) {
			// 遗漏期报告选择时还未入库：真正的晚到（含生成期间新入库的候选，
			// 它们的入库时间落在选择时刻与报告持久化之间）。
			decision.Eligible = true
			decision.Reason = LateArrivalEligible
		} else if !success {
			// 当期已入库但该节目抓取失败（不可用）：来源恢复后的首轮补收。
			decision.Eligible = true
			decision.Reason = LateArrivalEligible
		} else {
			decision.Reason = LateArrivalAvailableThen
		}
		decisions = append(decisions, decision)
	}
	return decisions, nil
}

// eligibleLateEpisodeIDs 返回本轮应自然补入的晚到单集 ID（升序，稳定）。
func (rg *ReportGenerator) eligibleLateEpisodeIDs(
	workflow *models.Workflow,
	candidates []models.Episode,
) ([]uint, error) {
	decisions, err := rg.DecideLateArrivals(workflow, candidates)
	if err != nil {
		return nil, err
	}
	ids := make([]uint, 0, len(decisions))
	for _, decision := range decisions {
		if decision.Eligible {
			ids = append(ids, decision.EpisodeID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}

// lateArrivalCandidates 查询扩展回看窗口内的晚到候选：清单专属记录不参与
// （collection_only），仅本轮抓取成功的节目，且排除原窗口起点及之后的时间。
func (rg *ReportGenerator) lateArrivalCandidates(successfulPodcastIDs []uint, extendedStart, windowStart time.Time) ([]models.Episode, error) {
	if len(successfulPodcastIDs) == 0 {
		return nil, nil
	}
	// SQLite 有时会为 deleted_at IS NULL 遍历所有存活集。用一元 +
	// 保留 NULL 语义但排除该索引，让查询从成功节目索引开始。
	var candidates []models.Episode
	seen := make(map[uint]bool, len(successfulPodcastIDs))
	ids := make([]uint, 0, len(successfulPodcastIDs))
	for _, id := range successfulPodcastIDs {
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	for len(ids) > 0 {
		n := min(128, len(ids))
		query := rg.db.Unscoped().Model(&models.Episode{}).
			Select("id, podcast_id, created_at, updated_date, published_date").
			Where("+episodes.deleted_at IS NULL AND episodes.collection_only = ? AND COALESCE(episodes.history_import,0)=0", false).
			Where(workflowEpisodeTime+" >= julianday(?) AND "+workflowEpisodeTime+" < julianday(?)", extendedStart, windowStart).
			Where("episodes.podcast_id IN ?", ids[:n])
		var batch []models.Episode
		err := patrolRead(query, func(q *gorm.DB) error { return q.Find(&batch).Error })
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, batch...)
		ids = ids[n:]
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ID < candidates[j].ID })
	return candidates, nil
}

func (rg *ReportGenerator) includedEpisodeIDs(workflowID uint) (map[uint]struct{}, error) {
	// 收录表由版本化迁移 45 创建；生产启动经 RequireSchemaReady 强制存在。
	// 缺表（局部夹具）按「无收录记录」处理，与 JobFeedAttempt 的守卫同法。
	if !rg.db.Migrator().HasTable(&models.ReportEpisodeInclusion{}) {
		return map[uint]struct{}{}, nil
	}
	var ids []uint
	if err := rg.db.Model(&models.ReportEpisodeInclusion{}).
		Where("workflow_id = ?", workflowID).
		Pluck("episode_id", &ids).Error; err != nil {
		return nil, err
	}
	set := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set, nil
}

// officialReportSelections 读取本工作流正式轮次报告的选择时刻事实。
func (rg *ReportGenerator) officialReportSelections(workflowID uint) ([]reportSelectionRef, error) {
	var rows []struct {
		models.Report
		CoveringJobID uint   `gorm:"column:covering_job_id"`
		TriggeredBy   string `gorm:"column:triggered_by"`
	}
	err := rg.db.
		Table("reports").
		Select("reports.id, reports.time_range_end, reports.generated_at, reports.selected_at, reports.job_id AS covering_job_id, jobs.triggered_by AS triggered_by").
		Joins("JOIN jobs ON jobs.id = reports.job_id AND jobs.deleted_at IS NULL").
		Where("jobs.workflow_id = ? AND reports.deleted_at IS NULL", workflowID).
		Where("jobs.triggered_by IN ?", []string{"cron", "cron-catchup"}).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	refs := make([]reportSelectionRef, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		if row.GeneratedAt.IsZero() {
			continue
		}
		ref := reportSelectionRef{
			ReportID:    row.Report.ID,
			JobID:       row.CoveringJobID,
			Cutoff:      row.GeneratedAt,
			SelectionAt: row.GeneratedAt,
		}
		if row.Report.SelectedAt != nil && !row.Report.SelectedAt.IsZero() {
			ref.SelectionAt = *row.Report.SelectedAt
		}
		if !row.TimeRangeEnd.IsZero() {
			ref.Cutoff = row.TimeRangeEnd
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func (rg *ReportGenerator) podcastCreatedAts(podcastIDs []uint) (map[uint]time.Time, error) {
	if len(podcastIDs) == 0 {
		return map[uint]time.Time{}, nil
	}
	var rows []struct {
		ID        uint
		CreatedAt time.Time
	}
	if err := rg.db.Model(&models.Podcast{}).
		Where("id IN ?", podcastIDs).
		Select("id, created_at").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[uint]time.Time, len(rows))
	for _, row := range rows {
		out[row.ID] = row.CreatedAt
	}
	return out, nil
}

// 缺失执行行无法证明节目当时属于该工作流。
func (rg *ReportGenerator) executionSuccessByJob(jobIDs, podcastIDs []uint) (map[uint]map[uint]bool, error) {
	out := make(map[uint]map[uint]bool)
	if len(jobIDs) == 0 || len(podcastIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		JobID, PodcastID uint
		Status           models.ExecutionStatus
	}
	if err := rg.db.Model(&models.JobExecution{}).Select("job_id,podcast_id,status").Where("job_id IN ? AND podcast_id IN ? AND status IN ?", jobIDs, podcastIDs, []models.ExecutionStatus{models.ExecutionStatusSuccess, models.ExecutionStatusFailed}).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		if out[r.JobID] == nil {
			out[r.JobID] = map[uint]bool{}
		}
		out[r.JobID][r.PodcastID] = out[r.JobID][r.PodcastID] || r.Status == models.ExecutionStatusSuccess
	}
	return out, nil
}

func historyJobIDs(history []reportSelectionRef) []uint {
	ids := make([]uint, 0, len(history))
	seen := make(map[uint]struct{}, len(history))
	for _, ref := range history {
		if _, exists := seen[ref.JobID]; exists {
			continue
		}
		seen[ref.JobID] = struct{}{}
		ids = append(ids, ref.JobID)
	}
	return ids
}

func candidatePodcastIDs(candidates []models.Episode) []uint {
	seen := make(map[uint]struct{}, len(candidates))
	ids := make([]uint, 0, len(candidates))
	for i := range candidates {
		if _, exists := seen[candidates[i].PodcastID]; exists {
			continue
		}
		seen[candidates[i].PodcastID] = struct{}{}
		ids = append(ids, candidates[i].PodcastID)
	}
	return ids
}

// firstCoveringReport 返回截止时间不早于该集发布的第一份正式报告。
func firstCoveringReport(history []reportSelectionRef, publishedAt time.Time) *reportSelectionRef {
	for i := range history {
		if !history[i].Cutoff.Before(publishedAt) {
			return &history[i]
		}
	}
	return nil
}

// persistEpisodeInclusions 把一份正式报告的结构化单集登记为该工作流的正式
// 收录，与报告行同事务生效；重复执行经唯一索引幂等（#756 §01）。
func persistEpisodeInclusions(tx *gorm.DB, workflowID uint, report *models.Report, trigger string) error {
	// 缺表守卫与 includedEpisodeIDs 同法：生产由 schema 门禁保证，夹具按无收录处理。
	if !tx.Migrator().HasTable(&models.ReportEpisodeInclusion{}) {
		return nil
	}
	// Keep every write inside the report transaction. Eight bound fields per
	// episode exceed SQLite's parameter budget on an unrestricted first run.
	const batchSize = 100
	ids := storedReportEpisodeIDs(report)
	for batch := range slices.Chunk(ids, batchSize) {
		rows := make([]models.ReportEpisodeInclusion, len(batch))
		for i, id := range batch {
			rows[i] = models.ReportEpisodeInclusion{
				WorkflowID: workflowID, EpisodeID: id, ReportID: report.ID,
				JobID: report.JobID, Trigger: trigger,
			}
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
			return err
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var count int64
	if err := tx.Model(&models.ReportEpisodeInclusion{}).Where("workflow_id=? AND report_id=? AND episode_id IN ?", workflowID, report.ID, database.IDList(ids)).Count(&count).Error; err != nil {
		return err
	}
	if count != int64(len(ids)) {
		return fmt.Errorf("正式单集已被其他报告收录")
	}
	return nil
}

func (rg *ReportGenerator) excludeClaimed(query *gorm.DB, job *models.Job, reportID uint) *gorm.DB {
	if !models.OfficialReportTrigger(job.TriggeredBy) || !rg.db.Migrator().HasTable(&models.ReportEpisodeInclusion{}) {
		return query
	}
	return query.Where("episodes.id NOT IN (?)", rg.db.Model(&models.ReportEpisodeInclusion{}).Select("episode_id").Where("workflow_id=? AND report_id<>?", job.WorkflowID, reportID))
}
