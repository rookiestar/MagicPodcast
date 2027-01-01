package services

import (
	"testing"
	"time"

	"magicpodcast/internal/models"
	"magicpodcast/internal/testdb"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func openHomepageReportTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(
		&models.Workflow{},
		&models.Job{},
		&models.Report{},
		&models.Podcast{},
		&models.Episode{},
		&models.EpisodeTriageDecision{},
	))
	return db
}

func seedLiveEpisode(t *testing.T, db *gorm.DB, title string) models.Episode {
	t.Helper()
	podcast := models.Podcast{
		Title: "P-" + title, Author: "A", FeedURL: "https://example.com/" + title + ".xml",
		XYZID: "xyz-" + title, IsSubscribed: true,
	}
	require.NoError(t, db.Create(&podcast).Error)
	episode := models.Episode{
		PodcastID: podcast.ID, GUID: "guid-" + title, Title: title,
		PublishedDate: time.Now().UTC(),
	}
	require.NoError(t, db.Create(&episode).Error)
	return episode
}

func seedPublishedReport(
	t *testing.T,
	db *gorm.DB,
	workflowName string,
	reportType string,
	publish bool,
	jobStatus models.JobStatus,
	completedAt time.Time,
	episodes models.ReportEpisodeList,
	schedule ...string,
) models.Report {
	t.Helper()
	cronSchedule := "0 0 8 * * *"
	if len(schedule) > 0 && schedule[0] != "" {
		cronSchedule = schedule[0]
	}
	workflow := models.Workflow{
		Name:              workflowName,
		Schedule:          cronSchedule,
		ScopeType:         models.ScopeTypeAllSubscribed,
		IsEnabled:         true,
		PublishToHomepage: publish,
		ReportType:        reportType,
	}
	require.NoError(t, db.Create(&workflow).Error)

	end := completedAt
	job := models.Job{
		WorkflowID:  workflow.ID,
		Status:      jobStatus,
		TriggeredBy: "cron",
		EndTime:     &end,
	}
	require.NoError(t, db.Create(&job).Error)

	report := models.Report{
		JobID:              job.ID,
		Title:              workflowName + " report",
		Content:            "# body\n\nfull markdown body for " + workflowName,
		Summary:            "summary",
		GeneratedAt:        completedAt,
		PublishToHomepage:  publish,
		ReportType:         reportType,
		WorkflowName:       workflowName,
		StructuredEpisodes: episodes,
		MatchedCount:       len(episodes),
		EpisodesCount:      len(episodes),
	}
	require.NoError(t, db.Create(&report).Error)
	return report
}

func TestHomepageReportService_IncludesPartialJobsAndIgnoresLegacyPublishFlag(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, loc)
	svc.now = func() time.Time {
		return time.Date(2026, 8, 10, 15, 0, 0, 0, loc)
	}

	live := seedLiveEpisode(t, db, "live-ep")
	todayNoon := time.Date(2026, 8, 10, 12, 0, 0, 0, loc).UTC()

	seedPublishedReport(t, db, "完成日报", "daily", true, models.JobStatusCompleted, todayNoon, models.ReportEpisodeList{
		{EpisodeID: live.ID, Order: 1, EpisodeTitle: live.Title, PodcastTitle: "P", Recommendation: "", Context: "节目上下文"},
	})
	seedPublishedReport(t, db, "部分日报", "daily", false, models.JobStatusPartial, todayNoon, models.ReportEpisodeList{
		{EpisodeID: live.ID, Order: 1, EpisodeTitle: live.Title, PodcastTitle: "P"},
	})
	seedPublishedReport(t, db, "失败日报", "daily", true, models.JobStatusFailed, todayNoon, models.ReportEpisodeList{
		{EpisodeID: live.ID, Order: 1, EpisodeTitle: live.Title, PodcastTitle: "P"},
	})

	today, err := svc.ListToday()
	require.NoError(t, err)
	require.Len(t, today, 2)
	assert.Equal(t, "部分日报", today[0].WorkflowName)
	assert.Equal(t, "完成日报", today[1].WorkflowName)
	assert.NotEmpty(t, today[0].Content)
}

