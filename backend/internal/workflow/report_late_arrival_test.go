package workflow

import (
	"context"
	"fmt"
	"magicpodcast/internal/testdb"
	"testing"
	"time"

	"magicpodcast/internal/models"
	"magicpodcast/internal/utils"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// 晚到选集回归夹具：日报工作流（07:30 截止，TimeRange=1），单节目。
// 时间约定全部使用 UTC 固定时刻，基准 C0 = 2026-12-15 07:30。
var lateArrivalBase = time.Date(2026, 12, 15, 7, 30, 0, 0, time.UTC)

func lateArrivalCutoff(daysAfter int) time.Time {
	return lateArrivalBase.Add(time.Duration(daysAfter) * 24 * time.Hour)
}

type lateArrivalFixture struct {
	db       *gorm.DB
	workflow models.Workflow
	podcast  models.Podcast
}

func newLateArrivalFixture(t *testing.T) *lateArrivalFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:late_arrival_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&models.Workflow{},
		&models.Job{},
		&models.JobExecution{},
		&models.Report{},
		&models.Podcast{},
		&models.Episode{},
		&models.ReportEpisodeInclusion{},
	))
	testdb.AddEpisodeChanges(t, db)
	workflow := models.Workflow{
		Name:        "科技日报",
		Schedule:    "0 30 7 * * *",
		ScopeType:   models.ScopeTypeAllSubscribed,
		IsEnabled:   true,
		ReportType:  "daily",
		RulesConfig: models.RulesConfig{TimeRange: 1},
	}
	require.NoError(t, db.Create(&workflow).Error)
	podcast := models.Podcast{
		Title:        "科技早谈",
		Author:       "主播",
		FeedURL:      "https://example.com/tech.xml",
		XYZID:        "late-arrival-podcast",
		IsSubscribed: true,
	}
	require.NoError(t, db.Create(&podcast).Error)
	// 节目创建时刻早于所有测试窗口：本工作流长期覆盖该节目。
	require.NoError(t, db.Model(&models.Podcast{}).Where("id = ?", podcast.ID).
		Update("created_at", lateArrivalBase.Add(-30*24*time.Hour).UTC()).Error)
	return &lateArrivalFixture{db: db, workflow: workflow, podcast: podcast}
}

func (f *lateArrivalFixture) createEpisode(t *testing.T, guid, title string, published, ingestedAt time.Time) models.Episode {
	t.Helper()
	episode := models.Episode{
		PodcastID:     f.podcast.ID,
		GUID:          guid,
		Title:         title,
		PublishedDate: published,
	}
	require.NoError(t, f.db.Create(&episode).Error)
	// BaseModel.BeforeCreate 以当前时间覆盖 created_at；晚到判定的首次可用
	// 时间由入库时刻决定，这里回写夹具时刻。
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id = ?", episode.ID).
		Updates(map[string]interface{}{"created_at": ingestedAt.UTC(), "updated_at": ingestedAt.UTC()}).Error)
	require.NoError(t, f.db.First(&episode, episode.ID).Error)
	return episode
}

// createOfficialRound 建立一轮已成功抓取的定时任务（含成功执行），返回任务。
func (f *lateArrivalFixture) createOfficialRound(t *testing.T, triggeredBy string, cutoff time.Time) models.Job {
	t.Helper()
	return f.createOfficialRoundAt(t, triggeredBy, cutoff, cutoff)
}

func (f *lateArrivalFixture) createOfficialRoundAt(t *testing.T, triggeredBy string, startTime, createdAt time.Time) models.Job {
	t.Helper()
	job := models.Job{
		WorkflowID:  f.workflow.ID,
		Status:      models.JobStatusCompleted,
		TriggeredBy: triggeredBy,
		StartTime:   &startTime,
	}
	require.NoError(t, f.db.Create(&job).Error)
	require.NoError(t, f.db.Model(&models.Job{}).Where("id = ?", job.ID).
		Update("created_at", createdAt.UTC()).Error)
	require.NoError(t, f.db.Create(&models.JobExecution{
		JobID:          job.ID,
		PodcastID:      &f.podcast.ID,
		PodcastTitle:   f.podcast.Title,
		PodcastFeedURL: f.podcast.FeedURL,
		Status:         models.ExecutionStatusSuccess,
	}).Error)
	return job
}

func (f *lateArrivalFixture) generate(t *testing.T, job *models.Job) *models.Report {
	t.Helper()
	rg := NewReportGenerator(f.db, nil)
	report, err := rg.GenerateForJob(context.Background(), job)
	require.NoError(t, err)
	return report
}

// backdateReport 把报告的选择/生成时刻固定到夹具时间轴上，使晚到判定
// （created_at 与 selected_at 比较）完全确定。
func (f *lateArrivalFixture) backdateReport(t *testing.T, report *models.Report, selectedAt, generatedAt time.Time) {
	t.Helper()
	require.NoError(t, f.db.Model(&models.Report{}).Where("id = ?", report.ID).
		Updates(map[string]interface{}{
			"selected_at":  selectedAt.UTC(),
			"generated_at": generatedAt.UTC(),
		}).Error)
	report.SelectedAt = &selectedAt
	report.GeneratedAt = generatedAt
}

func (f *lateArrivalFixture) inclusionRows(t *testing.T) []models.ReportEpisodeInclusion {
	t.Helper()
	var rows []models.ReportEpisodeInclusion
	require.NoError(t, f.db.Order("id ASC").Find(&rows).Error)
	return rows
}

func (f *lateArrivalFixture) inclusionIDs(t *testing.T) map[uint]models.ReportEpisodeInclusion {
	t.Helper()
	var rows []models.ReportEpisodeInclusion
	require.NoError(t, f.db.Find(&rows).Error)
	out := make(map[uint]models.ReportEpisodeInclusion, len(rows))
	for _, row := range rows {
		out[row.EpisodeID] = row
	}
	return out
}

func structuredIDs(report *models.Report) []uint {
	ids := make([]uint, 0, len(report.StructuredEpisodes))
	for _, episode := range report.StructuredEpisodes {
		ids = append(ids, episode.EpisodeID)
	}
	return ids
}

