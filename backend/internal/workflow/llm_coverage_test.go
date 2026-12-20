package workflow

import (
	"fmt"
	"testing"
	"time"

	"magicpodcast/internal/llm"
	"magicpodcast/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newCoverageReport(t *testing.T) *models.Report {
	t.Helper()
	return &models.Report{Title: "覆盖测试", MatchedCount: 10, EpisodesCount: 10, PodcastsCount: 1}
}

// TestApplyLLMOutcomeWithCoverageSuccess 完整覆盖：分母为实际条目数。
func TestApplyLLMOutcomeWithCoverageSuccess(t *testing.T) {
	report := newCoverageReport(t)
	ApplyLLMOutcomeWithCoverage(report, 10, &llm.SummaryResult{
		Summary: "完整摘要", ModelUsed: "deepseek-flash", TokensUsed: 40,
		RequestedEpisodes: 10, OfferedEpisodes: 10, Attempts: 1,
	}, nil, false)

	assert.Equal(t, models.AIStatusGenerated, report.DeriveAIStatus())
	assert.Equal(t, 10, report.LLMSummaryTotal)
	assert.Equal(t, 10, report.LLMSummaryCovered)
	assert.Empty(t, report.LLMCoverageLimited)
	assert.Empty(t, report.LLMErrorKind)
	assert.Equal(t, 1, report.LLMAttempts)
}

// TestApplyLLMOutcomeWithCoverageSampling 主动抽样：覆盖数与上限原因。
func TestApplyLLMOutcomeWithCoverageSampling(t *testing.T) {
	report := newCoverageReport(t)
	ApplyLLMOutcomeWithCoverage(report, 25, &llm.SummaryResult{
		Summary: "抽样摘要", OfferedEpisodes: 20, RequestedEpisodes: 25, Attempts: 1,
	}, nil, false)

	assert.Equal(t, models.AIStatusSampling, report.DeriveAIStatus())
	assert.Equal(t, models.CoverageLimitedSampling, report.LLMCoverageLimited)
	assert.Equal(t, 20, report.LLMSummaryCovered)
	assert.Equal(t, 25, report.LLMSummaryTotal)
	stats := report.BuildReportStats()
	assert.Contains(t, stats.Line, "主动抽样 20/25")
	assert.Equal(t, models.FieldStatusKnown, stats.CoverageStatus)
}

// TestApplyLLMOutcomeWithCoverageRejected 定位剔除：显示 9/10（内容拒绝）。
func TestApplyLLMOutcomeWithCoverageRejected(t *testing.T) {
	report := newCoverageReport(t)
	ApplyLLMOutcomeWithCoverage(report, 10, &llm.SummaryResult{
		Summary: "九集摘要", OfferedEpisodes: 9, RequestedEpisodes: 10,
		ExcludedEpisodes: []string{"被拒单集"}, Attempts: 2,
	}, nil, false)

	assert.Equal(t, models.AIStatusPartial, report.DeriveAIStatus())
	assert.Equal(t, models.CoverageLimitedRejected, report.LLMCoverageLimited)
	assert.Equal(t, 9, report.LLMSummaryCovered)
	stats := report.BuildReportStats()
	assert.Contains(t, stats.Line, "摘要覆盖 9/10（内容拒绝）")
	assert.Equal(t, 2, report.LLMAttempts)
}

// TestApplyLLMOutcomeWithCoverageFailure 整批内容拒绝：保留清单，覆盖为 0，
// 错误类别区分；失败不覆盖既有有效摘要。
func TestApplyLLMOutcomeWithCoverageFailure(t *testing.T) {
	report := newCoverageReport(t)
	rejectErr := &llm.APIStatusError{StatusCode: 400, Message: "Content Exists Potential Risk"}
	ApplyLLMOutcomeWithCoverage(report, 4, nil, fmt.Errorf("LLM摘要生成失败: %w", rejectErr), false)

	assert.Equal(t, models.AIStatusNotGenerated, report.DeriveAIStatus())
	assert.Equal(t, string(llm.ErrorKindContentReject), report.LLMErrorKind)
	assert.Equal(t, 0, report.LLMSummaryCovered)
	assert.Equal(t, 4, report.LLMSummaryTotal)
	assert.Equal(t, models.CoverageLimitedService, report.LLMCoverageLimited)
	stats := report.BuildReportStats()
	assert.Equal(t, models.FieldStatusKnown, stats.CoverageStatus)
	assert.Contains(t, stats.Line, "摘要覆盖 0/4")

	// 既有有效摘要 + 后续失败：不覆盖有效版本。
	valid := newCoverageReport(t)
	valid.LLMSummary = "原有效摘要"
	ApplyLLMOutcomeWithCoverage(valid, 4, nil, fmt.Errorf("网络中断"), false)
	assert.Equal(t, "原有效摘要", valid.LLMSummary)
	assert.Equal(t, models.AIStatusGenerated, valid.DeriveAIStatus())
}