func TestHomepageReportService_ExcludesMissingAndDeletedEpisodes(t *testing.T) {
	loc := time.UTC
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, loc)
	svc.now = func() time.Time { return time.Date(2026, 8, 10, 12, 0, 0, 0, loc) }

	live := seedLiveEpisode(t, db, "kept")
	deleted := seedLiveEpisode(t, db, "deleted")
	require.NoError(t, db.Delete(&deleted).Error)

	seedPublishedReport(t, db, "混合单集", "daily", true, models.JobStatusCompleted,
		time.Date(2026, 8, 10, 10, 0, 0, 0, loc),
		models.ReportEpisodeList{
			{EpisodeID: live.ID, Order: 1, EpisodeTitle: "kept", PodcastTitle: "P", Context: "ctx"},
			{EpisodeID: deleted.ID, Order: 2, EpisodeTitle: "deleted", PodcastTitle: "P"},
			{EpisodeID: 99999, Order: 3, EpisodeTitle: "ghost", PodcastTitle: "P"},
		},
	)
	// All invalid => not listed.
	seedPublishedReport(t, db, "全无效", "daily", true, models.JobStatusCompleted,
		time.Date(2026, 8, 10, 11, 0, 0, 0, loc),
		models.ReportEpisodeList{
			{EpisodeID: 0, Order: 1, EpisodeTitle: "zero"},
			{EpisodeID: 88888, Order: 2, EpisodeTitle: "missing"},
		},
	)

	today, err := svc.ListToday()
	require.NoError(t, err)
	require.Len(t, today, 1)
	assert.Equal(t, "混合单集", today[0].WorkflowName)
	require.Len(t, today[0].Episodes, 1)
	assert.Equal(t, live.ID, today[0].Episodes[0].EpisodeID)
	assert.Equal(t, "ctx", today[0].Episodes[0].Context)
	assert.Empty(t, today[0].Episodes[0].Recommendation)
}

func TestHomepageReportService_PreservesRejectedLinksForSharedPlanner(t *testing.T) {
	loc := time.UTC
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, loc)
	svc.now = func() time.Time { return time.Date(2026, 8, 10, 12, 0, 0, 0, loc) }
	live := seedLiveEpisode(t, db, "link-ep")

	seedPublishedReport(t, db, "链接日报", "daily", true, models.JobStatusCompleted,
		time.Date(2026, 8, 10, 10, 0, 0, 0, loc),
		models.ReportEpisodeList{
			{
				EpisodeID: live.ID, Order: 1, EpisodeTitle: "t", PodcastTitle: "P",
				Link: "javascript:alert(1)", Context: "ctx",
			},
		},
	)

	today, err := svc.ListToday()
	require.NoError(t, err)
	require.Len(t, today, 1)
	assert.Equal(t, "javascript:alert(1)", today[0].Episodes[0].Link)
}

func TestHomepageReportService_HistoryKeepsPublishSnapshotAndMetadataOnly(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, loc)
	svc.now = func() time.Time {
		return time.Date(2026, 8, 10, 15, 0, 0, 0, loc)
	}

	live := seedLiveEpisode(t, db, "hist-ep")
	const page = "https://podcasts.apple.com/cn/podcast/id1612014744?i=1000809469237"
	require.NoError(t, db.Model(&live).UpdateColumn("link", page).Error)
	yesterday := time.Date(2026, 8, 9, 12, 0, 0, 0, loc).UTC()

	// Snapshot published even if workflow later disables publish.
	report := seedPublishedReport(t, db, "往期快照", "daily", true, models.JobStatusCompleted, yesterday, models.ReportEpisodeList{
		{EpisodeID: live.ID, Order: 1, EpisodeTitle: "hist", PodcastTitle: "P", Context: "往期上下文 第二行 第三段"},
	}, "0 0 8 * * 1")
	require.NoError(t, db.Model(&report).Update("content", "# full markdown\n\n## 📝 单集详情\n\n### 节目名称：P\n\n#### 单集名称：hist\n\n**节目详情**:\n\n往期上下文\n第二行\n\n第三段\n\n---\n\n").Error)
	require.NoError(t, db.Model(&models.Workflow{}).Where("name = ?", "往期快照").
		Updates(map[string]interface{}{"publish_to_homepage": false, "report_type": ""}).Error)

	history, err := svc.ListHistory(10)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "往期快照", history[0].WorkflowName)
	assert.Equal(t, "weekly", history[0].ReportType)
	assert.True(t, history[0].MetadataOnly)
	assert.Empty(t, history[0].Content, "history list must not ship full markdown bodies")
	assert.NotEmpty(t, history[0].Episodes)
	assert.Equal(t, page, history[0].Episodes[0].Link)

	full, err := svc.GetPublishedReport(report.ID)
	require.NoError(t, err)
	require.NotNil(t, full)
	assert.Equal(t, "weekly", full.ReportType)
	assert.False(t, full.MetadataOnly)
	assert.Contains(t, full.Content, "full markdown")
	assert.Equal(t, "往期上下文\n第二行\n\n第三段", full.Episodes[0].Context)
}