// TestScheduledFetchLookbackDays 验证日报 3 / 周报 10 / 14 天 17，其余范围保持原合同。
func TestScheduledFetchLookbackDays(t *testing.T) {
	assert.Equal(t, 3, ScheduledFetchLookbackDays(1))
	assert.Equal(t, 10, ScheduledFetchLookbackDays(7))
	assert.Equal(t, 17, ScheduledFetchLookbackDays(14))
	assert.Equal(t, 2, ScheduledFetchLookbackDays(2), "自定义范围保持原合同")
	assert.Equal(t, 5, ScheduledFetchLookbackDays(5))
	assert.Equal(t, 0, ScheduledFetchLookbackDays(0))
	assert.Equal(t, -1, ScheduledFetchLookbackDays(-1))
}

// TestScheduledFetchLookbackGates 验证扩展只对定时/追赶轮次与按天范围生效。
func TestScheduledFetchLookbackGates(t *testing.T) {
	cronJob := &models.Job{TriggeredBy: "cron"}
	catchupJob := &models.Job{TriggeredBy: "cron-catchup"}
	manualJob := &models.Job{TriggeredBy: "manual"}
	compensationJob := &models.Job{TriggeredBy: "compensation"}

	days := func(n int) models.RulesConfig {
		return models.RulesConfig{TimeRange: n}
	}

	assert.True(t, scheduledFetchLookbackExtended(cronJob, &models.Workflow{RulesConfig: days(1)}))
	assert.True(t, scheduledFetchLookbackExtended(catchupJob, &models.Workflow{RulesConfig: days(7)}))
	assert.True(t, scheduledFetchLookbackExtended(cronJob, &models.Workflow{RulesConfig: days(14)}))
	assert.False(t, scheduledFetchLookbackExtended(manualJob, &models.Workflow{RulesConfig: days(1)}), "手动不扩展")
	assert.False(t, scheduledFetchLookbackExtended(compensationJob, &models.Workflow{RulesConfig: days(1)}), "补偿不扩展")
	assert.False(t, scheduledFetchLookbackExtended(cronJob, &models.Workflow{RulesConfig: days(2)}), "自定义范围不扩展")
	assert.False(t, scheduledFetchLookbackExtended(cronJob, &models.Workflow{RulesConfig: days(-1)}), "自上次更新不扩展")
	assert.False(t, scheduledFetchLookbackExtended(cronJob, &models.Workflow{RulesConfig: days(0)}), "全量不扩展")
	assert.False(t, scheduledFetchLookbackExtended(cronJob, &models.Workflow{RulesConfig: models.RulesConfig{TimeRange: 1, TimeRangeMode: "since_last_update"}}))
}

// TestLateEpisodeEntersNextReportNaturally 主链路：晚到单集自然进入下一份
// 正式报告，保留真实发布日期、同样排序、参与摘要，并登记正式收录。
func TestLateEpisodeEntersNextReportNaturally(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)

	// 第 k 期：普通单集按时入选。
	normal0 := f.createEpisode(t, "late-ep-normal-0", "第0期单集", c0.Add(-2*time.Hour), c0.Add(-1*time.Hour))
	job0 := f.createOfficialRound(t, "cron", c0)
	report0 := f.generate(t, &job0)
	assert.Equal(t, []uint{normal0.ID}, structuredIDs(report0))
	require.NotNil(t, report0.SelectedAt, "必须记录选集时刻")
	f.backdateReport(t, report0, c0.Add(1*time.Minute), c0.Add(5*time.Minute))
	inclusions := f.inclusionIDs(t)
	require.Len(t, inclusions, 1)
	assert.Equal(t, "cron", inclusions[normal0.ID].Trigger)

	// 晚到单集：发布于第 k 期窗口内（C0-6h），R0 之后才入库。
	late := f.createEpisode(t, "late-ep-late", "晚到单集", c0.Add(-6*time.Hour), c0.Add(2*time.Hour))
	// 第 k+1 期：普通单集 + 晚到单集同轮。
	normal1 := f.createEpisode(t, "late-ep-normal-1", "第1期单集", c1.Add(-3*time.Hour), c1.Add(-1*time.Hour))
	job1 := f.createOfficialRound(t, "cron", c1)
	report1 := f.generate(t, &job1)

	assert.ElementsMatch(t, []uint{normal1.ID, late.ID}, structuredIDs(report1))
	assert.Equal(t, 2, report1.MatchedCount)
	// 保留真实发布日期，无任何补收标记。
	require.Len(t, report1.StructuredEpisodes, 2)
	byID := map[uint]models.ReportEpisode{}
	for _, episode := range report1.StructuredEpisodes {
		byID[episode.EpisodeID] = episode
	}
	lateSnapshot := byID[late.ID]
	parsedLate, err := time.Parse(time.RFC3339, lateSnapshot.PublishedDate)
	require.NoError(t, err)
	assert.True(t, parsedLate.Equal(c0.Add(-6*time.Hour)), "晚到单集保留真实发布日期")
	assert.NotContains(t, lateSnapshot.EpisodeTitle, "补收")
	assert.NotContains(t, report1.Content, "补收")
	assert.NotContains(t, report1.Summary, "补收")
	// 同规则排序：晚到单集按有效时间与普通单集混排（更早者靠后）。
	assert.Equal(t, []uint{normal1.ID, late.ID}, structuredIDs(report1), "晚到单集与其他条目按同一时间规则排序")
	assert.Contains(t, report1.Content, "晚到单集")

	// 跨期收录：R0 的 E1 不重复登记，R1 新增晚到单集与普通单集。
	inclusions = f.inclusionIDs(t)
	require.Len(t, inclusions, 3)
	require.Contains(t, inclusions, normal0.ID)
	require.Contains(t, inclusions, late.ID)
	require.Contains(t, inclusions, normal1.ID)
	assert.Equal(t, report1.ID, inclusions[late.ID].ReportID)
	assert.Equal(t, job1.ID, inclusions[late.ID].JobID)

	// 执行历史与报告计数一致。
	var execution models.JobExecution
	require.NoError(t, f.db.Where("job_id = ? AND podcast_id = ?", job1.ID, f.podcast.ID).First(&execution).Error)
	assert.Equal(t, 2, execution.EpisodesMatched)
	var freshJob models.Job
	require.NoError(t, f.db.First(&freshJob, job1.ID).Error)
	assert.Equal(t, 2, freshJob.EpisodesMatched)
}

