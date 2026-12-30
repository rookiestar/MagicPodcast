package workflow

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/services"
	syncsvc "magicpodcast/internal/sync"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// A single scheduled issue exercises the queue, the verified fallback, a
// failed second insert, an unavailable origin, and a restart before publication.
// All requests go to loopback. Inject only the verified-source receipt after
// re-reading the repaired RSS; public audio probes have a separate replay.
func TestScheduledDelivery28(t *testing.T) {
	for _, mode := range []string{"cron", "cron-catchup"} {
		t.Run(mode, func(t *testing.T) { replayScheduledDelivery(t, mode) })
	}
}

func replayScheduledDelivery(t *testing.T, mode string) {
	db := originTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.ReportRevision{}, &models.PodcastAlternativeFeed{}))
	wf := stoppedDaily(t, db, "28档原期恢复", time.Now())
	wf.RulesConfig = models.RulesConfig{TimeRange: 7}
	require.NoError(t, db.Model(&wf).Update("rules_config", wf.RulesConfig).Error)
	if mode == "cron-catchup" {
		_, due, err := FreezeRecovery(db, wf.ID, time.Now())
		require.NoError(t, err)
		require.True(t, due)
		reserved, err := PendingRecovery(db, wf.ID)
		require.NoError(t, err)
		require.NotNil(t, reserved)
		wf = *reserved
	}
	timestamp := wf.NextRunAt.Add(-time.Hour).UTC().Format(time.RFC1123Z)
	item := func(key string) string {
		return fmt.Sprintf("<item><title>单集 %s</title><guid>%s</guid><pubDate>%s</pubDate><description>内容</description></item>", key, key, timestamp)
	}
	slow := make(chan struct{})
	allow := make(chan struct{})
	ready := make(chan struct{}, 1)
	release := sync.OnceFunc(func() { close(allow) })
	var begin atomic.Bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFoundWorkflow(w, r) {
			return
		}
		path := r.URL.Path
		switch path {
		case "/refused":
			w.WriteHeader(http.StatusForbidden)
			return
		case "/offline":
			http.NotFound(w, r)
			return
		case "/mirror":
			select {
			case ready <- struct{}{}:
			default:
			}
		}
		if !strings.HasPrefix(r.Host, "localhost:") && begin.CompareAndSwap(false, true) {
			close(slow)
			select {
			case <-allow:
			case <-r.Context().Done():
				return
			}
		}
		title := "栏目" + path
		if path == "/mirror" {
			title = "工作流稳定节目"
		}
		xml := item(path)
		if path == "/partial" {
			xml += item("late-repair")
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprintf(w, `<rss version="2.0"><channel><title>%s</title>%s</channel></rss>`, title, xml)
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	defer release()
	other := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	index := createWorkflowAlternativeIndex(t, other+"/refused", other+"/mirror")
	var failed, offline, mirror uint
	var total []uint
	for i := range 28 {
		path := fmt.Sprintf("/podcast-%02d", i)
		show := models.Podcast{XYZID: fmt.Sprintf("mixed-%d", i), Title: "栏目" + path, FeedURL: server.URL + path, IsSubscribed: true}
		switch i {
		case 25:
			show.Title, show.FeedURL = "栏目/partial", server.URL+"/partial"
		case 26:
			show.Title, show.FeedURL = "栏目/offline", server.URL+"/offline"
		case 27:
			show.Title, show.FeedURL = "工作流稳定节目", other+"/refused"
			show.ITunesID, show.PodcastGUID, show.Author = "321", "workflow-guid-321", "作者"
		}
		require.NoError(t, db.Create(&show).Error)
		total = append(total, show.ID)
		switch i {
		case 25:
			failed = show.ID
		case 26:
			offline = show.ID
		case 27:
			mirror = show.ID
		}
	}
	require.NoError(t, db.Exec("CREATE TRIGGER interrupt_batch BEFORE INSERT ON episodes WHEN NEW.guid='late-repair' BEGIN SELECT RAISE(ABORT,'stop one write'); END").Error)
	policy := feed.NewCoordinator(feed.CoordinatorConfig{DomainPolicies: map[string]feed.DomainPolicy{feed.TargetDomain(server.URL): {MaxConcurrency: 1}}})
	svc, err := syncsvc.NewServiceWithFeedCoordinator(db, index, policy)
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.Close() })
	exec := NewExecutor(db, svc, nil, nil)
	exec.UseInstantBatchClock()
	exec.workerConcurrency = 5
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	var job *models.Job
	go func() {
		var runErr error
		job, runErr = exec.Execute(ctx, &wf, mode)
		done <- runErr
	}()
	select {
	case <-slow:
	case err := <-done:
		t.Fatalf("no slow request: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("no alternative: %v", err)
	case <-ctx.Done():
		t.Fatal("unrelated source blocked")
	}
	release()
	require.NoError(t, <-done)
	require.Equal(t, models.JobStatusPartial, job.Status)
	require.Equal(t, 28, job.PodcastsProcessed)
	require.Equal(t, 2, job.ErrorCount)
	var executions []models.JobExecution
	require.NoError(t, db.Where("job_id=?", job.ID).Find(&executions).Error)
	require.Len(t, executions, 28)
	var seen []uint
	for _, x := range executions {
		require.NotNil(t, x.PodcastID)
		seen = append(seen, *x.PodcastID)
		require.NotEqual(t, "cancelled", x.FeedErrorCategory)
		switch *x.PodcastID {
		case failed:
			require.Equal(t, models.ExecutionStatusFailed, x.Status)
			require.Equal(t, 1, x.EpisodesCreated)
			require.Equal(t, "none", x.FeedErrorCategory)
			require.Contains(t, x.ErrorMessage, "保存未完成")
		case offline:
			require.Equal(t, models.ExecutionStatusFailed, x.Status)
			require.Zero(t, x.EpisodesCreated)
		default:
			require.Equal(t, models.ExecutionStatusSuccess, x.Status)
			if *x.PodcastID == mirror {
				require.Equal(t, "alternative", x.FeedSourceType)
			}
		}
	}
	require.ElementsMatch(t, total, seen)
	var attempts []models.JobFeedAttempt
	require.NoError(t, db.Where("job_id=?", job.ID).Find(&attempts).Error)
	contacted := make(map[uint]bool)
	for _, a := range attempts {
		require.NotNil(t, a.PodcastID)
		require.NotEqual(t, "cancelled", a.ErrorCategory)
		if a.HTTPStatus != nil {
			contacted[*a.PodcastID] = true
		}
	}
	require.Len(t, contacted, len(total))
	require.NotZero(t, job.ID)
	var report models.Report
	require.NoError(t, db.Where("job_id=?", job.ID).First(&report).Error)
	var unreported int64
	require.NoError(t, db.Model(&models.JobExecution{}).Where("job_id=? AND status NOT IN ?", job.ID, []models.ExecutionStatus{models.ExecutionStatusSuccess, models.ExecutionStatusFailed}).Count(&unreported).Error)
	require.Zero(t, unreported)
	read := func(tx *gorm.DB, n, covered, version int) {
		t.Helper()
		page, err := services.NewHomepageReportService(tx).GetPublishedReport(report.ID)
		require.NoError(t, err)
		require.NotNil(t, page)
		require.Equal(t, report.GeneratedAt.UTC(), page.GeneratedAt.UTC())
		require.NotNil(t, page.Coverage)
		require.Equal(t, job.ID, page.JobID)
		require.Len(t, page.Episodes, n)
		require.Equal(t, 28, page.Coverage.Total)
		require.Equal(t, covered, page.Coverage.Verified)
		require.Equal(t, version, page.Coverage.Version)
		var ids, claims []uint
		for _, ep := range page.Episodes {
			require.Contains(t, page.Content, ep.EpisodeTitle)
			ids = append(ids, ep.EpisodeID)
		}
		require.NoError(t, tx.Model(&models.ReportEpisodeInclusion{}).Where("workflow_id=?", wf.ID).Pluck("episode_id", &claims).Error)
		require.ElementsMatch(t, ids, claims)
		var committed []uint
		require.NoError(t, tx.Model(&models.Episode{}).Where("podcast_id IN ?", total).Pluck("id", &committed).Error)
		var outstanding int
		for _, episodeID := range committed {
			if !slices.Contains(claims, episodeID) {
				outstanding++
			}
		}
		require.Equal(t, len(committed), n+outstanding)
		require.LessOrEqual(t, outstanding, 1)
		var gaps []models.FeedGap
		require.NoError(t, tx.Where("job_id=?", job.ID).Find(&gaps).Error)
		require.Len(t, gaps, 2)
		require.ElementsMatch(t, []uint{failed, offline}, []uint{gaps[0].PodcastID, gaps[1].PodcastID})
		for _, g := range gaps {
			require.Equal(t, report.ID, g.ReportID)
			require.Equal(t, g.PodcastID == failed && version == 2, GapComplete(g), g.Evidence)
			if g.PodcastID == offline {
				require.NotNil(t, g.DueAt)
				require.NotEmpty(t, g.Evidence)
				require.NotEmpty(t, g.Identity)
			} else {
				if version == 1 && g.RecoveredAt == nil {
					require.NotNil(t, g.DueAt)
				} else {
					require.Equal(t, outstanding, g.Pending)
				}
			}
		}
	}
	// Check the original incident itself; a later successful attempt must
	// not be sufficient for archival, and rollback must reopen the same key.
	checkFinding := func(tx *gorm.DB, podcast uint, expected string) {
		t.Helper()
		var finding models.WorkflowPatrolFinding
		key := fmt.Sprintf("podcast:%d/job:%d", podcast, job.ID)
		require.NoError(t, tx.Where("workflow_id=? AND object_key=? AND kind=?", wf.ID, key, models.PatrolKindFeedFailed).First(&finding).Error)
		require.Equal(t, expected, finding.Status, finding.LastAction)
	}
	runPatrol := func(tx *gorm.DB, expected string) {
		t.Helper()
		_, err := RunDailyPatrol(t.Context(), tx, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		checkFinding(tx, offline, models.PatrolStatusOpen)
		checkFinding(tx, failed, expected)
	}
	read(db, 27, 26, 1)
	runPatrol(db, models.PatrolStatusOpen)
	require.NoError(t, db.Exec("DROP TRIGGER interrupt_batch").Error)
	// An ordinary read, including the committed first item, repairs the
	// previously interrupted write. Replay it before any revision is visible.
	for _, expected := range []int{1, 0} {
		result, err := svc.SyncPodcastEpisodesWithContext(t.Context(), failed, &silentReporter{}, syncsvc.EpisodeSyncConfig{Mode: syncsvc.SyncModeFull})
		require.NoError(t, err)
		require.Equal(t, expected, result.Created)
	}
	var g models.FeedGap
	require.NoError(t, db.Where("job_id=? AND podcast_id=?", job.ID, failed).First(&g).Error)
	when := g.Until.Add(15 * time.Minute)
	g.RecoveredAt = &when
	require.NoError(t, EvaluateGap(db, &g, when))
	require.Equal(t, 1, g.Pending, g.Evidence)
	require.Equal(t, models.GapAwaitReport, g.State)
	require.NoError(t, db.Model(&g).Updates(map[string]any{"state": g.State, "pending": g.Pending, "recovered_at": when, "checked_at": when, "due_at": nil}).Error)
	read(db, 27, 26, 1)
	file := filepath.Join(t.TempDir(), "reopened.db")
	require.NoError(t, db.Exec("VACUUM INTO ?", file).Error)
	fresh, err := gorm.Open(sqlite.Open(file), &gorm.Config{})
	require.NoError(t, err)
	conn, err := fresh.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	restarted := NewExecutor(fresh, nil, nil, nil)
	generate := NewReportGenerator(fresh, nil)
	t.Setenv("MAGICPODCAST_PAUSE_REPORT_REVISIONS", "1")
	_, err = generate.PublishRevision(t.Context(), report.ID)
	require.NoError(t, err)
	read(fresh, 27, 26, 1)
	t.Setenv("MAGICPODCAST_PAUSE_REPORT_REVISIONS", "")
	// Let the other period select first, then publish the original while
	// it is away producing a summary. The manual preview must stay independent.
	var target models.Podcast
	require.NoError(t, fresh.First(&target, failed).Error)
	var late models.Episode
	require.NoError(t, fresh.Where("podcast_id=? AND guid=?", failed, "late-repair").First(&late).Error)
	wf.RulesConfig.LLMEnabled = true
	require.NoError(t, fresh.Model(&wf).Update("rules_config", wf.RulesConfig).Error)
	fixture := lateArrivalFixture{db: fresh, workflow: wf, podcast: target}
	cutoff := time.Now().UTC().Add(time.Hour)
	next := fixture.createOfficialRound(t, "cron", cutoff)
	manual := fixture.createOfficialRound(t, "manual", cutoff)
	require.NoError(t, freezeSelection(fresh, &next, &wf, []models.Podcast{target}))
	require.NoError(t, fresh.Model(&next).Update("status", models.JobStatusFinalizing).Error)
	provider := &interruptSummary{interrupt: func() {
		require.Contains(t, structuredIDs(fixture.generate(t, &manual)), late.ID)
		require.NoError(t, restarted.reviseDueReports(t.Context()))
		read(fresh, 28, 27, 2)
	}}
	later, err := NewReportGenerator(fresh, provider).generateForJob(t.Context(), &next, nil, models.JobStatusCompleted)
	require.NoError(t, err)
	require.Equal(t, 1, provider.calls)
	require.NotContains(t, structuredIDs(later), late.ID)
	require.NoError(t, restarted.reviseDueReports(t.Context()))
	read(fresh, 28, 27, 2)
	runPatrol(fresh, models.PatrolStatusArchived)
	var history models.Job
	require.NoError(t, fresh.First(&history, job.ID).Error)
	require.Equal(t, 2, history.ErrorCount)
	require.Equal(t, 28, history.EpisodesMatched)
	require.NoError(t, RollbackReportRevision(fresh, report.ID, 2))
	require.NoError(t, restarted.reviseDueReports(t.Context()))
	read(fresh, 27, 26, 3)
	checkFinding(fresh, failed, models.PatrolStatusOpen)
	checkFinding(fresh, offline, models.PatrolStatusOpen)
	t.Log("28 targets, 28 contacted, verified alternate=1, storage interruption=1, unavailable=1, reports v1=27 v2=28 v3=27; persistent tracking after rollback=2")
}
