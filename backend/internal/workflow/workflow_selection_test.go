package workflow

import (
	"fmt"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWorkflowWindowAndFilters(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cfg      models.RulesConfig
		expected int
	}{
		{"default", models.RulesConfig{}, 3},
		{"all-time mode with legacy days", models.RulesConfig{TimeRange: 7, TimeRangeMode: "all_time"}, 3},
		{"since legacy", models.RulesConfig{TimeRange: -1}, 3},
		{"edit while fetching", models.RulesConfig{TimeRange: 1}, 3},
		{"since", models.RulesConfig{TimeRange: -1, TimeRangeMode: "since_last_update"}, 3},
		{"one-day", models.RulesConfig{TimeRange: 1}, 3},
		{"filters", models.RulesConfig{TimeRange: 1, MinDuration: 1800, Keywords: "技术", ExcludeWords: "广告", MaxResults: 1}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := time.Now().UTC().Truncate(time.Second)
			body := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel><title>Test Show</title><link>https://example.com</link><description>audit</description>`
			for i, title := range []string{"技术", "广告", "音乐"} {
				body += fmt.Sprintf("<item><guid>guid-%d</guid><title>%s</title><pubDate>%s</pubDate><itunes:duration>%d</itunes:duration><enclosure url=\"https://audio.example.org/%d.mp3\" length=\"100000\" type=\"audio/mpeg\"/></item>", i, title, at.Add(-time.Duration(i+1)*time.Hour).Format(http.TimeFormat), 3600/(1+i), i)
			}
			body += "</channel></rss>"
			f := newLateArrivalFixture(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/robots.txt" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if tc.name == "edit while fetching" {
					updated := models.RulesConfig{TimeRange: 1, Keywords: "未命中的新条件"}
					if err := f.db.Model(&models.Workflow{}).Where("id=?", f.workflow.ID).Update("rules_config", updated).Error; err != nil {
						t.Error(err)
					}
				}
				w.Header().Set("Content-Type", "application/rss+xml")
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()
			db := f.db
			sq, e := db.DB()
			require.NoError(t, e)
			defer sq.Close()
			sq.SetMaxOpenConns(1)
			require.NoError(t, db.AutoMigrate(&models.EpisodeExternalRef{}, &models.PodcastHistorySyncTask{}, &models.SyncConfig{}, &models.JobFeedAttempt{}, &models.FeedGap{}))
			require.NoError(t, db.Model(&f.podcast).Updates(map[string]any{"feed_url": server.URL + "/feed.xml", "last_episode_sync_at": at.Add(-5 * time.Hour)}).Error)
			f.workflow.RulesConfig = tc.cfg
			require.NoError(t, db.Save(&f.workflow).Error)
			executor := newBatchExecutor(t, db, feed.NewCoordinator(feed.CoordinatorConfig{DomainPolicies: map[string]feed.DomainPolicy{feed.TargetDomain(server.URL): {MaxConcurrency: 1}}}))
			executor.UseInstantBatchClock()
			job, err := executor.Execute(t.Context(), &f.workflow, "cron")
			require.NoError(t, err)
			var rep models.Report
			require.NoError(t, db.Where("job_id=?", job.ID).First(&rep).Error)
			t.Logf("%s status=%s actual created=%d matched=%d window=%s expected=%d", tc.name, job.Status, job.EpisodesCreated, rep.MatchedCount, rep.TimeRangeEnd.Sub(rep.TimeRangeStart), tc.expected)
			require.Equal(t, tc.expected, job.EpisodesCreated)
			require.Equal(t, tc.expected, rep.MatchedCount)
		})
	}
}

func TestSinceLastUpdateUsesDeliveredWindowPerShow(t *testing.T) {
	f := newLateArrivalFixture(t)
	f.workflow.RulesConfig = models.RulesConfig{TimeRange: -1, TimeRangeMode: "since_last_update"}
	require.NoError(t, f.db.Save(&f.workflow).Error)
	f.createEpisode(t, "older", "older", lateArrivalBase.AddDate(-1, 0, 0), lateArrivalBase.Add(-time.Hour))
	first := f.createOfficialRound(t, "cron", lateArrivalBase)
	require.Equal(t, 1, f.generate(t, &first).MatchedCount)
	f.createEpisode(t, "later", "later", lateArrivalBase.Add(time.Hour), lateArrivalBase.Add(time.Hour))
	failed := f.createOfficialRound(t, "cron", lateArrivalBase.Add(2*time.Hour))
	require.NoError(t, f.db.Model(&failed).Update("status", models.JobStatusFailed).Error)
	second := f.createOfficialRound(t, "cron", lateArrivalBase.Add(3*time.Hour))
	require.Equal(t, 1, f.generate(t, &second).MatchedCount)
	third := f.createOfficialRound(t, "cron", lateArrivalBase.Add(4*time.Hour))
	require.Zero(t, f.generate(t, &third).MatchedCount)
}

func TestEpisodeRuleBoundaries(t *testing.T) {
	rules := models.RulesConfig{MinDuration: 1800, Keywords: "AI，技术, ", ExcludeWords: "广告,AdVERT"}
	for _, tc := range []struct {
		title, notes string
		seconds      int
		want         bool
	}{
		{"技术", "", 1799, false}, {"技术", "", 1800, false}, {"技术", "", 1801, true}, {"技术", "", 0, false},
		{"谈话", "ai", 2000, true}, {"技术", "Advert", 2000, false}, {"广告", "技术", 2000, false}, {"日常", "", 2000, false},
	} {
		require.Equal(t, tc.want, rules.MatchesEpisode(tc.title, tc.notes, tc.seconds), tc)
	}
}

func TestFirstIncrementAcrossManyShows(t *testing.T) {
	f := newLateArrivalFixture(t)
	at := lateArrivalBase
	const total = 1050
	f.workflow.RulesConfig = models.RulesConfig{TimeRange: -1, TimeRangeMode: "since_last_update", MaxResults: 1}
	require.NoError(t, f.db.Save(&f.workflow).Error)
	job := f.createOfficialRound(t, "cron", at)
	require.NoError(t, f.db.Exec("WITH RECURSIVE nums(x) AS(SELECT 2 UNION ALL SELECT x+1 FROM nums WHERE x<?) INSERT INTO podcasts(id,title,feed_url) SELECT x,'节目'||x,'seed-'||x FROM nums", total).Error)
	require.NoError(t, f.db.Exec("INSERT INTO job_executions(job_id,podcast_id,podcast_title,status,log_info) SELECT ?,id,title,?,? FROM podcasts WHERE id>1", job.ID, models.ExecutionStatusSuccess, windowLogPrefix+at.Add(-time.Hour).Format(time.RFC3339Nano)).Error)
	for i := range 2 {
		require.NoError(t, f.db.Exec("INSERT INTO episodes(podcast_id,title,guid,published_date) SELECT id,'单集'||id,?||id,? FROM podcasts", fmt.Sprintf("range-%d-", i), at.Add(-time.Duration(90-75*i)*time.Minute)).Error)
	}
	result, err := NewReportGenerator(f.db, nil).GenerateForJob(t.Context(), &job)
	require.NoError(t, err)
	require.Equal(t, total, result.MatchedCount)
	require.Len(t, result.StructuredEpisodes, total)
	for _, ep := range result.StructuredEpisodes {
		require.Equal(t, uint(total)+ep.PodcastID, ep.EpisodeID)
	}
}