// TestLateArrivalExclusionMatrix 判定矩阵：已收录 / 无覆盖报告 / 首次订阅 /
// 当时已可用 / 来源不可用。
func TestLateArrivalExclusionMatrix(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)

	// 覆盖报告：第 k 期正常生成，选择时刻 S0，生成时刻 C0+5min。
	job0 := f.createOfficialRound(t, "cron", c0)
	rg := NewReportGenerator(f.db, nil)
	f.createEpisode(t, "matrix-normal", "第0期单集", c0.Add(-2*time.Hour), c0.Add(-1*time.Hour))
	report0 := f.generate(t, &job0)
	require.Len(t, report0.StructuredEpisodes, 1)
	selection0 := c0.Add(1 * time.Minute)
	f.backdateReport(t, report0, selection0, c0.Add(5*time.Minute))

	// 已收录：命中去重。
	included := f.createEpisode(t, "matrix-included", "已收录", c0.Add(-3*time.Hour), c0.Add(1*time.Hour))
	require.NoError(t, f.db.Create(&models.ReportEpisodeInclusion{
		WorkflowID: f.workflow.ID, EpisodeID: included.ID, ReportID: report0.ID, JobID: job0.ID, Trigger: "cron",
	}).Error)

	// 首次订阅历史：节目在覆盖报告之后才创建。
	newPodcast := models.Podcast{Title: "新订阅", FeedURL: "https://example.com/new.xml", XYZID: "matrix-new", IsSubscribed: true}
	require.NoError(t, f.db.Create(&newPodcast).Error)
	require.NoError(t, f.db.Model(&models.Podcast{}).Where("id = ?", newPodcast.ID).
		Update("created_at", c0.Add(6*time.Hour).UTC()).Error)
	firstSub := models.Episode{PodcastID: newPodcast.ID, GUID: "matrix-first-sub", Title: "订阅历史", PublishedDate: c0.Add(-2 * time.Hour)}
	require.NoError(t, f.db.Create(&firstSub).Error)
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id = ?", firstSub.ID).
		Updates(map[string]interface{}{"created_at": c1.Add(-30 * time.Minute)}).Error)

	// 当时已可用：入库早于选择时刻、当期节目抓取成功、但未入选（异常证据）。
	availableThen := f.createEpisode(t, "matrix-available", "当时已可用", c0.Add(-8*time.Hour), c0.Add(-10*time.Hour))

	// 来源不可用恢复：入库早于选择时刻，但该节目当期抓取失败。
	var exec models.JobExecution
	require.NoError(t, f.db.Where("job_id = ? AND podcast_id = ?", job0.ID, f.podcast.ID).First(&exec).Error)
	recovered := f.createEpisode(t, "matrix-recovered", "失败恢复", c0.Add(-9*time.Hour), c0.Add(-10*time.Hour))

	// 无覆盖报告、节目早已覆盖（长期空档恢复）：扩展窗口内的首轮补收。
	gapEpisode := f.createEpisode(t, "matrix-gap", "空档期单集", c1.Add(-30*time.Minute), c1.Add(-29*time.Minute))
	// 无覆盖报告且节目晚于该集发布（订阅前内容）：不触发晚到选集。
	preSub := models.Episode{
		PodcastID: newPodcast.ID, GUID: "matrix-presub", Title: "订阅前内容",
		PublishedDate: c0.Add(2 * time.Hour),
	}
	require.NoError(t, f.db.Create(&preSub).Error)
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id = ?", preSub.ID).
		Updates(map[string]interface{}{"created_at": c0.Add(7 * time.Hour)}).Error)

	// 正常晚到：入库晚于选择时刻。
	trueLate := f.createEpisode(t, "matrix-true-late", "真晚到", c0.Add(-7*time.Hour), c0.Add(2*time.Hour))

	candidates := []models.Episode{included, firstSub, availableThen, recovered, gapEpisode, preSub, trueLate}
	decisions, err := rg.DecideLateArrivals(&f.workflow, candidates)
	require.NoError(t, err)
	byEpisode := map[uint]LateArrivalDecision{}
	for _, decision := range decisions {
		byEpisode[decision.EpisodeID] = decision
	}
	require.Len(t, byEpisode, 7)

	assert.Equal(t, LateArrivalAlreadyIncluded, byEpisode[included.ID].Reason)
	assert.Equal(t, LateArrivalPodcastNotCoveredThen, byEpisode[firstSub.ID].Reason)
	assert.Equal(t, LateArrivalAvailableThen, byEpisode[availableThen.ID].Reason)
	assert.False(t, byEpisode[availableThen.ID].Eligible)
	assert.True(t, byEpisode[gapEpisode.ID].Eligible, "空档期单集（节目早已覆盖）按扩展窗口补收")
	assert.Equal(t, LateArrivalNoCoveringReport, byEpisode[preSub.ID].Reason,
		"订阅前内容不触发晚到选集")
	assert.True(t, byEpisode[trueLate.ID].Eligible)
	assert.Equal(t, report0.ID, byEpisode[trueLate.ID].CoveringReportID)

	// 来源不可用：把该节目在第 k 期的执行改为失败后即符合晚到条件。
	require.NoError(t, f.db.Model(&models.JobExecution{}).Where("id = ?", exec.ID).
		Update("status", models.ExecutionStatusFailed).Error)
	// recovered 单集属于同一节目，会随之变为 eligible。
	decisions, err = rg.DecideLateArrivals(&f.workflow, []models.Episode{recovered, trueLate})
	require.NoError(t, err)
	byEpisode = map[uint]LateArrivalDecision{}
	for _, decision := range decisions {
		byEpisode[decision.EpisodeID] = decision
	}
	assert.True(t, byEpisode[recovered.ID].Eligible, "来源不可用恢复的已核实候选保留待选")
	assert.True(t, byEpisode[trueLate.ID].Eligible)
}

