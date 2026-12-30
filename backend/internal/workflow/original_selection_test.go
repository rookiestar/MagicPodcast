package workflow

import (
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
)

func TestScheduledPartialSaveSelection(t *testing.T) {
	for _, trigger := range []string{"cron", "cron-catchup"} {
		t.Run(trigger, func(t *testing.T) {
			f := newLateArrivalFixture(t)
			require.NoError(t, f.db.AutoMigrate(&models.FeedGap{}))
			cutoff := lateArrivalBase
			job := f.createOfficialRound(t, trigger, cutoff)
			require.NoError(t, f.db.Model(&models.JobExecution{}).Where("job_id=?", job.ID).Update("status", models.ExecutionStatusFailed).Error)
			f.workflow.RulesConfig = models.RulesConfig{TimeRange: 7, Keywords: "回放", LLMUserPrompt: "private"}
			require.NoError(t, freezeSelection(f.db, &job, &f.workflow, []models.Podcast{f.podcast}))
			require.NoError(t, f.db.Model(&f.workflow).Update("rules_config", models.RulesConfig{Keywords: "修改之后"}).Error)
			require.NoError(t, f.db.Model(&job).Update("status", models.JobStatusFinalizing).Error)
			f.createEpisode(t, "a", "回放 大食话", cutoff.Add(-time.Hour), cutoff.Add(-time.Minute))
			f.createEpisode(t, "b", "回放 about热水频道", cutoff, cutoff.Add(-time.Second))
			f.createEpisode(t, "c", "无关内容", cutoff, cutoff)
			report, err := NewReportGenerator(f.db, nil).generateForJob(t.Context(), &models.Job{BaseModel: models.BaseModel{ID: job.ID}}, nil, models.JobStatusFailed)
			require.NoError(t, err)
			var stored models.Job
			require.NoError(t, f.db.First(&stored, job.ID).Error)
			require.Equal(t, models.JobStatusPartial, stored.Status)
			require.Empty(t, stored.Selection.Rules.LLMUserPrompt)
			require.Equal(t, cutoff.AddDate(0, 0, -7), report.TimeRangeStart.UTC())
			require.Equal(t, cutoff, report.TimeRangeEnd.UTC())
			require.Contains(t, report.Content, "1 失败")
			require.Contains(t, report.Content, "待核实")
			require.Len(t, f.inclusionRows(t), 2)
			require.Equal(t, 2, report.MatchedCount)
			var gap models.FeedGap
			require.NoError(t, f.db.Where("job_id=?", job.ID).First(&gap).Error)
			require.NotNil(t, gap.DueAt)
			require.Contains(t, report.Content, "待核实")
		})
	}
}

func TestOriginalSelectionAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rules models.RulesConfig
		count int
	}{
		{"all", models.RulesConfig{}, 3},
		{"days", models.RulesConfig{TimeRange: 1}, 2},
		{"incremental", models.RulesConfig{TimeRange: -1}, 1},
		{"filters", models.RulesConfig{TimeRange: 1, MinDuration: 60, Keywords: "技术", ExcludeWords: "广告", MaxResults: 1}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLateArrivalFixture(t)
			require.NoError(t, f.db.AutoMigrate(&models.FeedGap{}))
			cutoff := lateArrivalBase
			job := f.createOfficialRoundAt(t, "cron-catchup", cutoff.AddDate(0, 0, 5), cutoff.AddDate(0, 0, 5))
			job.PlannedAt = &cutoff
			require.NoError(t, f.db.Model(&job).Update("planned_at", cutoff).Error)
			historical, err := OriginalSelection(f.db, job.ID, f.podcast.ID)
			require.NoError(t, err)
			require.Nil(t, historical)
			f.workflow.RulesConfig = tc.rules
			since := cutoff.AddDate(0, 0, -1)
			f.podcast.LastEpisodeSyncAt = &since
			require.NoError(t, freezeSelection(f.db, &job, &f.workflow, []models.Podcast{f.podcast}))
			saved, err := OriginalSelection(f.db, job.ID, f.podcast.ID)
			require.NoError(t, err)
			require.NotNil(t, saved)
			require.Equal(t, tc.rules, saved.Rules)
			require.NotEmpty(t, saved.Targets[f.podcast.ID].Identity)
			require.NoError(t, f.db.Model(&f.workflow).Updates(map[string]any{"rules_config": models.RulesConfig{Keywords: "修改后的条件"}, "scope_config": models.ScopeConfig{PodcastIDs: []int{99}}}).Error)
			require.NoError(t, f.db.Model(&models.Podcast{}).Where("id=?", f.podcast.ID).Update("last_episode_sync_at", cutoff).Error)
			add := func(key, title string, dt time.Time, seconds int) models.Episode {
				ep := f.createEpisode(t, key, title, dt, dt)
				require.NoError(t, f.db.Model(&ep).Update("duration", seconds).Error)
				return ep
			}
			add("old", "过期", since.Add(-time.Hour), 90)
			add("bound", "技术", since, 90)
			winner := add("at", "技术", cutoff, 90)
			add("future", "技术", cutoff.Add(time.Second), 90)
			list := add("list", "技术", cutoff, 90)
			require.NoError(t, f.db.Model(&list).Update("collection_only", true).Error)
			imported := add("hist", "技术", cutoff, 90)
			require.NoError(t, f.db.Model(&imported).Update("history_import", true).Error)
			if tc.name == "filters" {
				add("blocked", "技术 广告", cutoff, 120)
				add("short", "技术", cutoff, 60)
				add("miss", "无关", cutoff, 120)
				prior := f.createOfficialRound(t, "cron", cutoff.AddDate(0, 0, -2))
				previous := f.generate(t, &prior)
				claimed := add("claimed", "技术 已收录", cutoff, 120)
				require.NoError(t, f.db.Create(&models.ReportEpisodeInclusion{WorkflowID: f.workflow.ID, EpisodeID: claimed.ID, ReportID: previous.ID, JobID: prior.ID, Trigger: "cron"}).Error)
			}
			report := f.generate(t, &job)
			require.Equal(t, tc.count, report.MatchedCount)
			want := map[string][]uint{"all": {3, 2, 1}, "days": {3, 2}, "incremental": {3}, "filters": {3}}
			var got []uint
			for _, ep := range report.StructuredEpisodes {
				got = append(got, ep.EpisodeID)
			}
			require.Equal(t, want[tc.name], got)
			t.Logf("%s 选中 %v，1 早于最近一天，2 恰在下界，3 位于截止；4 超过截止，5 清单专属，6 历史导入", tc.name, got)
			if tc.name == "filters" {
				t.Log("7 含广告，8 时长正好60秒，9 缺少技术关键词，10 其他正式报告已收录，2 排在逐档最新1集之外")
			}
			require.Equal(t, winner.ID, report.StructuredEpisodes[0].EpisodeID)
			require.True(t, cutoff.Equal(report.TimeRangeEnd))
		})
	}
}

func TestUnverifiedRankingOrSourceWaitsForReview(t *testing.T) {
	for _, changeSource := range []bool{true, false} {
		f := newLateArrivalFixture(t)
		require.NoError(t, f.db.AutoMigrate(&models.FeedGap{}))
		job := f.createOfficialRound(t, "cron", lateArrivalBase)
		if !changeSource {
			f.workflow.RulesConfig.MaxResults = 1
		}
		require.NoError(t, freezeSelection(f.db, &job, &f.workflow, []models.Podcast{f.podcast}))
		if changeSource {
			require.NoError(t, f.db.Model(&f.podcast).Update("feed_url", "https://example.invalid/other").Error)
		}
		if !changeSource {
			require.NoError(t, f.db.Model(&models.JobExecution{}).Where("job_id=?", job.ID).Update("status", models.ExecutionStatusFailed).Error)
		}
		f.createEpisode(t, "a", "首集", lateArrivalBase, lateArrivalBase)
		f.createEpisode(t, "b", "次集", lateArrivalBase, lateArrivalBase)
		require.Zero(t, f.generate(t, &job).MatchedCount)
		var gap models.FeedGap
		require.NoError(t, f.db.First(&gap).Error)
		require.NotNil(t, gap.Selection)
		require.Nil(t, gap.RecoveredAt)
		if changeSource {
			require.Empty(t, gap.Identity)
			require.Nil(t, gap.DueAt)
		} else {
			require.NotNil(t, gap.DueAt)
		}
	}
}

func TestOldJobRuleEvidenceBeforeRegeneration(t *testing.T) {
	f := newLateArrivalFixture(t)
	require.NoError(t, f.db.AutoMigrate(&models.FeedGap{}))
	job := f.createOfficialRound(t, "cron", lateArrivalBase)
	require.NoError(t, f.db.Model(&models.JobExecution{}).Where("job_id=?", job.ID).Update("status", models.ExecutionStatusFailed).Error)
	require.NoError(t, f.db.Model(&f.workflow).Update("rules_config", models.RulesConfig{Keywords: "今日规则"}).Error)
	f.generate(t, &job)
	var gap models.FeedGap
	require.NoError(t, f.db.First(&gap).Error)
	require.Nil(t, gap.Selection)
}
