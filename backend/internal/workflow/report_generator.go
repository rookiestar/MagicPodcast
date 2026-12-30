package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/llm"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"
	"magicpodcast/internal/utils"

	"gorm.io/gorm"
)

// ReportGenerator 报告生成器
type ReportGenerator struct {
	db         *gorm.DB
	summarizer SummarizerInterface
}

// SummarizerInterface 摘要生成器接口（避免循环依赖）
type SummarizerInterface interface {
	GenerateForReport(ctx context.Context, data []llm.EpisodeReportData, workflowName string, userPrompt string, options llm.SummaryOptions) (*llm.SummaryResult, error)
}

// NewReportGenerator 创建报告生成器
func NewReportGenerator(db *gorm.DB, summarizer SummarizerInterface) *ReportGenerator {
	return &ReportGenerator{
		db:         db,
		summarizer: summarizer,
	}
}

// EpisodeReportData 报告数据结构
type EpisodeReportData struct {
	PodcastID       uint
	PodcastTitle    string
	PodcastFeedURL  string
	PodcastCoverURL string
	Episodes        []EpisodeDetail
}

// EpisodeDetail 单集详情
type EpisodeDetail struct {
	EpisodeID     uint // real library episode id; required for homepage interactivity (#90)
	Title         string
	ShowNotes     string
	PublishedDate time.Time
	UpdatedDate   *time.Time
	EpisodeNo     string
	Duration      int
	ImageURL      string
	Link          string
	XYZID         string // 小宇宙ID
	QRCode        string // 小宇宙二维码（base64编码）
	QRCodeError   bool   // 二维码生成失败标记
}

// FeedCoverageSummary makes network coverage explicit in the report. A
// successful parse with zero matching episodes is different from a Feed that
// never reached its first attempt.
type FeedCoverageSummary struct {
	Total       int
	Attempted   int
	Successes   int
	Failures    int
	Unattempted int
}

// ConvertToLLMReportData 转换为 LLM 包所需的数据格式。
func ConvertToLLMReportData(data []EpisodeReportData) []llm.EpisodeReportData {
	result := make([]llm.EpisodeReportData, len(data))

	for i, podcast := range data {
		episodes := make([]llm.EpisodeDetail, len(podcast.Episodes))
		for j, ep := range podcast.Episodes {
			episodes[j] = llm.EpisodeDetail{
				Title:         ep.Title,
				ShowNotes:     ep.ShowNotes,
				PublishedDate: ep.PublishedDate,
				UpdatedDate:   ep.UpdatedDate,
				EpisodeNo:     ep.EpisodeNo,
				Link:          ep.Link,
				XYZID:         ep.XYZID,
				QRCode:        ep.QRCode,
				QRCodeError:   ep.QRCodeError,
			}
		}

		result[i] = llm.EpisodeReportData{
			PodcastID:      podcast.PodcastID,
			PodcastTitle:   podcast.PodcastTitle,
			PodcastFeedURL: podcast.PodcastFeedURL,
			Episodes:       episodes,
		}
	}

	return result
}

// GenerateForJob 为Job生成报告
func (rg *ReportGenerator) GenerateForJob(ctx context.Context, job *models.Job) (*models.Report, error) {
	return rg.generateForJob(ctx, job, nil, "")
}