// TestLateArrivalWindowBoundaries 整点与毫秒边界：原窗口起点两侧、扩展窗口
// 下界两侧、截止时刻本身。
func TestLateArrivalWindowBoundaries(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)

	job0 := f.createOfficialRound(t, "cron", c0)
	rg := NewReportGenerator(f.db, nil)
	f.createEpisode(t, "boundary-normal", "第0期单集", c0.Add(-2*time.Hour), c0.Add(-1*time.Hour))
	report0 := f.generate(t, &job0)
	require.Len(t, report0.StructuredEpisodes, 1)
	f.backdateReport(t, report0, c0.Add(1*time.Minute), c0.Add(5*time.Minute))

	windowStart := c1.Add(-24 * time.Hour)
	extendedStart := windowStart.Add(-48 * time.Hour) // 日报扩展 2 天

	atWindowStart := f.createEpisode(t, "boundary-at-start", "恰在原窗口起点", windowStart, c0.Add(2*time.Hour))
	atExtendedStart := f.createEpisode(t, "boundary-at-extended", "恰在扩展下界", extendedStart, c0.Add(2*time.Hour))
	belowExtended := f.createEpisode(t, "boundary-below", "扩展下界之前1毫秒", extendedStart.Add(-time.Millisecond), c0.Add(2*time.Hour))

	candidates, err := rg.lateArrivalCandidates([]uint{f.podcast.ID}, extendedStart, windowStart)
	require.NoError(t, err)
	ids := map[uint]bool{}
	for _, candidate := range candidates {
		ids[candidate.ID] = true
	}
	assert.False(t, ids[atWindowStart.ID], "原窗口起点属于当期窗口，不作为晚到候选")
	assert.True(t, ids[atExtendedStart.ID], "扩展窗口下界（含）为晚到候选")
	assert.False(t, ids[belowExtended.ID], "扩展窗口之外不产生候选")

	eligible, err := rg.eligibleLateEpisodeIDs(&f.workflow, candidates)
	require.NoError(t, err)
	assert.ElementsMatch(t, []uint{atExtendedStart.ID}, eligible)

	// 截止时刻本身（BETWEEN 含端点）属于当期窗口。
	atCutoff := f.createEpisode(t, "boundary-at-cutoff", "恰在截止时刻", c1, c1.Add(-time.Second))
	job1 := f.createOfficialRound(t, "cron", c1)
	report1 := f.generate(t, &job1)
	assert.Contains(t, structuredIDs(report1), atCutoff.ID, "发布时刻等于截止时刻的单集属于当期")
}

// TestLateArrivalCrossTimezone 跨时区：带 +08:00 偏移存储的同一时刻按真实
// 时刻参与窗口比较。
func TestLateArrivalCrossTimezone(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)
	job0 := f.createOfficialRound(t, "cron", c0)
	rg := NewReportGenerator(f.db, nil)
	report0 := f.generate(t, &job0)
	require.NotNil(t, report0)
	f.backdateReport(t, report0, c0.Add(1*time.Minute), c0.Add(5*time.Minute))

	zone := time.FixedZone("CST", 8*3600)
	// 2026-12-14 23:30 +08:00 == 2026-12-14 15:30 UTC，位于第 k 期窗口内。
	published := time.Date(2026, 12, 14, 23, 30, 0, 0, zone)
	tzLate := models.Episode{PodcastID: f.podcast.ID, GUID: "tz-late", Title: "跨时区晚到", PublishedDate: published}
	require.NoError(t, f.db.Create(&tzLate).Error)
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id = ?", tzLate.ID).
		Updates(map[string]interface{}{"created_at": c0.Add(2 * time.Hour)}).Error)

	windowStart := c1.Add(-24 * time.Hour)
	candidates, err := rg.lateArrivalCandidates([]uint{f.podcast.ID}, windowStart.Add(-48*time.Hour), windowStart)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	assert.Equal(t, tzLate.ID, candidates[0].ID)
	eligible, err := rg.eligibleLateEpisodeIDs(&f.workflow, candidates)
	require.NoError(t, err)
	assert.Equal(t, []uint{tzLate.ID}, eligible)
}

// TestLateArrivalBeyondOneDay 晚到超过一天仍入选。
func TestLateArrivalBeyondOneDay(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)
	job0 := f.createOfficialRound(t, "cron", c0)
	report0 := f.generate(t, &job0)
	require.NotNil(t, report0)
	f.backdateReport(t, report0, c0.Add(1*time.Minute), c0.Add(5*time.Minute))

	// 发布于 2.5 天前（第 k-1 期窗口内），今天才入库。
	published := c1.Add(-60 * time.Hour)
	oldLate := f.createEpisode(t, "old-late", "迟到大半天", published, c1.Add(-time.Hour))
	job1 := f.createOfficialRound(t, "cron", c1)
	report1 := f.generate(t, &job1)
	assert.Contains(t, structuredIDs(report1), oldLate.ID)
}

// TestOrdinarySyncFirstNotReincluded 普通资料同步先入库：当期正常入选、
// 下一期不重复推荐。
func TestOrdinarySyncFirstNotReincluded(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0 := lateArrivalCutoff(0)

	// 普通资料同步在截止前先把单集送入库：属于第 k 期正常候选。
	early := f.createEpisode(t, "sync-first", "同步先入库", c0.Add(-4*time.Hour), c0.Add(-6*time.Hour))
	job0 := f.createOfficialRound(t, "cron", c0)
	report0 := f.generate(t, &job0)
	require.Contains(t, structuredIDs(report0), early.ID, "截止前已入库的单集当期正常入选")

	// 下一期窗口因任务时刻漂移重叠时，不重复推荐。
	job1 := f.createOfficialRoundAt(t, "cron", c0.Add(23*time.Hour), c0.Add(23*time.Hour))
	report1 := f.generate(t, &job1)
	assert.NotContains(t, structuredIDs(report1), early.ID, "正式收录去重阻止跨期重复")
	assert.Empty(t, report1.StructuredEpisodes)
}