// TestApplyLLMOutcomeWithCoverageTruncated 截断：覆盖证据未知，不伪造。
func TestApplyLLMOutcomeWithCoverageTruncated(t *testing.T) {
	report := newCoverageReport(t)
	ApplyLLMOutcomeWithCoverage(report, 10, &llm.SummaryResult{Summary: "半份", Incomplete: true},
		fmt.Errorf("LLM摘要生成失败: %w", llm.ErrIncompleteCompletion), false)

	assert.Equal(t, models.AIStatusIncomplete, report.DeriveAIStatus())
	assert.Equal(t, string(llm.ErrorKindTruncated), report.LLMErrorKind)
	assert.Equal(t, 0, report.LLMSummaryTotal, "截断时覆盖证据未知")
	stats := report.BuildReportStats()
	assert.Equal(t, models.FieldStatusUnknown, stats.CoverageStatus)
}

// TestDeriveAIStatusPendingVerification 在途/中断标记呈现「结果待核实」。
func TestDeriveAIStatusPendingVerification(t *testing.T) {
	report := newCoverageReport(t)
	report.LLMSummary = "旧摘要"
	started := time.Now().Add(-time.Hour)
	report.LLMAttemptStartedAt = &started
	assert.Equal(t, models.AIStatusPendingVerification, report.DeriveAIStatus())
	assert.Equal(t, "AI 结果待核实", models.AIStatusLabel(report.DeriveAIStatus()))

	// 旧数据（无覆盖事实、无标记）：unknown。
	legacy := newCoverageReport(t)
	legacy.LLMSummary = "旧摘要"
	assert.Equal(t, models.AIStatusGenerated, legacy.DeriveAIStatus())
	stats := legacy.BuildReportStats()
	assert.Equal(t, models.FieldStatusUnknown, stats.CoverageStatus)
}

// TestClaimSummaryAttempt 在途标记：同实例拒绝重复点击；跨实例（重启）
// 遗留标记由显式重试接管；空报告的无数据路径释放标记。
func TestClaimSummaryAttempt(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:claim_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Report{}))

	report := models.Report{Title: "在途标记"}
	require.NoError(t, db.Create(&report).Error)

	claimed, err := ClaimSummaryAttempt(db, report.ID)
	require.NoError(t, err)
	require.True(t, claimed, "空闲报告可认领")

	claimedAgain, err := ClaimSummaryAttempt(db, report.ID)
	require.NoError(t, err)
	require.False(t, claimedAgain, "同实例重复点击被拒绝（不产生重复计费请求）")

	var after models.Report
	require.NoError(t, db.First(&after, report.ID).Error)
	require.NotNil(t, after.LLMAttemptStartedAt)
	require.Equal(t, GenerationInstanceID(), after.LLMAttemptInstance)
	require.Equal(t, models.AIStatusPendingVerification, after.DeriveAIStatus())

	ReleaseSummaryAttempt(db, report.ID)
	var released models.Report
	require.NoError(t, db.First(&released, report.ID).Error)
	require.Nil(t, released.LLMAttemptStartedAt)
	require.Empty(t, released.LLMAttemptInstance)
	require.Equal(t, models.AIStatusNotNeeded, released.DeriveAIStatus(), "释放标记后回到无摘要状态")
}