func TestHomepageReportService_ZeroAndOneAndTwoEpisodes(t *testing.T) {
	loc := time.UTC
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, loc)
	svc.now = func() time.Time { return time.Date(2026, 8, 10, 12, 0, 0, 0, loc) }
	now := time.Date(2026, 8, 10, 10, 0, 0, 0, loc)

	e1 := seedLiveEpisode(t, db, "one")
	e2 := seedLiveEpisode(t, db, "two")

	seedPublishedReport(t, db, "零条", "daily", true, models.JobStatusCompleted, now, nil)
	seedPublishedReport(t, db, "一条", "daily", true, models.JobStatusCompleted, now.Add(time.Hour), models.ReportEpisodeList{
		{EpisodeID: e1.ID, Order: 1, EpisodeTitle: "one", PodcastTitle: "P"},
	})
	seedPublishedReport(t, db, "两条", "weekly", true, models.JobStatusCompleted, now.Add(2*time.Hour), models.ReportEpisodeList{
		{EpisodeID: e1.ID, Order: 1, EpisodeTitle: "one", PodcastTitle: "P"},
		{EpisodeID: e2.ID, Order: 2, EpisodeTitle: "two", PodcastTitle: "P"},
	}, "0 0 8 * * 1")

	today, err := svc.ListToday()
	require.NoError(t, err)
	require.Len(t, today, 2)
	assert.Equal(t, "两条", today[0].WorkflowName)
	assert.Equal(t, "weekly", today[0].ReportType)
	assert.Equal(t, 2, today[0].EpisodeCount)
	assert.Equal(t, "一条", today[1].WorkflowName)
	assert.Equal(t, 1, today[1].EpisodeCount)
}

func TestHomepageReportService_InfersCustomReportTypeFromCron(t *testing.T) {
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, time.UTC)
	svc.now = func() time.Time { return time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC) }
	episode := seedLiveEpisode(t, db, "cron-type")
	now := time.Date(2026, 8, 10, 10, 0, 0, 0, time.UTC)

	seedPublishedReport(t, db, "日报", "weekly", false, models.JobStatusCompleted, now, models.ReportEpisodeList{
		{EpisodeID: episode.ID, Order: 1, EpisodeTitle: episode.Title, PodcastTitle: "P"},
	}, "0 8 * * *")
	seedPublishedReport(t, db, "周报", "daily", false, models.JobStatusCompleted, now.Add(time.Minute), models.ReportEpisodeList{
		{EpisodeID: episode.ID, Order: 1, EpisodeTitle: episode.Title, PodcastTitle: "P"},
	}, "0 0 8 * * 5")
	seedPublishedReport(t, db, "自定义", "daily", false, models.JobStatusCompleted, now.Add(2*time.Minute), models.ReportEpisodeList{
		{EpisodeID: episode.ID, Order: 1, EpisodeTitle: episode.Title, PodcastTitle: "P"},
	}, "0 0 8 1 * *")

	today, err := svc.ListToday()
	require.NoError(t, err)
	require.Len(t, today, 3)
	got := make(map[string]string, len(today))
	for _, report := range today {
		got[report.WorkflowName] = report.ReportType
	}
	assert.Equal(t, "daily", got["日报"])
	assert.Equal(t, "weekly", got["周报"])
	assert.Equal(t, "custom", got["自定义"])
}