// TestManualRunDoesNotPreemptOfficialInclusion 任务 1249 场景：手动运行不
// 写收录，下一期正式报告仍可收录同一集。
func TestManualRunDoesNotPreemptOfficialInclusion(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)

	manualStart := c0.Add(4 * time.Hour)
	manualJob := f.createOfficialRound(t, "manual", manualStart)
	manualEpisode := f.createEpisode(t, "manual-ep", "手动试跑单集", manualStart.Add(-2*time.Hour), manualStart.Add(-time.Hour))
	manualReport := f.generate(t, &manualJob)
	require.Contains(t, structuredIDs(manualReport), manualEpisode.ID)
	assert.Empty(t, f.inclusionIDs(t), "手动运行不写正式收录")

	job1 := f.createOfficialRound(t, "cron", c1)
	report1 := f.generate(t, &job1)
	assert.Contains(t, structuredIDs(report1), manualEpisode.ID, "手动试跑后下一期定时报告仍可收录")
	require.Len(t, f.inclusionIDs(t), 1)

	// 手动任务也不执行晚到选集：晚于窗口外的单集不进入手动报告。
	late := f.createEpisode(t, "manual-late", "晚到但手动", c0.Add(-10*time.Hour), manualStart.Add(-time.Minute))
	manualJob2 := f.createOfficialRoundAt(t, "manual", c1.Add(-time.Hour), c1.Add(-time.Hour))
	manualReport2 := f.generate(t, &manualJob2)
	assert.NotContains(t, structuredIDs(manualReport2), late.ID)
}

// TestScheduledRoundExcludesListOnlyAndBackfillWindows 清单专属单集不进入
// 晚到候选；自定义范围（N=2）不触发晚到选集。
func TestScheduledRoundExcludesListOnlyAndCustomRanges(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)
	job0 := f.createOfficialRound(t, "cron", c0)
	report0 := f.generate(t, &job0)
	require.NotNil(t, report0)

	collectionOnly := models.Episode{
		PodcastID: f.podcast.ID, GUID: "list-only", Title: "清单专属",
		PublishedDate: c0.Add(-5 * time.Hour), CollectionOnly: true,
	}
	require.NoError(t, f.db.Create(&collectionOnly).Error)
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id = ?", collectionOnly.ID).
		Updates(map[string]interface{}{"created_at": c0.Add(2 * time.Hour)}).Error)

	job1 := f.createOfficialRound(t, "cron", c1)
	report1 := f.generate(t, &job1)
	assert.NotContains(t, structuredIDs(report1), collectionOnly.ID, "清单专属记录不触发晚到选集")

	// 自定义范围：N=2 保持原合同，晚到链路不启用。
	require.NoError(t, f.db.Model(&models.Workflow{}).Where("id = ?", f.workflow.ID).
		Update("rules_config", models.RulesConfig{TimeRange: 2}).Error)
	var workflow models.Workflow
	require.NoError(t, f.db.First(&workflow, f.workflow.ID).Error)
	customLate := f.createEpisode(t, "custom-late", "自定义范围晚到", c0.Add(-30*time.Hour), c0.Add(2*time.Hour))
	job2 := models.Job{WorkflowID: f.workflow.ID, Status: models.JobStatusCompleted, TriggeredBy: "cron", StartTime: &c1}
	require.NoError(t, f.db.Create(&job2).Error)
	require.NoError(t, f.db.Create(&models.JobExecution{
		JobID: job2.ID, PodcastID: &f.podcast.ID, PodcastTitle: f.podcast.Title,
		PodcastFeedURL: f.podcast.FeedURL, Status: models.ExecutionStatusSuccess,
	}).Error)
	rg := NewReportGenerator(f.db, nil)
	report2, err := rg.GenerateForJob(context.Background(), &job2)
	require.NoError(t, err)
	assert.NotContains(t, structuredIDs(report2), customLate.ID, "自定义范围保持原报告窗口合同")
}

// TestEpisodeAfterCutoffBelongsToNextPeriod 任务 1248 场景：07:30 截止后
// 08:00 发布的单集不提前进入该期，下一期按普通候选收录。
func TestEpisodeAfterCutoffBelongsToNextPeriod(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0 := lateArrivalCutoff(0)
	c1 := lateArrivalCutoff(1)

	publishedAfterCutoff := c0.Add(30 * time.Minute) // 08:00
	ep := f.createEpisode(t, "after-cutoff", "08:00发布", publishedAfterCutoff, c0.Add(40*time.Minute))

	job0 := f.createOfficialRound(t, "cron", c0)
	report0 := f.generate(t, &job0)
	assert.NotContains(t, structuredIDs(report0), ep.ID, "晚于截止时刻发布的单集不提前进入该期")

	job1 := f.createOfficialRound(t, "cron", c1)
	report1 := f.generate(t, &job1)
	assert.Contains(t, structuredIDs(report1), ep.ID, "下一期作为普通候选收录")
}

