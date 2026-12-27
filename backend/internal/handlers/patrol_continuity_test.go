package handlers

import (
	"context"
	"fmt"
	"magicpodcast/internal/config"
	"magicpodcast/internal/testconfig"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"magicpodcast/internal/database"
	"magicpodcast/internal/models"
	"magicpodcast/internal/services"
	"magicpodcast/internal/workflow"
)

// TestPatrolContinuityFixture 只由隔离演练启动。实例各自新建临时库，没有生产入口。
var overlapCheck func(context.Context, *gorm.DB, <-chan struct{}) error

func TestPatrolContinuityFixture(t *testing.T) {
	release := os.Getenv("PATROL_FIXTURE_RELEASE")
	if release == "" {
		t.Skip("run the isolated patrol rehearsal")
	}
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	dir := filepath.Join(root, "work", "fixture-instance")
	require.NoError(t, os.MkdirAll(dir, 0700))
	path := filepath.Join(dir, "basic-v1.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.ApplyMigrations(db))
	database.SetTestDB(db)
	defer database.ResetDB()
	testconfig.Set(t, &config.Config{Database: config.DatabaseConfig{Path: path}})
	t.Setenv("MAGICPODCAST_SERVER_MODE", "debug")
	t.Setenv("MAGICPODCAST_DATA_PROFILE", "fixture")
	t.Setenv("MAGICPODCAST_DATA_PROFILE_HOME", root)
	t.Setenv("MAGICPODCAST_DATA_PROFILE_INSTANCE_ID", "fixture-instance")
	t.Setenv("MAGICPODCAST_FIXTURE_VERSION", "basic-v1")
	t.Setenv("MAGICPODCAST_RELEASE_ID", release)
	t.Setenv("MAGICPODCAST_FRONTEND_BUILD_ID", "build-"+release)
	t.Setenv("MAGICPODCAST_BACKGROUND_ACTIVATION", os.Getenv("PATROL_FIXTURE_MARKER"))
	// Both listeners exercise the candidate. The legacy branch isolates the
	// long lock. Real version comparisons run in patrol-upgrade-rehearsal.sh.
	days, errDays := strconv.Atoi("0" + os.Getenv("PATROL_OUTAGE_DAYS"))
	require.NoError(t, errDays)
	require.Contains(t, []int{0, 30, 90}, days)
	anchor := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	check := anchor.AddDate(0, 0, -days)
	saved := fmt.Sprintf(`{"LastCheck":%q,"LastSuccess":%q,"Day":%q}`, check.Format(time.RFC3339), check.Format(time.RFC3339), check.Local().Format(time.DateOnly))
	if days > 0 {
		require.NoError(t, db.Create(&models.SyncConfig{ConfigKey: "workflow.patrol.daily.v1", ConfigValue: saved}).Error)
	}
	for i := 1; i <= 11; i++ {
		wf := models.Workflow{Name: fmt.Sprintf("日报%d", i), Schedule: "0 15 6 * * *", ScopeType: models.ScopeTypeAllSubscribed, RulesConfig: models.RulesConfig{TimeRange: 1}}
		require.NoError(t, db.Create(&wf).Error)
		if days > 0 && i == 11 {
			require.NoError(t, db.Model(&wf).Updates(map[string]any{"created_at": check.Add(-time.Hour), "schedule": fmt.Sprintf("0 %d * * * *", anchor.Minute()), "is_enabled": true}).Error)
		}
		job := models.Job{WorkflowID: wf.ID, Status: models.JobStatusCompleted, TriggeredBy: "cron"}
		require.NoError(t, db.Create(&job).Error)
		if i == 11 {
			continue
		}
		podcast := models.Podcast{Title: fmt.Sprint(i), FeedURL: fmt.Sprintf("https://example.invalid/%d", i), XYZID: fmt.Sprint(i)}
		require.NoError(t, db.Create(&podcast).Error)
		require.NoError(t, db.Create(&models.JobExecution{JobID: job.ID, PodcastID: &podcast.ID, Status: models.ExecutionStatusSuccess}).Error)
		now := time.Now().UTC()
		require.NoError(t, db.Create(&models.Report{JobID: job.ID, GeneratedAt: now, TimeRangeStart: now.Add(-24 * time.Hour), TimeRangeEnd: now}).Error)
	}
	require.NoError(t, db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<78000)
 INSERT INTO episodes (podcast_id,title,guid,published_date,created_at) SELECT CASE WHEN n<=38 THEN 1+n%10 ELSE 11 END,'sample','fixture-'||n,CASE WHEN n<=38 THEN datetime('now','-36 hours') ELSE '2020-01-01' END,datetime('now') FROM seq`).Error)
	app := gin.New()
	h := NewDiscoveryHandler(services.NewDiscoveryService(db), services.NewTriageService(db), services.NewHomepageReportServiceWithLocation(db, time.Local))
	app.GET("/ready", NewHealthHandler().Ready)
	app.GET("/api/v1/consumption/summary", h.GetQueueSummary)
	app.GET("/api/v1/discovery/reports", h.ListHomepageReports)
	app.GET("/api/v1/discovery/candidates", h.ListCandidates)
	app.POST("/api/v1/workflows/patrol/run", NewWorkflowHandler(nil, nil, nil).RunPatrolNow)
	app.GET("/__magicpodcast/releases/:release/_next/static/page.js", func(c *gin.Context) { c.String(200, c.Param("release")) })
	app.GET("/discovery", func(c *gin.Context) {
		for _, path := range []string{"/api/v1/discovery/reports?view=initial", "/api/v1/discovery/candidates?limit=5&view=summary"} {
			res := httptest.NewRecorder()
			app.ServeHTTP(res, httptest.NewRequest("GET", path, nil))
			if res.Code != 200 {
				c.Status(503)
				return
			}
		}
		c.Data(200, "text/html", []byte(fmt.Sprintf(`<main>发现</main><script src="/__magicpodcast/releases/%s/_next/static/page.js"></script>`, release)))
	})
	// 提升未来业务日窗口内的同时间戳任务数，定时入口也经过报告证据核对。
	for i := 1; i <= 70; i++ {
		job := models.Job{WorkflowID: 11, Status: models.JobStatusCompleted, TriggeredBy: "manual"}
		require.NoError(t, db.Create(&job).Error)
		require.NoError(t, db.Model(&job).UpdateColumn("created_at", time.Now().UTC().Add(2*time.Hour).Truncate(time.Hour)).Error)
	}
	type pausePoint struct{ started, resume chan struct{} }
	var gate atomic.Pointer[pausePoint]
	var entered atomic.Bool
	var runs atomic.Int32
	var overlaps atomic.Int32
	var active chan error
	var blocked atomic.Int64
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("fixture:compute", func(tx *gorm.DB) {
		if tx.Statement.Table != "reports" || !tx.Statement.Distinct {
			return
		}
		if ch := gate.Swap(nil); ch != nil {
			entered.Store(true)
			close(ch.started)
			start := time.Now()
			select {
			case <-ch.resume:
			case <-t.Context().Done():
			}
			blocked.Store(int64(time.Since(start)))
			entered.Store(false)
		}
	}))
	var resume chan struct{}
	var complete chan error
	var controls sync.Mutex
	app.POST("/start/:mode", func(c *gin.Context) {
		controls.Lock()
		defer controls.Unlock()
		mode := c.Param("mode")
		if resume != nil {
			c.Status(409)
			return
		}

		resume = make(chan struct{})
		complete = make(chan error, 1)
		point := &pausePoint{started: make(chan struct{}), resume: resume}
		gate.Store(point)
		go func() {
			var err error
			switch mode {
			case "legacy":
				// 旧版整轮事务对照，在相同的报告证据读取点暂停。
				started := time.Now()
				err = db.Transaction(func(tx *gorm.DB) error {
					var ids []uint
					return tx.Model(&models.Report{}).Distinct("job_id").Pluck("job_id", &ids).Error
				})
				fmt.Printf("patrol run=legacy transaction_held=%s\n", time.Since(started))
				// 解除对照事务后按相同证据走完整核对，供异常与恢复登记比对。
				if err == nil {
					_, err = workflow.RunDailyPatrol(t.Context(), db, time.Now())
				}
			case "manual":
				res := httptest.NewRecorder()
				app.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/v1/workflows/patrol/run", nil))
				if res.Code != 200 {
					err = fmt.Errorf("manual %d", res.Code)
				}
			default:
				now := time.Now()
				if mode == "tomorrow" {
					now = now.AddDate(0, 0, 1).Truncate(time.Minute)
				}
				var summary workflow.PatrolRunSummary
				summary, err = workflow.RunScheduledPatrol(context.Background(), db, now)
				if err == nil && summary.CheckedAt.IsZero() {
					complete <- nil
					return
				}
			}
			if err == nil && mode != "legacy" {
				runs.Add(1)
			}
			complete <- err
		}()
		select {
		case err := <-complete:
			resume = nil
			gate.Store(nil)
			if err != nil {
				c.String(500, "%v", err)
				return
			}
			c.String(200, "skipped")
		case <-time.After(5 * time.Second):
			c.Status(504)
		case <-point.started:
			if mode != "legacy" && overlapCheck != nil {
				active = make(chan error, 1)
				go func() { active <- overlapCheck(t.Context(), db, point.resume) }()
			}
			c.String(200, "paused")
		}
	})
	app.POST("/resume", func(c *gin.Context) {
		controls.Lock()
		defer controls.Unlock()
		if !entered.Load() {
			c.Status(409)
			return
		}
		close(resume)
		if active != nil {
			if err := <-active; err != nil {
				c.String(500, "%v", err)
				return
			}
			overlaps.Add(1)
			active = nil
		}
		defer func() { resume = nil }()
		if err := <-complete; err != nil {
			c.String(500, "%v", err)
			return
		}
		var findings []models.WorkflowPatrolFinding
		if err := db.Find(&findings).Error; err != nil {
			c.Status(500)
			return
		}
		var recoveries int64
		if err := db.Model(&models.PodcastFeedReview{}).Where("recovery_from IS NOT NULL").Count(&recoveries).Error; err != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"overlaps": overlaps.Load(), "runs": runs.Load(), "pause_ms": blocked.Load() / int64(time.Millisecond), "pending": entered.Load(), "findings": len(findings), "recoveries": recoveries})
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	fmt.Printf("FIXTURE %s\n", listener.Addr().String())
	require.NoError(t, http.Serve(listener, app))
}