func TestHomepageReportService_HistoryLimitCountsDisplayableReports(t *testing.T) {
	loc := time.UTC
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, loc)
	svc.now = func() time.Time { return time.Date(2026, 8, 10, 12, 0, 0, 0, loc) }
	live := seedLiveEpisode(t, db, "history-limit")
	yesterday := time.Date(2026, 8, 9, 10, 0, 0, 0, loc)

	seedPublishedReport(t, db, "旧的有效报告", "daily", false, models.JobStatusCompleted, yesterday, models.ReportEpisodeList{
		{EpisodeID: live.ID, Order: 1, EpisodeTitle: live.Title, PodcastTitle: "P"},
	})
	seedPublishedReport(t, db, "更新的空报告", "daily", false, models.JobStatusCompleted, yesterday.Add(time.Hour), nil)

	history, err := svc.ListHistory(1)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "旧的有效报告", history[0].WorkflowName)
}

func TestHomepageReportService_ThemeUsesReportSummaryThenEpisodeFallback(t *testing.T) {
	loc := time.UTC
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, loc)
	svc.now = func() time.Time { return time.Date(2026, 8, 10, 12, 0, 0, 0, loc) }
	now := time.Date(2026, 8, 10, 10, 0, 0, 0, loc)
	episode := seedLiveEpisode(t, db, "fallback-topic")

	withSummary := seedPublishedReport(t, db, "AI 日报", "daily", true, models.JobStatusCompleted, now, models.ReportEpisodeList{
		{EpisodeID: episode.ID, Order: 1, EpisodeTitle: "单集标题", PodcastTitle: "P"},
	})
	require.NoError(t, db.Model(&withSummary).Update(
		"llm_summary",
		"## AI 组织变革进入落地期\n\n更长的摘要正文。",
	).Error)

	seedPublishedReport(t, db, "基础日报", "daily", true, models.JobStatusCompleted, now.Add(-time.Hour), models.ReportEpisodeList{
		{EpisodeID: episode.ID, Order: 1, EpisodeTitle: "首条精选主题", PodcastTitle: "P"},
	})

	today, err := svc.ListToday()
	require.NoError(t, err)
	require.Len(t, today, 2)
	assert.Equal(t, "AI 组织变革进入落地期", today[0].Theme)
	assert.Equal(t, "首条精选主题", today[1].Theme)
}

func TestHomepageReportService_IncludesGenerationScopedReportStats(t *testing.T) {
	loc := time.UTC
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, loc)
	svc.now = func() time.Time { return time.Date(2026, 8, 10, 12, 0, 0, 0, loc) }
	now := time.Date(2026, 8, 10, 10, 0, 0, 0, loc)
	episode := seedLiveEpisode(t, db, "stats-ep")

	generated := seedPublishedReport(t, db, "统计日报", "daily", true, models.JobStatusCompleted, now, models.ReportEpisodeList{
		{EpisodeID: episode.ID, Order: 1, EpisodeTitle: episode.Title, PodcastTitle: "P"},
	})
	require.NoError(t, db.Model(&generated).Updates(map[string]any{
		"podcasts_count":  3,
		"matched_count":   3,
		"episodes_count":  3,
		"llm_summary":     "可读摘要",
		"llm_model_used":  "deepseek-flash",
		"llm_tokens_used": 7245,
		"llm_error":       "",
	}).Error)

	unknown := seedPublishedReport(t, db, "未知日报", "daily", true, models.JobStatusCompleted, now.Add(-time.Hour), models.ReportEpisodeList{
		{EpisodeID: episode.ID, Order: 1, EpisodeTitle: episode.Title, PodcastTitle: "P"},
	})
	require.NoError(t, db.Model(&unknown).Updates(map[string]any{
		"podcasts_count":  2,
		"matched_count":   2,
		"episodes_count":  2,
		"llm_summary":     "",
		"llm_model_used":  "",
		"llm_tokens_used": 0,
		"llm_error":       "",
	}).Error)

	today, err := svc.ListToday()
	require.NoError(t, err)
	require.Len(t, today, 2)
	assert.Equal(t, "generated", today[0].ReportStats.AIStatus)
	assert.Equal(t, "3 个节目 · 3 集 · AI 已生成 · deepseek-flash · 7.2K Token", today[0].ReportStats.Line)
	assert.Equal(t, 3, today[0].ReportStats.PodcastsCount)
	assert.Equal(t, 3, today[0].ReportStats.EpisodesCount)
	assert.Equal(t, "unknown", today[1].ReportStats.AIStatus)
	assert.Nil(t, today[1].ReportStats.Tokens)
	assert.Contains(t, today[1].ReportStats.Line, "Token 未知")
}