// TestCatchupAnchorsToPlannedCutoff 漏跑追赶固定到原计划截止时刻。
func TestCatchupAnchorsToPlannedCutoff(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)

	// 先建立更早的覆盖报告（晚到判定的覆盖历史）。
	job0 := f.createOfficialRound(t, "cron", c0)
	report0 := f.generate(t, &job0)
	require.NotNil(t, report0)
	f.backdateReport(t, report0, c0.Add(1*time.Minute), c0.Add(5*time.Minute))

	missedCutoff := c1
	actualStart := c1.Add(3 * time.Hour)
	// 追赶任务：实际 10:30 才跑，但错过的计划截止是 07:30。
	catchupJob := models.Job{
		WorkflowID: f.workflow.ID, Status: models.JobStatusCompleted,
		TriggeredBy: "cron-catchup", StartTime: &actualStart,
	}
	require.NoError(t, f.db.Create(&catchupJob).Error)
	require.NoError(t, f.db.Model(&models.Job{}).Where("id = ?", catchupJob.ID).
		Update("created_at", actualStart.UTC()).Error)
	require.NoError(t, f.db.Create(&models.JobExecution{
		JobID: catchupJob.ID, PodcastID: &f.podcast.ID, PodcastTitle: f.podcast.Title,
		PodcastFeedURL: f.podcast.FeedURL, Status: models.ExecutionStatusSuccess,
	}).Error)

	// NextRunAt 仍是错过的计划时刻（早于任务创建时间）→ 窗口锚定 07:30。
	inWindow := f.createEpisode(t, "catchup-in", "追赶窗口内", c1.Add(-2*time.Hour), c1.Add(-time.Hour))
	afterCutoff := f.createEpisode(t, "catchup-after", "追赶截止后", c1.Add(30*time.Minute), c1.Add(40*time.Minute))

	var workflow models.Workflow
	require.NoError(t, f.db.First(&workflow, f.workflow.ID).Error)
	nextRun := missedCutoff
	workflow.NextRunAt = &nextRun
	require.NoError(t, f.db.Model(&models.Workflow{}).Where("id = ?", f.workflow.ID).
		Update("next_run_at", nextRun).Error)

	mode, start, end, err := jobEpisodeWindow(&catchupJob, &workflow, f.workflow.RulesConfig.TimeRange)
	require.NoError(t, err)
	assert.Equal(t, utils.TimeRangeModeDaily, mode)
	assert.True(t, end.Equal(missedCutoff), "追赶窗口截止锚定到错过的计划时刻")
	assert.True(t, start.Equal(missedCutoff.Add(-24*time.Hour)))

	report, err := NewReportGenerator(f.db, nil).GenerateForJob(context.Background(), &catchupJob)
	require.NoError(t, err)
	assert.Contains(t, structuredIDs(report), inWindow.ID)
	assert.NotContains(t, structuredIDs(report), afterCutoff, "追赶截止后发布的单集不提前进入该期")
}

// TestMidGenerationIngestionEntersNextRound 生成期间新入库的候选留给下一轮。
func TestMidGenerationIngestionEntersNextRound(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)

	job0 := f.createOfficialRound(t, "cron", c0)
	normal0 := f.createEpisode(t, "midgen-normal", "第0期单集", c0.Add(-2*time.Hour), c0.Add(-time.Hour))
	report0 := f.generate(t, &job0)
	require.Equal(t, []uint{normal0.ID}, structuredIDs(report0))
	// 模拟生成期间（选择之后、持久化之前）入库的单集。
	selection0 := c0.Add(1 * time.Minute)
	f.backdateReport(t, report0, selection0, c0.Add(5*time.Minute))
	midGen := f.createEpisode(t, "midgen-late", "生成期间入库", c0.Add(-5*time.Hour), selection0.Add(2*time.Minute))

	job1 := f.createOfficialRound(t, "cron", c1)
	report1 := f.generate(t, &job1)
	assert.Contains(t, structuredIDs(report1), midGen.ID, "生成期间新入库的候选由下一轮自然补收")

	inclusions := f.inclusionIDs(t)
	require.Len(t, inclusions, 2, "第0期普通单集 + 生成期间入库的晚到单集")
}

// TestRepeatedGenerationIsIdempotent 重复执行不产生重复收录或重复报告。
func TestRepeatedGenerationIsIdempotent(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0 := lateArrivalCutoff(0)
	ep := f.createEpisode(t, "repeat-ep", "重复执行单集", c0.Add(-2*time.Hour), c0.Add(-time.Hour))
	job0 := f.createOfficialRound(t, "cron", c0)

	reportA := f.generate(t, &job0)
	reportB := f.generate(t, &job0)
	assert.Equal(t, reportA.ID, reportB.ID, "重复执行复用既有报告")
	assert.Equal(t, []uint{ep.ID}, structuredIDs(reportB))
	require.Len(t, f.inclusionIDs(t), 1)
}

// TestOfficialInclusionPerWorkflow 不同工作流独立收录。
func TestOfficialInclusionPerWorkflow(t *testing.T) {
	f := newLateArrivalFixture(t)
	c1 := lateArrivalCutoff(1)

	weekly := models.Workflow{
		Name: "科技周报", Schedule: "0 30 7 * * MON", ScopeType: models.ScopeTypeAllSubscribed,
		IsEnabled: true, RulesConfig: models.RulesConfig{TimeRange: 7},
	}
	require.NoError(t, f.db.Create(&weekly).Error)

	ep := f.createEpisode(t, "shared-ep", "共享单集", c1.Add(-2*time.Hour), c1.Add(-time.Hour))

	dailyJob := f.createOfficialRound(t, "cron", c1)
	dailyReport := f.generate(t, &dailyJob)
	require.Contains(t, structuredIDs(dailyReport), ep.ID)

	weeklyStart := c1
	weeklyJob := models.Job{WorkflowID: weekly.ID, Status: models.JobStatusCompleted, TriggeredBy: "cron", StartTime: &weeklyStart}
	require.NoError(t, f.db.Create(&weeklyJob).Error)
	require.NoError(t, f.db.Create(&models.JobExecution{
		JobID: weeklyJob.ID, PodcastID: &f.podcast.ID, PodcastTitle: f.podcast.Title,
		PodcastFeedURL: f.podcast.FeedURL, Status: models.ExecutionStatusSuccess,
	}).Error)
	weeklyReport, err := NewReportGenerator(f.db, nil).GenerateForJob(context.Background(), &weeklyJob)
	require.NoError(t, err)
	assert.Contains(t, structuredIDs(weeklyReport), ep.ID, "不同工作流可独立收录同一单集")

	rows := f.inclusionRows(t)
	require.Len(t, rows, 2, "不同工作流各自登记收录")
	workflowIDs := map[uint]bool{}
	for _, inclusion := range rows {
		assert.Equal(t, ep.ID, inclusion.EpisodeID)
		workflowIDs[inclusion.WorkflowID] = true
	}
	assert.True(t, workflowIDs[f.workflow.ID] && workflowIDs[weekly.ID], "两个工作流各自登记收录")
}