func (rg *ReportGenerator) generateForJob(ctx context.Context, job *models.Job, run *models.Workflow, terminal models.JobStatus) (*models.Report, error) {
	reportStarted := time.Now()
	timing := job.Timing
	if timing != nil {
		defer func() {
			elapsed := time.Since(reportStarted).Milliseconds()
			if timing.Summary != nil {
				elapsed -= *timing.Summary
			}
			timing.Report = &elapsed
		}()
	}
	jobID := job.ID
	defer func() {
		logger.Infof("workflow timing job=%d phase=report_including_summary ms=%d", jobID, time.Since(reportStarted).Milliseconds())
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	// 重新从数据库查询Job，确保操作的是最新记录
	var freshJob models.Job
	if err := rg.db.First(&freshJob, job.ID).Error; err != nil {
		return nil, fmt.Errorf("查询Job失败: %w", err)
	}
	job = &freshJob
	if terminal != "" {
		if ctx.Err() == context.Canceled {
			return nil, ctx.Err()
		}
		if job.Status != models.JobStatusFinalizing {
			return nil, fmt.Errorf("任务 %d 已停止，跳过生成", job.ID)
		}
	}
	var existing models.Report
	found := rg.db.Where("job_id=?", job.ID).Limit(1).Find(&existing)
	if found.Error != nil {
		return nil, found.Error
	}
	if found.RowsAffected > 0 {
		if terminal != "" {
			return nil, fmt.Errorf("任务 %d 已生成报告，需核对交付状态", job.ID)
		}
		return &existing, nil
	}

	// 1. 获取工作流配置以确定时间范围
	var workflow models.Workflow
	if err := rg.db.First(&workflow, job.WorkflowID).Error; err != nil {
		return nil, fmt.Errorf("获取工作流配置失败: %w", err)
	}

	// A concurrent edit should only affect selection in the next run.
	// Keep model and delivery settings current, even when rules are frozen.
	hasOriginalRules := job.Selection != nil || run != nil
	if run == nil {
		run = &workflow
	}
	if job.Selection != nil {
		frozen := *run
		frozen.RulesConfig = job.Selection.Rules
		run = &frozen
	}
	timeRangeMode, timeRangeStart, timeRangeEnd, err := jobEpisodeWindow(job, run, run.RulesConfig.TimeRange)
	if err != nil {
		return nil, fmt.Errorf("计算时间范围失败: %w", err)
	}

	// 3. 收集匹配的episodes（按时间窗口扫描；定时轮次另含符合条件的晚到单集）。
	// SelectionAt 是选集查询时刻：生成期间新入库的候选不属于本轮，留待下一轮
	// 按晚到规则补收（#756 §01）。
	selectedAt := time.Now()
	reportData, err := rg.collectMatchedEpisodes(job, run, timeRangeMode, timeRangeStart, timeRangeEnd)
	if err != nil {
		return nil, fmt.Errorf("收集报告数据失败: %w", err)
	}

	coverage := rg.feedCoverage(job)

	// 4. 生成LLM摘要（如果启用）。抓取完成与摘要完成独立：摘要失败不改变 Job 完成语义。
	logger.Debugf("[ReportGenerator] LLMEnabled=%v, SummarizerNil=%v, MatchedEpisodes=%d",
		workflow.RulesConfig.LLMEnabled, rg.summarizer == nil, len(reportData))

	draft := &models.Report{}
	if len(reportData) == 0 {
		logger.Infof("⏭️  [JobID=%d] 没有匹配的单集，跳过LLM摘要生成", job.ID)
	} else if !workflow.RulesConfig.LLMEnabled || rg.summarizer == nil {
		draft.LLMError = models.LLMErrorDisabled
	} else {
		logger.Infof("🤖 开始生成LLM摘要 [JobID=%d]", job.ID)
		summaryStarted := time.Now()
		result, err := rg.summarize(ctx, &workflow, reportData)
		if timing != nil {
			elapsed := time.Since(summaryStarted).Milliseconds()
			timing.Summary = &elapsed
		}
		logger.Infof("workflow timing job=%d phase=remote_summary ms=%d ok=%t",
			job.ID, time.Since(summaryStarted).Milliseconds(), err == nil)
		ApplyLLMOutcomeWithCoverage(draft, rg.countEpisodes(reportData), result, err, false)
		if err != nil {
			logger.Warnf("LLM摘要生成失败 [JobID=%d]: %v", job.ID, err)
		} else {
			logger.Infof("✅ LLM摘要生成成功 [JobID=%d, Tokens=%d]", job.ID, draft.LLMTokensUsed)
		}
	}

	markdown := rg.generateMarkdown(job, reportData, timeRangeStart, timeRangeEnd, string(timeRangeMode), workflow.Name, draft.LLMTokensUsed, draft.LLMModelUsed, coverage)
	if strings.TrimSpace(draft.LLMSummary) != "" {
		markdown = ReplaceOrInsertLLMSummary(markdown, draft.LLMSummary)
	}

	// 6. 使用事务创建Report记录并更新Job（确保原子性）
	matchedCount := rg.countEpisodes(reportData)
	structured := rg.buildStructuredEpisodes(reportData)
	// Every persisted report is a homepage report. The legacy workflow publish
	// flag and manually selected type no longer gate visibility; the cycle is
	// derived from the workflow schedule so every job follows the same rule.
	publishToHomepage := true
	reportType := string(models.InferHomepageReportType(workflow.Schedule))
	report := &models.Report{
		JobID:          job.ID,
		Title:          fmt.Sprintf("%s - %s", workflow.Name, job.CreatedAt.Format("2006-01-02 15:04:05")),
		Content:        markdown,
		Summary:        rg.generateSummary(job, reportData),
		EpisodesCount:  matchedCount, // 历史字段，保留兼容
		PodcastsCount:  len(reportData),
		MatchedCount:   matchedCount, // 新增：实际匹配的单集数
		TimeRangeStart: timeRangeStart,
		TimeRangeEnd:   timeRangeEnd,
		TimeRangeMode:  string(timeRangeMode),
		GeneratedAt:    time.Now(),
		SelectedAt:     &selectedAt,
		Format:         "markdown",
		FileSize:       len(markdown),
		// Homepage snapshot + structured episodes share this generation run (#90).
		PublishToHomepage:  publishToHomepage,
		ReportType:         reportType,
		WorkflowName:       workflow.Name,
		StructuredEpisodes: structured,
		// LLM相关字段
		LLMSummary:         draft.LLMSummary,
		LLMModelUsed:       draft.LLMModelUsed,
		LLMTokensUsed:      draft.LLMTokensUsed,
		LLMError:           draft.LLMError,
		LLMErrorKind:       draft.LLMErrorKind,
		LLMSummaryTotal:    draft.LLMSummaryTotal,
		LLMSummaryCovered:  draft.LLMSummaryCovered,
		LLMCoverageLimited: draft.LLMCoverageLimited,
		LLMAttempts:        draft.LLMAttempts,
		LLMAttemptTokens:   draft.LLMAttemptTokens,
	}

	// 使用事务确保Report创建、正式收录登记、执行历史计数与Job更新的原子性
	//（#756 §01：报告保存、选集记录和计数一起生效）。Report.JobID is unique:
	// if a prior attempt already persisted a report, reuse it instead of failing
	// (idempotent finalize after process restart mid-report) — 收录行已随该报告
	// 同事务提交，这里直接复用即可，不会产生重复收录。
	official := models.OfficialReportTrigger(job.TriggeredBy)
	err = rg.db.Transaction(func(tx *gorm.DB) error {
		var existing models.Report
		prior := tx.Where("job_id=?", job.ID).Limit(1).Find(&existing)
		if prior.Error != nil {
			return prior.Error
		}
		if prior.RowsAffected == 1 {
			if terminal != "" {
				return fmt.Errorf("任务 %d 已生成报告，需核对交付状态", job.ID)
			}
			*report = existing
			return nil
		}
		// Another period may have published while this report was awaiting
		// its summary. Refill freed slots using this run's frozen rules in the
		// same transaction. Never deliver or re-request the obsolete summary.
		if official && job.Selection != nil && matchedCount > 0 {
			var conflict int64
			if err := tx.Model(&models.ReportEpisodeInclusion{}).Where("workflow_id=? AND episode_id IN ?", job.WorkflowID, database.IDList(storedReportEpisodeIDs(report))).Count(&conflict).Error; err != nil {
				return err
			}
			if conflict > 0 {
				locked := NewReportGenerator(tx, nil)
				selectedAt = time.Now()
				reportData, err = locked.collectMatchedEpisodes(job, run, timeRangeMode, timeRangeStart, timeRangeEnd)
				if err != nil {
					return err
				}
				matchedCount = locked.countEpisodes(reportData)
				report.StructuredEpisodes = locked.buildStructuredEpisodes(reportData)
				report.EpisodesCount, report.MatchedCount, report.PodcastsCount = matchedCount, matchedCount, len(reportData)
				report.Content = locked.generateMarkdown(job, reportData, timeRangeStart, timeRangeEnd, string(timeRangeMode), workflow.Name, 0, "", coverage)
				report.Summary = locked.generateSummary(job, reportData)
				report.FileSize = len(report.Content)
				report.LLMSummary, report.LLMModelUsed, report.LLMErrorKind, report.LLMCoverageLimited = "", "", "", ""
				report.LLMSummaryTotal, report.LLMSummaryCovered, report.LLMTokensUsed = 0, 0, 0
				if workflow.RulesConfig.LLMEnabled && matchedCount > 0 {
					report.LLMError = "跨期收录已变化，原摘要已隐藏，需复核"
				} else {
					report.LLMError = models.LLMErrorDisabled
				}
			}
		}
		if err := tx.Create(report).Error; err != nil {
			return fmt.Errorf("保存报告失败: %w", err)
		}

		if (job.TriggeredBy == "cron" || job.TriggeredBy == "cron-catchup") && tx.Migrator().HasTable(&models.FeedGap{}) {
			if err := registerReportGaps(tx, job, report); err != nil {
				return err
			}
			// Freeze only selection criteria, never prompts or delivery settings.
			rules := run.RulesConfig
			selection := models.RulesConfig{MinDuration: rules.MinDuration, Keywords: rules.Keywords, ExcludeWords: rules.ExcludeWords, MaxResults: rules.MaxResults}
			if hasOriginalRules {
				if err := tx.Model(&models.FeedGap{}).Where("job_id=? AND report_id=? AND selection IS NULL", job.ID, report.ID).Update("selection", selection).Error; err != nil {
					return err
				}
			}
		}

		// 正式轮次：登记跨期收录去重；手动运行不抢占正式收录。
		if official {
			if err := persistEpisodeInclusions(tx, workflow.ID, report, job.TriggeredBy); err != nil {
				return fmt.Errorf("登记正式收录失败: %w", err)
			}
		}

		if err := saveMatchedCounts(tx, job.ID, reportData); err != nil {
			return err
		}
		if official && job.Selection != nil && tx.Migrator().HasTable(&models.ReportRevision{}) {
			if err := sealOriginalReport(tx, report); err != nil {
				return err
			}
		}

		// Publish the body, claims, counters and readable status together.
		// Standalone generation leaves the caller's lifecycle unchanged.
		update := tx.Model(&models.Job{}).Where("id=?", job.ID)
		fields := map[string]any{"episodes_matched": matchedCount}
		if terminal != "" {
			if ctx.Err() == context.Canceled {
				return ctx.Err()
			}
			update = update.Where("status=?", models.JobStatusFinalizing)
			// Persist uncertainty before the first possible external write. A crash
			// or a failed timing update must leave the report readable without a resend.
			if timing != nil && timing.MailStatus == models.MailUnconfirmed {
				pending, err := json.Marshal(timing)
				if err != nil {
					return fmt.Errorf("记录邮件待确认状态失败: %w", err)
				}
				fields["timing"] = string(pending)
			}
			fields["status"] = reportTerminal(job, terminal, matchedCount)
			fields["end_time"] = report.GeneratedAt
		}
		result := update.Updates(fields)
		if result.Error != nil {
			return fmt.Errorf("报告提交失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("任务 %d 已失效，撤销本次报告写入", job.ID)
		}
		return nil
	})

	if err != nil {
		return nil, err
	}

	logger.Infof("✅ 已更新Job的episodes_matched [JobID=%d, Matched=%d]", job.ID, matchedCount)

	return report, nil
}

func (rg *ReportGenerator) summarize(ctx context.Context, workflow *models.Workflow, data []EpisodeReportData) (*llm.SummaryResult, error) {
	options := llm.SummaryOptions{
		Model:       workflow.RulesConfig.LLMModel,
		Temperature: workflow.RulesConfig.LLMTemperature,
		MaxTokens:   workflow.RulesConfig.LLMMaxTokens,
		MaxEpisodes: workflow.RulesConfig.LLMMaxEpisodes,
	}
	if options.Temperature == 0 {
		options.Temperature = 0.7
	}
	if options.MaxEpisodes == 0 {
		options.MaxEpisodes = 20
	}
	return rg.summarizer.GenerateForReport(ctx, ConvertToLLMReportData(data), workflow.Name, workflow.RulesConfig.LLMUserPrompt, options)
}

func (rg *ReportGenerator) feedCoverage(job *models.Job) FeedCoverageSummary {
	coverage := FeedCoverageSummary{}
	if job == nil || rg == nil || rg.db == nil {
		return coverage
	}
	coverage.Total = job.PodcastsProcessed
	var executions []models.JobExecution
	if err := rg.db.Where("job_id = ?", job.ID).Find(&executions).Error; err != nil {
		return coverage
	}
	if attempts, err := ListFeedAttempts(rg.db, job.ID); err == nil && len(attempts) > 0 {
		summary := BuildRootCauseSummary(IncludeRecordedPublicFallbacks(attempts, executions))
		coverage.Total = summary.TotalFeeds
		coverage.Attempted = summary.AttemptedFeeds
		coverage.Successes = summary.FinalSuccesses
		coverage.Failures = summary.FinalFailures
		coverage.Unattempted = summary.UnattemptedFeeds
		if job.PodcastsProcessed > coverage.Total {
			coverage.Total = job.PodcastsProcessed
			coverage.Unattempted = coverage.Total - coverage.Attempted
		}
		return coverage
	}

	coverage.Attempted = len(executions)
	for _, execution := range executions {
		switch execution.Status {
		case models.ExecutionStatusSuccess:
			coverage.Successes++
		case models.ExecutionStatusFailed:
			coverage.Failures++
		}
	}
	if coverage.Total < coverage.Attempted {
		coverage.Total = coverage.Attempted
	}
	coverage.Unattempted = coverage.Total - coverage.Attempted
	return coverage
}

// SQLite stores legacy episode timestamps with their original offsets. Compare
// the instants instead of ordering the formatted timestamp strings.
const workflowEpisodeTime = "julianday(COALESCE(updated_date, published_date))"

func workflowEpisodesInWindow(db *gorm.DB, start, end time.Time) *gorm.DB {
	return db.Model(&models.Episode{}).
		Where("episodes.collection_only = ?", false).
		Where(workflowEpisodeTime+" BETWEEN julianday(?) AND julianday(?)", start, end)
}

// jobEpisodeWindow 计算报告的时间窗口。定时轮次以计划截止时刻为锚；漏跑
// 追赶固定到错过的 NextRunAt（原计划截止），不随实际补跑时刻漂移（#756 §01）。
func jobEpisodeWindow(job *models.Job, workflow *models.Workflow, days int) (utils.TimeRangeMode, time.Time, time.Time, error) {
	if job.Selection != nil {
		s := job.Selection
		if s.Order != episodeOrder || !s.Until.After(s.From) {
			return "", time.Time{}, time.Time{}, fmt.Errorf("原期选集依据无效")
		}
		return utils.TimeRangeMode(s.Mode), s.From, s.Until, nil
	}
	mode := utils.TimeRangeModeManual
	triggeredAt := job.CreatedAt
	if job.TriggeredBy == "cron" || job.TriggeredBy == "cron-catchup" {
		mode = utils.TimeRangeModeDaily
		if job.StartTime != nil {
			triggeredAt = *job.StartTime
		}
		if job.PlannedAt != nil {
			triggeredAt = *job.PlannedAt
		} else if workflow != nil && workflow.NextRunAt != nil && !workflow.NextRunAt.After(triggeredAt) {
			triggeredAt = *workflow.NextRunAt
		}
	}
	if days <= 0 || workflow != nil && (workflow.RulesConfig.SinceLastUpdate() || workflow.RulesConfig.TimeRangeMode == "all_time") {
		if triggeredAt.IsZero() {
			triggeredAt = time.Now()
		}
		return mode, time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), triggeredAt, nil
	}
	start, end, err := utils.GetTimeRangeWindow(mode, days, triggeredAt)
	return mode, start, end, err
}

// collectMatchedEpisodes 收集在时间窗口内匹配的episodes（优化N+1查询）。
// 定时轮次把符合条件的晚到单集自然并入同一选集：与其他条目同规则排序、
// 保留真实发布日期、参与摘要（#756 §01），不做任何「补收」标记。
func (rg *ReportGenerator) collectMatchedEpisodes(job *models.Job, workflow *models.Workflow, mode utils.TimeRangeMode, start, end time.Time) ([]EpisodeReportData, error) {
	var lateIDs []uint
	if scheduledLateArrivalEnabled(job, workflow, mode) {
		ids, err := rg.lateArrivalSelectionIDs(job, workflow, start)
		if err != nil {
			return nil, err
		}
		lateIDs = ids
	}
	var query *gorm.DB
	if len(lateIDs) > 0 {
		// 显式括号把窗口条件与晚到 ID 并成同组，外层再统一排除清单专属。
		query = rg.db.Model(&models.Episode{}).
			Where("episodes.collection_only = ?", false).
			Where("("+workflowEpisodeTime+" BETWEEN julianday(?) AND julianday(?) OR episodes.id IN ?)", start, end, database.IDList(lateIDs))
	} else {
		query = workflowEpisodesInWindow(rg.db, start, end)
	}
	return rg.collectReportEpisodes(job, rg.excludeClaimed(query, job, 0), workflow.RulesConfig)
}

// lateArrivalSelectionIDs 计算本轮定时报告应补入的晚到单集。
func (rg *ReportGenerator) lateArrivalSelectionIDs(job *models.Job, workflow *models.Workflow, windowStart time.Time) ([]uint, error) {
	var successfulPodcastIDs []uint
	if err := rg.db.Model(&models.JobExecution{}).
		Where("job_id = ? AND status = ? AND podcast_id IS NOT NULL", job.ID, models.ExecutionStatusSuccess).
		Distinct("podcast_id").
		Pluck("podcast_id", &successfulPodcastIDs).Error; err != nil {
		return nil, err
	}
	if len(successfulPodcastIDs) == 0 {
		return nil, nil
	}
	lookback := ScheduledFetchLookbackDays(workflow.RulesConfig.TimeRange)
	extendedStart := windowStart.AddDate(0, 0, -(lookback - workflow.RulesConfig.TimeRange))
	candidates, err := rg.lateArrivalCandidates(successfulPodcastIDs, extendedStart, windowStart)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	return rg.eligibleLateEpisodeIDs(workflow, candidates)
}

func (rg *ReportGenerator) collectReportEpisodes(job *models.Job, episodeQuery *gorm.DB, selection ...models.RulesConfig) ([]EpisodeReportData, error) {
	executions, err := rg.selectionExecutions(job)
	if err != nil {
		return nil, err
	}

	if len(executions) == 0 {
		return []EpisodeReportData{}, nil
	}

	// 收集所有 podcast IDs 和建立 execution 映射
	podcastIDs := make([]uint, 0, len(executions))
	executionMap := make(map[uint]models.JobExecution)
	for _, exec := range executions {
		if exec.PodcastID != nil {
			if _, seen := executionMap[*exec.PodcastID]; !seen {
				podcastIDs = append(podcastIDs, *exec.PodcastID)
			}
			executionMap[*exec.PodcastID] = exec
		}
	}

	if len(podcastIDs) == 0 {
		return []EpisodeReportData{}, nil
	}

	// 批量查询所有相关的 episodes（优化 N+1 查询）
	var rules models.RulesConfig
	if len(selection) > 0 {
		rules = selection[0]
	}
	// Keep each show's selection in one batch. A single OR over the entire
	// subscription list can exceed SQLite's expression depth (1000).
	if job.Selection != nil {
		episodeQuery = episodeQuery.Where("COALESCE(episodes.history_import,0)=0")
	}
	episodesByPodcast := make(map[uint][]models.Episode)
	for batch := range slices.Chunk(podcastIDs, 128) {
		query := episodeQuery.Session(&gorm.Session{}).Where("episodes.podcast_id IN ?", batch)
		if rules.SinceLastUpdate() {
			bounds := rg.db.Session(&gorm.Session{NewDB: true}).Where("1=0")
			for _, id := range batch {
				from, err := originalStart(rg.db, job, id, nil, executionMap[id].LogInfo)
				if err != nil {
					return nil, err
				}
				if from == nil {
					bounds = bounds.Or("episodes.podcast_id=?", id)
				} else {
					bounds = bounds.Or("(episodes.podcast_id=? AND "+workflowEpisodeTime+">julianday(?))", id, *from)
				}
			}
			query = query.Where(bounds)
		}
		var episodes []models.Episode
		err := query.Select("id,podcast_id,title,show_notes,published_date,updated_date,episode_no,duration,image_url,link").
			Order("podcast_id, " + episodeOrder).Find(&episodes).Error
		if err != nil {
			return nil, err
		}
		for _, ep := range episodes {
			if rules.MaxResults > 0 && len(episodesByPodcast[ep.PodcastID]) >= rules.MaxResults {
				continue
			}
			if rules.MatchesEpisode(ep.Title, ep.ShowNotes, ep.Duration) {
				episodesByPodcast[ep.PodcastID] = append(episodesByPodcast[ep.PodcastID], ep)
			}
		}
	}

	return rg.renderEpisodeGroups(executionMap, episodesByPodcast)
}

func (rg *ReportGenerator) renderEpisodeGroups(executionMap map[uint]models.JobExecution, episodesByPodcast map[uint][]models.Episode) ([]EpisodeReportData, error) {
	// Stable podcast order: by newest matched episode, then podcast id.
	sortedPodcastIDs := make([]uint, 0, len(executionMap))
	for podcastID := range executionMap {
		if episodes, ok := episodesByPodcast[podcastID]; ok && len(episodes) > 0 {
			sortedPodcastIDs = append(sortedPodcastIDs, podcastID)
		}
	}
	sort.SliceStable(sortedPodcastIDs, func(i, j int) bool {
		left := episodesByPodcast[sortedPodcastIDs[i]][0]
		right := episodesByPodcast[sortedPodcastIDs[j]][0]
		leftTime := left.PublishedDate
		if left.UpdatedDate != nil && left.UpdatedDate.After(leftTime) {
			leftTime = *left.UpdatedDate
		}
		rightTime := right.PublishedDate
		if right.UpdatedDate != nil && right.UpdatedDate.After(rightTime) {
			rightTime = *right.UpdatedDate
		}
		if !leftTime.Equal(rightTime) {
			return leftTime.After(rightTime)
		}
		return sortedPodcastIDs[i] < sortedPodcastIDs[j]
	})

	// Podcast covers for structured homepage episodes (not inferred from Markdown).
	coverByPodcast := make(map[uint]string, len(sortedPodcastIDs))
	if len(sortedPodcastIDs) > 0 {
		var podcasts []models.Podcast
		if err := rg.db.Select("id", "cover_url", "custom_cover_url").
			Where("id IN ?", database.IDList(sortedPodcastIDs)).
			Find(&podcasts).Error; err == nil {
			for _, podcast := range podcasts {
				cover := podcast.CustomCoverURL
				if cover == "" {
					cover = podcast.CoverURL
				}
				coverByPodcast[podcast.ID] = cover
			}
		}
	}

	// 构建 reportData
	var reportData []EpisodeReportData
	for _, podcastID := range sortedPodcastIDs {
		exec := executionMap[podcastID]
		episodes := episodesByPodcast[podcastID]

		// 转换为报告数据结构
		episodeDetails := make([]EpisodeDetail, len(episodes))
		for i, ep := range episodes {
			// 提取小宇宙episode ID（从link中）
			var xyzID string
			if ep.Link != "" {
				// 解析小宇宙链接：https://www.xiaoyuzhoufm.com/episode/{id}?utm_source=rss
				parts := strings.Split(ep.Link, "/")
				if len(parts) >= 5 && parts[3] == "episode" {
					xyzID = strings.Split(parts[4], "?")[0] // 去掉URL参数
				}
			}

			// 生成二维码
			var qrCode string
			var qrCodeError bool // 默认无错误
			if xyzID != "" {
				var err error
				qrCode, err = utils.GenerateQRCodeForEpisode(xyzID, 128)
				if err != nil {
					// 标记二维码生成失败，但不中断流程
					qrCodeError = true
					logger.Warnf("⚠️  生成二维码失败 [EpisodeID=%d, XYZID=%s]: %v", ep.ID, xyzID, err)
				}
			}

			episodeDetails[i] = EpisodeDetail{
				EpisodeID:     ep.ID,
				Title:         ep.Title,
				ShowNotes:     utils.ShowNotesToMarkdown(ep.ShowNotes),
				PublishedDate: ep.PublishedDate,
				UpdatedDate:   ep.UpdatedDate,
				EpisodeNo:     ep.EpisodeNo,
				Duration:      ep.Duration,
				ImageURL:      ep.ImageURL,
				Link:          ep.Link,
				XYZID:         xyzID,
				QRCode:        qrCode,
				QRCodeError:   qrCodeError, // 记录二维码生成是否失败
			}
		}

		reportData = append(reportData, EpisodeReportData{
			PodcastID:       podcastID,
			PodcastTitle:    exec.PodcastTitle,
			PodcastFeedURL:  exec.PodcastFeedURL,
			PodcastCoverURL: coverByPodcast[podcastID],
			Episodes:        episodeDetails,
		})
	}

	return reportData, nil
}

// buildStructuredEpisodes produces ordered report episodes with real episode IDs.
// Only items with EpisodeID > 0 are included; Markdown is never parsed for identity.
// Show Notes become Context only — never Recommendation (#93).
func (rg *ReportGenerator) buildStructuredEpisodes(data []EpisodeReportData) models.ReportEpisodeList {
	if len(data) == 0 {
		return nil
	}
	out := make(models.ReportEpisodeList, 0)
	order := 1
	for _, podcast := range data {
		for _, ep := range podcast.Episodes {
			if ep.EpisodeID == 0 {
				continue
			}
			imageURL := ep.ImageURL
			published := ""
			if !ep.PublishedDate.IsZero() {
				published = ep.PublishedDate.UTC().Format(time.RFC3339)
			}
			out = append(out, models.ReportEpisode{
				EpisodeID:       ep.EpisodeID,
				Order:           order,
				PodcastID:       podcast.PodcastID,
				PodcastTitle:    podcast.PodcastTitle,
				PodcastCoverURL: podcast.PodcastCoverURL,
				EpisodeTitle:    ep.Title,
				EpisodeNo:       ep.EpisodeNo,
				Duration:        ep.Duration,
				PublishedDate:   published,
				ImageURL:        imageURL,
				// Keep the raw source value so the shared frontend planner can
				// distinguish missing links from rejected non-empty candidates.
				Link: ep.Link,
				// No per-episode report rationale is produced today; leave empty so UI degrades explicitly.
				Recommendation: "",
				Context:        models.ReportEpisodeContext(ep.ShowNotes),
			})
			order++
		}
	}
	return out
}

// generateMarkdown 生成Markdown内容
func (rg *ReportGenerator) generateMarkdown(job *models.Job, data []EpisodeReportData, timeRangeStart, timeRangeEnd time.Time, timeRangeMode string, workflowName string, llmTokensUsed int, llmModelUsed string, coverage FeedCoverageSummary) string {
	var builder strings.Builder

	// 报告标题（简化时间格式：只到分钟）
	builder.WriteString(fmt.Sprintf("# %s - %s\n\n", workflowName, job.CreatedAt.Format("2006-01-02 15:04")))

	// 紧凑元数据卡片（引用块）
	totalEpisodes := rg.countEpisodes(data)
	timeWindowDesc := rg.formatTimeWindow(timeRangeStart, timeRangeEnd)

	// 基础元数据行
	metaLine := fmt.Sprintf(
		"> **🕐 执行**: %s | **⏱️ 窗口**: %s (%s) | **📊 统计**: %d节目/%d单集",
		job.CreatedAt.Format("2006-01-02 15:04:05"),
		timeWindowDesc,
		job.TriggeredBy, // 显示触发模式
		len(data),
		totalEpisodes,
	)

	// 如果使用了 LLM，追加 token 统计
	if llmTokensUsed > 0 && llmModelUsed != "" {
		tokenStr := formatTokenCount(llmTokensUsed)
		metaLine += fmt.Sprintf(" | **🤖 AI**: %s (%s)", tokenStr, llmModelUsed)
	}

	metaLine += "\n\n"
	builder.WriteString(metaLine)
	if coverage.Total > 0 {
		builder.WriteString(fmt.Sprintf("> **📡 Feed覆盖**: %d/%d 已尝试 | %d 成功 | %d 失败 | %d 未尝试\n\n",
			coverage.Attempted, coverage.Total, coverage.Successes, coverage.Failures, coverage.Unattempted))
	}

	if job.Selection != nil && (coverage.Failures > 0 || coverage.Unattempted > 0) {
		builder.WriteString("> 部分节目仍待核实，已收录符合条件的可用单集。\n\n")
	}
	builder.WriteString("---\n\n")

	// 按播客分组
	if len(data) > 0 {
		builder.WriteString("## 📝 单集详情\n\n")

		for _, podcast := range data {
			// 节目名称
			builder.WriteString(fmt.Sprintf("### 节目名称：%s\n\n", podcast.PodcastTitle))
			builder.WriteString(fmt.Sprintf("**RSS源**: %s\n\n", podcast.PodcastFeedURL))
			builder.WriteString(fmt.Sprintf("**单集数量**: %d\n\n", len(podcast.Episodes)))

			for _, ep := range podcast.Episodes {
				// 单集标题（不使用序号）
				builder.WriteString(fmt.Sprintf("#### 单集名称：%s\n\n", ep.Title))

				// 元数据行
				if ep.EpisodeNo != "" {
					builder.WriteString(fmt.Sprintf("**期号**: %s | ", ep.EpisodeNo))
				}
				builder.WriteString(fmt.Sprintf("**发布时间**: %s", ep.PublishedDate.Format("2006-01-02 15:04")))

				if ep.UpdatedDate != nil {
					builder.WriteString(fmt.Sprintf(" | **更新时间**: %s", ep.UpdatedDate.Format("2006-01-02 15:04")))
				}
				builder.WriteString("\n\n")

				// 小宇宙二维码或错误提示
				if ep.QRCodeError {
					builder.WriteString("**⚠️ 二维码生成失败**\n\n")
				} else if ep.QRCode != "" {
					builder.WriteString(fmt.Sprintf("![二维码](%s)\n\n", ep.QRCode))
				}

				if ep.Link != "" {
					builder.WriteString(fmt.Sprintf("**链接**: [%s](%s)\n\n", ep.Link, ep.Link))
				}

				// Show Notes
				showNotes := strings.TrimSpace(ep.ShowNotes)
				if showNotes != "" {
					builder.WriteString("**节目详情**:\n\n")
					builder.WriteString(showNotes)
					builder.WriteString("\n\n")
				}

				builder.WriteString("---\n\n")
			}
		}
	} else {
		builder.WriteString("## 📝 单集详情\n\n")
		builder.WriteString("本次执行在指定时间窗口内未匹配到单集内容。\n")
	}

	return builder.String()
}

// generateSummary 生成摘要
func (rg *ReportGenerator) generateSummary(job *models.Job, data []EpisodeReportData) string {
	totalEpisodes := rg.countEpisodes(data)
	qrCodeErrors := rg.countQRCodeErrors(data)

	summary := fmt.Sprintf("处理了 %d 个节目，共 %d 个单集", len(data), totalEpisodes)
	if qrCodeErrors > 0 {
		summary += fmt.Sprintf("（%d 个单集二维码生成失败）", qrCodeErrors)
	}
	return summary
}

// countEpisodes 统计总episode数
func (rg *ReportGenerator) countEpisodes(data []EpisodeReportData) int {
	count := 0
	for _, podcast := range data {
		count += len(podcast.Episodes)
	}
	return count
}

// countQRCodeErrors 统计二维码生成失败的数量
func (rg *ReportGenerator) countQRCodeErrors(data []EpisodeReportData) int {
	count := 0
	for _, podcast := range data {
		for _, ep := range podcast.Episodes {
			if ep.QRCodeError {
				count++
			}
		}
	}
	return count
}

// formatTime 格式化时间指针
func formatTime(t *time.Time) string {
	if t == nil {
		return "N/A"
	}
	return t.Format("2006-01-02 15:04:05")
}

// formatTimeWindow 格式化时间窗口为人类可读的描述
func (rg *ReportGenerator) formatTimeWindow(start, end time.Time) string {
	if start.IsZero() {
		return "不限起始日期，截至" + end.Format("2006-01-02 15:04")
	}
	duration := end.Sub(start)

	days := int(duration.Hours() / 24)
	hours := int(duration.Hours()) % 24

	if days > 0 {
		if hours > 0 {
			return fmt.Sprintf("%d天%d小时", days, hours)
		}
		return fmt.Sprintf("%d天", days)
	}

	hours = int(duration.Hours())
	if hours > 0 {
		return fmt.Sprintf("%d小时", hours)
	}

	minutes := int(duration.Minutes())
	return fmt.Sprintf("%d分钟", minutes)
}

// formatTokenCount 格式化token数量（人类可读）
func formatTokenCount(tokens int) string {
	if tokens == 0 {
		return "0"
	}

	if tokens < 1000 {
		return fmt.Sprintf("%d", tokens)
	} else if tokens < 1000000 {
		return fmt.Sprintf("%.1fK", float64(tokens)/1000)
	} else {
		return fmt.Sprintf("%.1fM", float64(tokens)/1000000)
	}
}

func (rg *ReportGenerator) insertLLMSummary(markdown, llmSummary string) string {
	return insertLLMSummaryAfterTitle(markdown, llmSummary)
}

func insertLLMSummaryAfterTitle(markdown, llmSummary string) string {
	lines := strings.Split(markdown, "\n")
	var result strings.Builder
	inserted := false

	for i, line := range lines {
		if i == 0 {
			result.WriteString(line)
			result.WriteString("\n\n")
			result.WriteString(aiSummaryHeading)
			result.WriteString("\n\n")
			result.WriteString(llmSummary)
			result.WriteString("\n\n---\n\n")
			inserted = true
		} else {
			result.WriteString(line)
			result.WriteString("\n")
		}
	}

	if !inserted {
		var builder strings.Builder
		builder.WriteString(aiSummaryHeading)
		builder.WriteString("\n\n")
		builder.WriteString(llmSummary)
		builder.WriteString("\n\n---\n\n")
		builder.WriteString(markdown)
		return builder.String()
	}

	return result.String()
}

// CountReportEpisodes 统计报告选集的真实单集数（摘要覆盖分母）。
func (rg *ReportGenerator) CountReportEpisodes(data []EpisodeReportData) int {
	return rg.countEpisodes(data)
}

// A zero value explicitly records a first scan of all available history.
const windowLogPrefix = "recent-start-v1="

func parseDeliveryStart(saved string) (*time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimPrefix(saved, windowLogPrefix))
	if err != nil || t.IsZero() {
		return nil, err
	}
	return &t, nil
}