func TestHomepageInitialCrossesBatchesBeforeFirstValidDay(t *testing.T) {
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, time.UTC)
	now := time.Date(2026, 12, 31, 6, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now.AddDate(0, 0, 1) }
	ep := seedLiveEpisode(t, db, "live")
	items := models.ReportEpisodeList{{EpisodeID: ep.ID, Order: 1, EpisodeTitle: ep.Title, PodcastTitle: "P"}}
	seedPublishedReport(t, db, "previous", "daily", true, models.JobStatusCompleted, now.AddDate(0, 0, -1), items)
	for i := 0; i < 10; i++ {
		seedPublishedReport(t, db, "visible", "daily", true, models.JobStatusCompleted, now.Add(time.Duration(i)*time.Minute), items)
		seedPublishedReport(t, db, "missing", "daily", true, models.JobStatusCompleted, now.Add(time.Hour+time.Duration(i)*time.Minute), nil)
	}
	result, err := svc.ListInitial()
	require.NoError(t, err)
	require.Len(t, result.Latest, 10)
	require.NotEmpty(t, result.Latest[0].Content)
	for _, row := range result.Latest[1:] {
		require.Empty(t, row.Content)
	}
}

func TestHomepageReportService_InitialIncludesOnlyOneFullReport(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, loc)
	morning := time.Date(2026, 8, 10, 1, 0, 0, 0, loc)
	svc.now = func() time.Time { return morning.Add(12 * time.Hour) }
	episode := seedLiveEpisode(t, db, "initial-live")
	episodes := models.ReportEpisodeList{
		{EpisodeID: episode.ID, Order: 1, EpisodeTitle: episode.Title, PodcastTitle: "Podcast"},
	}

	newer := seedPublishedReport(t, db, "newer", "daily", true, models.JobStatusCompleted, morning.UTC(), episodes)
	older := seedPublishedReport(t, db, "older", "daily", true, models.JobStatusPartial, morning.Add(-time.Minute).UTC(), episodes)
	previousDay := seedPublishedReport(t, db, "previous day", "daily", true, models.JobStatusCompleted, morning.Add(-2*time.Hour).UTC(), episodes)
	seedPublishedReport(t, db, "empty", "daily", true, models.JobStatusCompleted, morning.Add(time.Hour).UTC(), nil)

	initial, err := svc.ListInitial()
	require.NoError(t, err)
	require.Len(t, initial.Today, 2)
	assert.Equal(t, newer.ID, initial.Today[0].ID)
	assert.Equal(t, newer.Content, initial.Today[0].Content)
	require.Len(t, initial.Today[0].Episodes, 1)
	assert.Equal(t, older.ID, initial.Today[1].ID)
	assert.True(t, initial.Today[1].MetadataOnly)
	assert.Empty(t, initial.Today[1].Content)
	assert.Empty(t, initial.Today[1].Episodes)
	assert.Equal(t, 1, initial.Today[1].EpisodeCount)
	assert.Empty(t, initial.History)
	assert.Empty(t, initial.Latest)

	svc.now = func() time.Time { return morning.AddDate(0, 0, 1) }
	initial, err = svc.ListInitial()
	require.NoError(t, err)
	assert.Empty(t, initial.Today)
	require.Len(t, initial.Latest, 2)
	assert.Equal(t, newer.ID, initial.Latest[0].ID)
	assert.Equal(t, newer.Content, initial.Latest[0].Content)
	assert.Equal(t, older.ID, initial.Latest[1].ID)
	assert.Empty(t, initial.Latest[1].Content)

	directory, err := svc.ListHistoryDirectory(30)
	require.NoError(t, err)
	require.Len(t, directory.History, 3)
	assert.Equal(t, previousDay.ID, directory.History[2].ID)
	for _, report := range directory.History {
		assert.True(t, report.MetadataOnly)
		assert.Empty(t, report.Content)
		assert.Empty(t, report.Episodes)
	}
}