// TestStoredReportSummaryRegenerationReusesSelection 重生成只读原选集：
// 原报告之后的晚到单集不进入重生成的摘要输入。
func TestStoredReportSummaryRegenerationReusesSelection(t *testing.T) {
	f := newLateArrivalFixture(t)
	c0 := lateArrivalCutoff(0)

	first := f.createEpisode(t, "regen-first", "原选集单集", c0.Add(-2*time.Hour), c0.Add(-time.Hour))
	job0 := f.createOfficialRound(t, "cron", c0)
	report0 := f.generate(t, &job0)
	require.Equal(t, []uint{first.ID}, structuredIDs(report0))
	f.backdateReport(t, report0, c0.Add(1*time.Minute), c0.Add(5*time.Minute))

	// 原报告生成之后才入库的晚到单集：不属于原选集。
	late := f.createEpisode(t, "regen-late", "晚到不参与重生成", c0.Add(-6*time.Hour), c0.Add(2*time.Hour))

	var job models.Job
	require.NoError(t, f.db.Preload("Workflow").First(&job, job0.ID).Error)
	var report models.Report
	require.NoError(t, f.db.Where("job_id = ?", job0.ID).First(&report).Error)

	rg := NewReportGenerator(f.db, &stubSummarizer{})
	data, err := rg.StoredReportSummaryEpisodes(&job, &report)
	require.NoError(t, err)
	total := 0
	for _, podcast := range data {
		for _, episode := range podcast.Episodes {
			total++
			require.NotEqual(t, late.ID, episode.EpisodeID, "重生成不重新抓取、不扩选集")
		}
	}
	require.Equal(t, 1, total)
}

func TestRefreshDoesNotDowngradeCoverage(t *testing.T) {
	report := newCoverageReport(t)
	report.LLMSummary = "旧版"
	report.LLMSummaryTotal = 10
	report.LLMSummaryCovered = 9
	ApplyLLMOutcomeWithCoverage(report, 10, &llm.SummaryResult{Summary: "摘要", OfferedEpisodes: 5, TokensUsed: 456}, nil, true)
	require.Equal(t, "旧版", report.LLMSummary)
	require.Equal(t, 456, report.LLMAttemptTokens)
	ApplyLLMOutcomeWithCoverage(report, 10, nil, llm.ErrSentUnknown, true)
	require.Equal(t, "旧版", report.LLMSummary)
	require.Equal(t, 9, report.LLMSummaryCovered)
	require.Equal(t, models.AIStatusPendingVerification, report.DeriveAIStatus())
}

func TestReportVersionClaimRejectsStaleRelease(t *testing.T) {
	db := newPatrolDB(t)
	report := models.Report{Title: "版本核对"}
	require.NoError(t, db.Create(&report).Error)
	ok, err := ClaimReportVersion(db, report.ID, report.UpdatedAt, "active")
	require.NoError(t, err)
	require.True(t, ok)
	ReleaseSummaryAttempt(db, report.ID, "obsolete")
	ok, err = ClaimReportVersion(db, report.ID, report.UpdatedAt, "another")
	require.NoError(t, err)
	require.False(t, ok)
	ReleaseSummaryAttempt(db, report.ID, "active")
	require.NoError(t, db.Model(&models.Report{}).Where("id=?", report.ID).Update("title", "新版本").Error)
	ok, err = ClaimReportVersion(db, report.ID, report.UpdatedAt, "older")
	require.NoError(t, err)
	require.False(t, ok)
}
func TestCoverageSurvivesPersistence(t *testing.T) {
	f := newLateArrivalFixture(t)
	cutoff := lateArrivalCutoff(0)
	first := f.createOfficialRound(t, "cron", cutoff)
	for i := 0; i < 10; i++ {
		f.createEpisode(t, fmt.Sprint("guid-", i), fmt.Sprint("单集", i), cutoff.Add(-time.Hour), cutoff.Add(-time.Hour))
	}
	require.NoError(t, f.db.Model(&f.workflow).Update("rules_config", models.RulesConfig{TimeRange: 1, LLMEnabled: true}).Error)
	stub := &stubSummarizer{result: &llm.SummaryResult{Summary: "九集", OfferedEpisodes: 9, ExcludedEpisodes: []string{"单集1"}, TokensUsed: 55, Attempts: 2}}
	g := NewReportGenerator(f.db, stub)
	report, e := g.GenerateForJob(t.Context(), &first)
	require.NoError(t, e)
	var saved models.Report
	require.NoError(t, f.db.First(&saved, report.ID).Error)
	require.Len(t, saved.StructuredEpisodes, 10)
	require.Equal(t, 9, saved.LLMSummaryCovered)
	require.Equal(t, 10, saved.LLMSummaryTotal)
	require.Equal(t, 2, saved.LLMAttempts)
	require.Equal(t, 55, saved.LLMAttemptTokens)
	require.Equal(t, models.AIStatusPartial, saved.DeriveAIStatus())
	_, e = g.GenerateForJob(t.Context(), &first)
	require.NoError(t, e)
	require.Equal(t, 1, stub.calls)
}
