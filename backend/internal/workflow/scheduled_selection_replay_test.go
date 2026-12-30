package workflow

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/services"

	"github.com/stretchr/testify/require"
)

// The two committed items survived a failed source read. Edit the workflow
// from the first HTTP handler to prove the selection predates all responses.
func TestScheduledSelectionBeforeFirstRequest(t *testing.T) {
	for _, trigger := range []string{"cron", "cron-catchup"} {
		t.Run(trigger, func(t *testing.T) {
			db := newPatrolDB(t)
			require.NoError(t, db.AutoMigrate(&models.FeedGap{}, &models.ReportRevision{}))
			now := time.Now()
			wf := stoppedDaily(t, db, "健康", now)
			wf.RulesConfig = models.RulesConfig{TimeRange: 7, Keywords: "原期允许", ExcludeWords: "排除"}
			require.NoError(t, db.Model(&wf).Update("rules_config", wf.RulesConfig).Error)
			if trigger == "cron-catchup" {
				_, due, err := FreezeRecovery(db, wf.ID, now)
				require.NoError(t, err)
				require.True(t, due)
				pending, err := PendingRecovery(db, wf.ID)
				require.NoError(t, err)
				require.NotNil(t, pending)
				wf = *pending
			}
			var edit sync.Once
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveRobotsNotFoundWorkflow(w, r) {
					return
				}
				edit.Do(func() {
					var job models.Job
					if err := db.Where("workflow_id=?", wf.ID).First(&job).Error; err != nil || job.Selection == nil || len(job.Selection.Targets) != 3 {
						t.Errorf("missing pre-fetch evidence %v", err)
					}
					if err := db.Model(&models.Workflow{}).Where("id=?", wf.ID).Update("rules_config", models.RulesConfig{Keywords: "排除"}).Error; err != nil {
						t.Error(err)
					}
				})
				if r.URL.Path != "/ok" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/rss+xml")
				fmt.Fprint(w, batchRSS("正常来源", "outside"))
			}))
			t.Cleanup(server.Close)
			var wanted []uint
			for i, title := range []string{"大食话", "about热水频道", "正常节目"} {
				path := fmt.Sprintf("/%d", i)
				if i == 2 {
					path = "/ok"
				}
				p := models.Podcast{XYZID: fmt.Sprint(i + 1), Title: title, FeedURL: server.URL + path, IsSubscribed: true}
				require.NoError(t, db.Create(&p).Error)
				if i == 2 {
					continue
				}
				for _, label := range []string{"原期允许", "原期允许 排除"} {
					ep := models.Episode{PodcastID: p.ID, Title: label + title, GUID: label + title, PublishedDate: wf.NextRunAt.Add(-time.Hour)}
					require.NoError(t, db.Create(&ep).Error)
					if label == "原期允许" {
						wanted = append(wanted, ep.ID)
					}
				}
			}
			exec := newBatchExecutor(t, db, feed.NewCoordinator(feed.CoordinatorConfig{}))
			exec.UseInstantBatchClock()
			job, err := exec.Execute(t.Context(), &wf, trigger)
			require.NoError(t, err)
			require.Equal(t, models.JobStatusPartial, job.Status)
			require.Equal(t, 2, job.ErrorCount)
			var report models.Report
			require.NoError(t, db.Where("job_id=?", job.ID).First(&report).Error)
			require.ElementsMatch(t, wanted, structuredIDs(&report))
			require.Contains(t, report.Content, "待核实")
			var gaps []models.FeedGap
			require.NoError(t, db.Where("job_id=?", job.ID).Find(&gaps).Error)
			require.Len(t, gaps, 2)
			for _, g := range gaps {
				require.NotNil(t, g.Selection)
				require.Equal(t, "原期允许", g.Selection.Keywords)
				require.Equal(t, models.GapPending, g.State)
				// Replay the committed output of an ordinary recovery fetch.
				ep := models.Episode{PodcastID: g.PodcastID, Title: fmt.Sprintf("原期允许 已恢复%d", g.PodcastID), GUID: fmt.Sprint("verified-", g.PodcastID), PublishedDate: g.Until.Add(-time.Hour)}
				require.NoError(t, db.Create(&ep).Error)
				when := g.Until.Add(15 * time.Minute)
				g.RecoveredAt = &when
				require.NoError(t, EvaluateGap(db, &g, when))
				require.Equal(t, models.GapAwaitReport, g.State, g.Evidence)
				require.Equal(t, 1, g.Pending)
				require.NoError(t, db.Model(&g).Updates(map[string]any{"state": g.State, "pending": g.Pending, "recovered_at": when, "checked_at": when, "due_at": nil}).Error)
				wanted = append(wanted, ep.ID)
			}
			// The callback was lost. The scheduled worker must recover from
			// persistent evidence without refetching or using the edited rules.
			for range 2 {
				restarted := &Executor{db: db}
				require.NoError(t, restarted.reviseDueReports(t.Context()))
			}
			updated, err := services.NewHomepageReportService(db).GetPublishedReport(report.ID)
			require.NoError(t, err)
			require.NotNil(t, updated)
			require.Equal(t, report.ID, updated.ID)
			require.Equal(t, job.ID, updated.JobID)
			require.Equal(t, 3, updated.Coverage.Verified)
			require.Equal(t, 2, updated.Coverage.Added)
			require.Equal(t, 2, updated.Coverage.Version)
			require.Len(t, updated.Episodes, 4)
			for _, ep := range updated.Episodes {
				require.Contains(t, wanted, ep.EpisodeID)
				require.Contains(t, updated.Content, ep.EpisodeTitle)
			}
			var claims int64
			require.NoError(t, db.Model(&models.ReportEpisodeInclusion{}).Where("report_id=?", report.ID).Count(&claims).Error)
			require.EqualValues(t, 4, claims)
			require.NoError(t, db.Where("report_id=?", report.ID).Find(&gaps).Error)
			for _, g := range gaps {
				require.True(t, GapComplete(g), g.Evidence)
			}
		})
	}
}