func TestHomepageReportRefreshUsesOneEpisodeQuery(t *testing.T) {
	db := openHomepageReportTestDB(t)
	svc := NewHomepageReportServiceWithLocation(db, time.UTC)
	first := seedLiveEpisode(t, db, "new-link")
	second := seedLiveEpisode(t, db, "keep-link")
	original := "https://example.org/original"
	report := seedPublishedReport(t, db, "历史正文", "daily", true, models.JobStatusCompleted, time.Now().UTC().Add(-48*time.Hour), models.ReportEpisodeList{
		{EpisodeID: first.ID, Order: 1, EpisodeTitle: first.Title, PodcastTitle: "P", Link: "  "},
		{EpisodeID: second.ID, Order: 2, EpisodeTitle: second.Title, PodcastTitle: "P", Link: original},
	})
	before, err := svc.GetPublishedReport(report.ID)
	require.NoError(t, err)
	require.Len(t, before.Episodes, 2)
	require.Empty(t, before.Episodes[0].Link)
	current := "https://example.org/current"
	require.NoError(t, db.Model(&models.Episode{}).Where("id IN ?", []uint{first.ID, second.ID}).UpdateColumn("link", current).Error)
	queries := 0
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:count_live_episodes", func(tx *gorm.DB) {
		if tx.Statement.Table == "episodes" {
			queries++
		}
	}))
	after, err := svc.GetPublishedReport(report.ID)
	require.NoError(t, err)
	require.Equal(t, 1, queries)
	require.Equal(t, before.Content, after.Content)
	require.Len(t, after.Episodes, 2)
	require.Equal(t, first.ID, after.Episodes[0].EpisodeID)
	require.Equal(t, current, after.Episodes[0].Link)
	require.Equal(t, second.ID, after.Episodes[1].EpisodeID)
	require.Equal(t, original, after.Episodes[1].Link)
}

func TestReportCoverageThroughHistoryAndDetail(t *testing.T) {
	db := openHomepageReportTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}, &models.JobExecution{}, &models.ReportRevision{}))
	svc := NewHomepageReportService(db)
	e := seedLiveEpisode(t, db, "405游局")
	r := seedPublishedReport(t, db, "游戏与动漫", "weekly", true, models.JobStatusPartial, time.Now().AddDate(0, 0, -7), models.ReportEpisodeList{{EpisodeID: e.ID, EpisodeTitle: e.Title, PodcastTitle: "405游局"}})
	for i := uint(1); i <= 2; i++ {
		require.NoError(t, db.Create(&models.JobExecution{JobID: r.JobID, PodcastID: &i}).Error)
	}
	gap := models.FeedGap{JobID: r.JobID, ReportID: r.ID, PodcastID: e.PodcastID, State: models.GapManual, Evidence: "等待核实收录", Pending: 1}
	require.NoError(t, db.Create(&gap).Error)
	require.NoError(t, db.Create(&models.ReportRevision{ReportID: r.ID, Version: 1, Kind: "initial"}).Error)
	first, err := svc.ListHistoryDirectory(10)
	require.NoError(t, err)
	require.Len(t, first.History, 1)
	require.Equal(t, 1, first.History[0].Coverage.Verified)
	require.Equal(t, 2, first.History[0].Coverage.Total)
	require.Equal(t, gap.Evidence, first.History[0].Coverage.Reason)
	require.NoError(t, db.Model(&gap).Update("state", models.GapIncluded).Error)
	require.NoError(t, db.Create(&models.ReportRevision{ReportID: r.ID, Version: 2, Kind: "append", Added: 1, SummaryState: "pending", Previous: []byte("private")}).Error)
	detail, err := svc.GetPublishedReport(r.ID)
	require.NoError(t, err)
	require.Equal(t, 2, detail.Coverage.Verified)
	require.Equal(t, 1, detail.Coverage.Added)
	require.Equal(t, "pending", detail.Coverage.Summary)
	require.Empty(t, detail.Coverage.Reason)
	require.Equal(t, e.ID, detail.Episodes[0].EpisodeID)
	again, err := svc.ListHistoryDirectory(10)
	require.NoError(t, err)
	require.Equal(t, detail.Coverage, again.History[0].Coverage)
}