// TestPersonalStatesUnaffectedByLateInclusion 晚到收录不改写个人状态。
func TestPersonalStatesUnaffectedByLateInclusion(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)
	job0 := f.createOfficialRound(t, "cron", c0)
	report0 := f.generate(t, &job0)
	require.NotNil(t, report0)
	f.backdateReport(t, report0, c0.Add(1*time.Minute), c0.Add(5*time.Minute))

	late := f.createEpisode(t, "personal-late", "个人状态晚到", c0.Add(-6*time.Hour), c0.Add(2*time.Hour))
	rateBefore, notesBefore := 4, "我的备注"
	require.NoError(t, f.db.Model(&models.Episode{}).Where("id = ?", late.ID).
		Updates(map[string]interface{}{"my_rate": rateBefore, "notes": notesBefore}).Error)

	job1 := f.createOfficialRound(t, "cron", c1)
	report1 := f.generate(t, &job1)
	require.Contains(t, structuredIDs(report1), late.ID)

	var after models.Episode
	require.NoError(t, f.db.First(&after, late.ID).Error)
	assert.Equal(t, rateBefore, after.MyRate)
	assert.Equal(t, notesBefore, after.Notes)
	assert.False(t, after.CollectionOnly)
}

// TestRebuildPreviewAndCorrection 历史修正：预览精确差异、执行净增、重跑
// 零增、失败保留原版、收录随修正登记。
func TestRebuildPreviewAndCorrection(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0, c1 := lateArrivalCutoff(0), lateArrivalCutoff(1)

	first := f.createEpisode(t, "correction-first", "修正原有单集", c0.Add(-2*time.Hour), c0.Add(-time.Hour))
	job0 := f.createOfficialRound(t, "cron", c0)
	report0 := f.generate(t, &job0)
	require.Equal(t, []uint{first.ID}, structuredIDs(report0))
	f.backdateReport(t, report0, c0.Add(1*time.Minute), c0.Add(5*time.Minute))
	originalContent := report0.Content

	late := f.createEpisode(t, "correction-late", "修正单集", c0.Add(-6*time.Hour), c1.Add(-time.Hour))

	rg := NewReportGenerator(f.db, nil)
	preview, err := rg.PreviewStoredReportRebuild(&job0, report0, late.ID)
	require.NoError(t, err)
	assert.Equal(t, []uint{late.ID}, preview.AddedEpisodeIDs)
	assert.Empty(t, preview.RemovedEpisodeIDs)
	assert.Equal(t, []uint{first.ID}, preview.CurrentEpisodeIDs)
	assert.Equal(t, 1, preview.MatchedCountBefore)
	assert.Equal(t, 2, preview.MatchedCountAfter)
	assert.True(t, preview.WouldRegenerateSummary == false, "LLM 关闭时不需要重出摘要")

	// 预览是只读的：报告与收录都不变（既有收录仅来自 R0 自身的正式生成）。
	var afterPreview models.Report
	require.NoError(t, f.db.First(&afterPreview, report0.ID).Error)
	assert.Equal(t, originalContent, afterPreview.Content)
	require.Len(t, f.inclusionIDs(t), 1)

	// 执行修正：净增 1 条，原条目保留。
	rgRebuild := NewReportGenerator(f.db, &stubSummarizer{})
	loadJobWithWorkflow := func(jobID uint) models.Job {
		var loaded models.Job
		require.NoError(t, f.db.Preload("Workflow").First(&loaded, jobID).Error)
		return loaded
	}
	currentJob := loadJobWithWorkflow(job0.ID)
	var currentReport models.Report
	require.NoError(t, f.db.Where("job_id = ?", job0.ID).First(&currentReport).Error)
	updated, err := rgRebuild.RebuildStoredReport(context.Background(), &currentJob, &currentReport, late.ID)
	require.NoError(t, err)
	assert.True(t, updated)
	assert.Len(t, currentReport.StructuredEpisodes, 2)
	assert.Contains(t, structuredIDs(&currentReport), late.ID)
	require.Len(t, f.inclusionIDs(t), 2, "修正新增条目登记正式收录")

	// 重跑：净增 0。
	jobAgain := loadJobWithWorkflow(job0.ID)
	var reportAgain models.Report
	require.NoError(t, f.db.Where("job_id = ?", job0.ID).First(&reportAgain).Error)
	updatedAgain, err := rgRebuild.RebuildStoredReport(context.Background(), &jobAgain, &reportAgain, late.ID)
	require.NoError(t, err)
	assert.False(t, updatedAgain)
	assert.Len(t, f.inclusionIDs(t), 2, "重跑不再新增")

	// 模拟生成失败：修正不会落库，原版（含已成功部分）保留。
	failing := &stubSummarizer{err: fmt.Errorf("模拟摘要服务失败")}
	require.NoError(t, f.db.Model(&models.Workflow{}).Where("id = ?", f.workflow.ID).
		Update("rules_config", models.RulesConfig{TimeRange: 1, LLMEnabled: true}).Error)
	pending := f.createEpisode(t, "correction-pending", "待修正单集", c0.Add(-7*time.Hour), c1.Add(-time.Minute))
	jobFail := loadJobWithWorkflow(job0.ID)
	var reportFail models.Report
	require.NoError(t, f.db.Where("job_id = ?", job0.ID).First(&reportFail).Error)
	_, err = NewReportGenerator(f.db, failing).RebuildStoredReport(context.Background(), &jobFail, &reportFail, pending.ID)
	require.Error(t, err)
	var kept models.Report
	require.NoError(t, f.db.Where("job_id = ?", job0.ID).First(&kept).Error)
	assert.NotContains(t, structuredIDs(&kept), pending.ID, "失败修正不落库")
	assert.Contains(t, structuredIDs(&kept), late.ID, "原条目与已成功修正保留")
	assert.Len(t, f.inclusionIDs(t), 2, "失败修正不写收录")
}