func deliveryStart(db *gorm.DB, job *models.Job, podcastID uint, initial *time.Time, saved string) (*time.Time, error) {
	if strings.HasPrefix(saved, windowLogPrefix) {
		return parseDeliveryStart(saved)
	}
	history := db.Table("jobs j").
		Joins("JOIN job_executions x ON x.job_id=j.id AND x.podcast_id=? AND x.deleted_at IS NULL", podcastID).
		Where("j.deleted_at IS NULL AND j.workflow_id=? AND j.id<?", job.WorkflowID, job.ID)
	if models.OfficialReportTrigger(job.TriggeredBy) {
		history = history.Where("j.triggered_by IN ?", []string{"cron", "cron-catchup", "compensation"})
	}

	finished := []models.JobStatus{models.JobStatusCompleted, models.JobStatusPartial}
	var delivered struct{ TimeRangeEnd time.Time }
	result := history.Session(&gorm.Session{}).Select("r.time_range_end").
		Joins("JOIN reports r ON r.job_id=j.id AND r.deleted_at IS NULL").
		Where("j.status IN ? AND x.status=?", finished, models.ExecutionStatusSuccess).
		Order("julianday(r.time_range_end) DESC").Limit(1).Scan(&delivered)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 1 {
		return &delivered.TimeRangeEnd, nil
	}

	// Before the first delivery, another workflow may already have advanced
	// the shared feed. Keep the original lower bound, including no lower bound.
	var first struct{ LogInfo string }
	result = history.Select("x.log_info").
		Where("x.log_info LIKE ? AND (j.status NOT IN ? OR x.status<>?)", windowLogPrefix+"%", finished, models.ExecutionStatusSuccess).
		Order("j.id ASC, x.id ASC").Limit(1).Scan(&first)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 1 {
		return parseDeliveryStart(first.LogInfo)
	}
	return initial, nil
}

func saveMatchedCounts(tx *gorm.DB, jobID uint, reportData []EpisodeReportData) error {
	// 执行历史的每节目匹配数与报告最终选集保持一致（含晚到单集）。
	if err := tx.Model(&models.JobExecution{}).Where("job_id=?", jobID).Update("episodes_matched", 0).Error; err != nil {
		return err
	}
	for _, podcast := range reportData {
		if err := tx.Model(&models.JobExecution{}).
			Where("job_id = ? AND podcast_id = ?", jobID, podcast.PodcastID).
			Update("episodes_matched", len(podcast.Episodes)).Error; err != nil {
			return fmt.Errorf("更新执行历史匹配数失败: %w", err)
		}
	}

	return nil
}