// TestManualRebuildDoesNotWriteInclusions 手动任务的修正不抢占正式收录。
func TestManualRebuildDoesNotWriteInclusions(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0 := lateArrivalCutoff(0)
	manualStart := c0.Add(4 * time.Hour)
	manualJob := f.createOfficialRound(t, "manual", manualStart)
	manualEp := f.createEpisode(t, "manual-rebuild-ep", "手动报告单集", manualStart.Add(-2*time.Hour), manualStart.Add(-time.Hour))
	manualReport := f.generate(t, &manualJob)
	require.Len(t, manualReport.StructuredEpisodes, 1)
	_ = manualEp

	late := f.createEpisode(t, "manual-rebuild-late", "手动修正晚到", manualStart.Add(-3*time.Hour), manualStart.Add(2*time.Hour))
	require.NoError(t, f.db.Model(&models.Workflow{}).Where("id = ?", f.workflow.ID).
		Update("rules_config", models.RulesConfig{TimeRange: 1, LLMEnabled: true}).Error)
	var job models.Job
	require.NoError(t, f.db.Preload("Workflow").First(&job, manualJob.ID).Error)
	var report models.Report
	require.NoError(t, f.db.Where("job_id = ?", manualJob.ID).First(&report).Error)
	updated, err := NewReportGenerator(f.db, &stubSummarizer{}).RebuildStoredReport(context.Background(), &job, &report, late.ID)
	require.NoError(t, err)
	assert.True(t, updated)
	assert.Empty(t, f.inclusionIDs(t), "手动任务的修正不写正式收录")
}

func TestOfficialAdjacentCutoffOnlyOnce(t *testing.T) {
	f := newLateArrivalFixture(t)
	cutoff := lateArrivalCutoff(0)
	f.createEpisode(t, "boundary", "准点发布", cutoff, cutoff)
	first := f.createOfficialRound(t, "cron", cutoff)
	require.Len(t, f.generate(t, &first).StructuredEpisodes, 1)
	next := f.createOfficialRound(t, "cron", lateArrivalCutoff(1))
	require.Empty(t, f.generate(t, &next).StructuredEpisodes)
}
func TestNewMemberHasNoPriorCoverage(t *testing.T) {
	f := newLateArrivalFixture(t)
	cutoff := lateArrivalCutoff(0)
	first := f.createOfficialRound(t, "cron", cutoff)
	f.generate(t, &first)
	require.NoError(t, f.db.Where("job_id = ?", first.ID).Delete(&models.JobExecution{}).Error)
	f.createEpisode(t, "old-member", "历史记录", cutoff.Add(-time.Hour), cutoff.Add(time.Hour))
	next := f.createOfficialRound(t, "cron", lateArrivalCutoff(1))
	require.Empty(t, f.generate(t, &next).StructuredEpisodes)
}
func TestPlannedCutoffSurvivesRescheduleAndHistoryImport(t *testing.T) {
	f := newLateArrivalFixture(t)
	slot := lateArrivalCutoff(0)
	first := f.createOfficialRound(t, "cron", slot)
	f.generate(t, &first)
	ep := f.createEpisode(t, "batch", "历史回填", slot.Add(-time.Hour), slot.Add(time.Hour))
	require.NoError(t, f.db.Model(&ep).Update("history_import", true).Error)
	planned := lateArrivalCutoff(1)
	f.createEpisode(t, "future", "下期", planned.Add(30*time.Minute), planned.Add(30*time.Minute))
	next := f.createOfficialRound(t, "cron", planned.Add(31*time.Minute))
	require.NoError(t, f.db.Model(&next).Update("planned_at", planned).Error)
	require.NoError(t, f.db.Model(&f.workflow).Update("next_run_at", lateArrivalCutoff(2)).Error)
	report := f.generate(t, &next)
	require.True(t, report.TimeRangeEnd.Equal(planned))
	require.Empty(t, report.StructuredEpisodes)
}

func TestOfficialReportLargeScopeRollbackAndRetry(t *testing.T) {
	f := newLateArrivalFixture(t)
	at := lateArrivalCutoff(0)
	job := f.createOfficialRound(t, "cron", at)
	// Fail after earlier batches were written. No partial claims may survive.
	const total = 5000
	result := models.Report{JobID: job.ID, Title: "不限时间"}
	for i := 1; i <= total; i++ {
		result.StructuredEpisodes = append(result.StructuredEpisodes, models.ReportEpisode{EpisodeID: uint(i), PodcastID: f.podcast.ID, EpisodeTitle: "隔离样本"})
	}
	save := func() error {
		return f.db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&result).Error; err != nil {
				return err
			}
			return persistEpisodeInclusions(tx, f.workflow.ID, &result, "cron")
		})
	}
	require.NoError(t, f.db.Exec("CREATE TRIGGER fail_last_claim BEFORE INSERT ON report_episode_inclusions WHEN NEW.episode_id=5000 BEGIN SELECT RAISE(ABORT,'late failure'); END").Error)
	require.ErrorContains(t, save(), "late failure")
	require.Empty(t, f.inclusionRows(t))
	var reports int64
	require.NoError(t, f.db.Model(&models.Report{}).Count(&reports).Error)
	require.Zero(t, reports)
	require.NoError(t, f.db.Exec("DROP TRIGGER fail_last_claim").Error)
	result.ID = 0
	require.NoError(t, save())
	require.Len(t, f.inclusionRows(t), total)
	require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
		return persistEpisodeInclusions(tx, f.workflow.ID, &result, "cron")
	}))
	require.Len(t, f.inclusionRows(t), total)
}

func TestOfficialClaimConflictRollsBack(t *testing.T) {
	f := newLateArrivalFixture(t)
	cutoff := lateArrivalCutoff(0)
	f.createEpisode(t, "same", "同一集", cutoff.Add(-time.Hour), cutoff.Add(-time.Minute))
	first := f.createOfficialRound(t, "cron", cutoff)
	saved := f.generate(t, &first)
	next := f.createOfficialRound(t, "cron", lateArrivalCutoff(1))
	conflict := models.Report{JobID: next.ID, Title: "冲突", StructuredEpisodes: saved.StructuredEpisodes}
	err := f.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&conflict).Error; err != nil {
			return err
		}
		return persistEpisodeInclusions(tx, f.workflow.ID, &conflict, "cron")
	})
	require.ErrorContains(t, err, "其他报告")
	var count int64
	require.NoError(t, f.db.Model(&models.Report{}).Where("job_id=?", next.ID).Count(&count).Error)
	require.Zero(t, count)
	require.Len(t, f.inclusionRows(t), 1)
}
