package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"sort"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// 同一快照交替对照 SQLite 软删除默认计划和按成功节目缩小的计划。
func TestPatrolSelectionScale(t *testing.T) {
	if testing.Short() {
		t.Skip("scale fixture")
	}
	f := newLateArrivalFixture(t)
	db := f.db
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	cutoff := time.Date(2026, 12, 26, 7, 0, 0, 0, time.UTC)
	for group := 0; group < 10; group++ {
		count := 4
		if group >= 8 {
			count = 3
		}
		for j := 0; j < count; j++ {
			ep := f.createEpisode(t, fmt.Sprintf("late-%d-%d", group, j), "synthetic", cutoff.Add(-time.Hour), cutoff)
			require.NoError(t, db.Model(&ep).UpdateColumn("podcast_id", group+1).Error)
		}
	}
	// 大量无关历史分布在其余节目，含一个历史特别长的节目。
	require.NoError(t, db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<77962)
 INSERT INTO episodes (podcast_id,title,guid,published_date) SELECT CASE WHEN n%2=1 THEN 11 ELSE 12+n%160 END,'sample','synthetic-'||n,'2020-01-01' FROM seq`).Error)
	require.NoError(t, db.Exec("CREATE INDEX IF NOT EXISTS idx_episodes_podcast_id ON episodes(podcast_id)").Error)
	rg := NewReportGenerator(db, nil)
	for i := 0; i < 2; i++ {
		var before time.Duration
		previous := make([]LateArrivalDecision, 0, 38)
		for _, optimized := range []bool{false, true} {
			start := time.Now()
			ids := []uint{}
			for k := 1; k <= 10; k++ {
				podcastIDs := []uint{uint(k), uint(200 + k)}
				var candidates []models.Episode
				var err error
				if optimized {
					candidates, err = rg.lateArrivalCandidates(podcastIDs, cutoff.AddDate(0, 0, -3), cutoff)
				} else {
					err = db.Where("collection_only=0 AND COALESCE(history_import,0)=0 AND podcast_id IN ?", podcastIDs).
						Where(workflowEpisodeTime+" >= julianday(?) AND "+workflowEpisodeTime+" < julianday(?)", cutoff.AddDate(0, 0, -3), cutoff).Find(&candidates).Error
				}
				require.NoError(t, err)
				decisions, err := rg.DecideLateArrivals(&f.workflow, candidates)
				require.NoError(t, err)
				if optimized {
					require.GreaterOrEqual(t, len(previous), len(decisions))
					require.Equal(t, previous[:len(decisions)], decisions)
					previous = previous[len(decisions):]
				} else {
					previous = append(previous, decisions...)
				}
				for _, ep := range candidates {
					ids = append(ids, ep.ID)
				}
			}
			elapsed := time.Since(start)
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			require.Len(t, ids, 38)
			for j, v := range ids {
				require.Equal(t, uint(j+1), v)
			}
			var plan []struct{ Detail string }
			deleted := "deleted_at"
			if optimized {
				deleted = "+deleted_at"
			}
			require.NoError(t, db.Raw("EXPLAIN QUERY PLAN SELECT id FROM episodes WHERE "+deleted+" IS NULL AND collection_only=0 AND COALESCE(history_import,0)=0 AND podcast_id IN (1,201) AND "+workflowEpisodeTime+">=julianday(?)", cutoff).Scan(&plan).Error)
			t.Logf("pass=%d optimized=%t plan=%v duration=%s candidates=%v", i, optimized, plan, elapsed, ids)
			if optimized {
				require.Contains(t, fmt.Sprint(plan), "podcast_id")
				require.Less(t, elapsed, before)
			} else {
				before = elapsed
			}
		}
	}
}

func TestPatrolPersistedCalendar(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "日报", true)
	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)
	now := patrolNow
	run := func(at time.Time, automatic bool) bool {
		r, err := runPatrol(t.Context(), db, at, automatic)
		require.NoError(t, err)
		return !r.CheckedAt.IsZero()
	}
	require.True(t, run(now, true))
	require.False(t, run(now.Add(time.Hour), true))
	require.True(t, run(now.Add(2*time.Hour), false))
	require.False(t, run(now.Add(3*time.Hour), true))
	require.True(t, run(now.AddDate(0, 0, 5), true))
	require.False(t, run(now.AddDate(0, 0, 5), true))
	require.NotZero(t, wf.ID)
	state, err := readPatrolState(db)
	require.NoError(t, err)
	require.Equal(t, patrolDay(now.AddDate(0, 0, 5)), state.Day)
	require.True(t, state.Pending.IsZero())
}

func TestPatrolRetryAndConcurrentReport(t *testing.T) {
	db := newPatrolDB(t)
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	wf := patrolWorkflow(t, db, "日报", false)
	var jobs []models.Job
	for j := 0; j < 70; j++ {
		jobs = append(jobs, patrolJob(t, db, wf.ID, "manual", patrolNow.Add(-time.Hour), models.JobStatusCompleted, time.Minute))
	}
	var hits int
	errFault := errors.New("test stop after committed page")
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("patrol:fail", func(tx *gorm.DB) {
		if tx.Statement.Table == "workflow_patrol_findings" {
			hits++
			if hits == 10 {
				tx.AddError(errFault)
			}
		}
	}))
	_, err := RunDailyPatrol(t.Context(), db, patrolNow)
	require.ErrorIs(t, err, errFault)
	var n int64
	require.NoError(t, db.Model(&models.WorkflowPatrolFinding{}).Count(&n).Error)
	require.EqualValues(t, 8, n)
	state, err := readPatrolState(db)
	require.NoError(t, err)
	require.Empty(t, state.Day)
	require.False(t, state.Pending.IsZero())
	skipped, err := RunScheduledPatrol(t.Context(), db, patrolNow.Add(time.Second))
	require.NoError(t, err)
	require.True(t, skipped.CheckedAt.IsZero())
	require.NoError(t, db.Create(&models.Report{JobID: jobs[20].ID, GeneratedAt: patrolNow.Add(time.Second)}).Error)
	retry, err := RunDailyPatrol(t.Context(), db, patrolNow.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, retry.CheckedAt.Equal(patrolNow))
	var all []models.WorkflowPatrolFinding
	require.NoError(t, db.Find(&all).Error)
	require.Len(t, all, 69)
	for _, f := range all {
		require.Equal(t, 1, f.Occurrences)
	}
}

func TestPatrolYieldsDuringCompute(t *testing.T) {
	db := newPatrolDB(t)
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	wf := patrolWorkflow(t, db, "日报", false)
	job := patrolJob(t, db, wf.ID, "manual", patrolNow.Add(-time.Hour), models.JobStatusCompleted, time.Minute)
	paused := make(chan struct{})
	resume := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("patrol:pause", func(tx *gorm.DB) {
		if tx.Statement.Table == "reports" && tx.Statement.Distinct {
			select {
			case <-paused:
				return
			default:
				close(paused)
			}
			select {
			case <-resume:
			case <-ctx.Done():
			}
		}
	}))
	done := make(chan error, 1)
	go func() { _, err := RunDailyPatrol(ctx, db, patrolNow); done <- err }()
	select {
	case <-paused:
	case err := <-done:
		t.Fatalf("unexpected result %v", err)
	case <-time.After(time.Second * 3):
		t.Fatal("patrol never reached compute")
	}
	_, err := RunDailyPatrol(t.Context(), db, patrolNow)
	require.ErrorIs(t, err, ErrPatrolBusy)
	read, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	require.NoError(t, db.WithContext(read).Create(&models.Report{JobID: job.ID, GeneratedAt: patrolNow.Add(time.Minute)}).Error)
	close(resume)
	require.NoError(t, <-done)
	require.Empty(t, findingKinds(t, db))

}

func TestPatrolLocalDayAcrossDSTAndHandoff(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	old := time.Local
	time.Local = zone
	defer func() { time.Local = old }()
	db := newPatrolDB(t)
	for _, tc := range []struct {
		day   time.Time
		hours int
	}{
		{time.Date(2026, 3, 8, 0, 0, 0, 0, zone), 23},
		{time.Date(2026, 11, 1, 0, 0, 0, 0, zone), 25},
	} {
		result, err := RunScheduledPatrol(t.Context(), db, tc.day.UTC())
		require.NoError(t, err)
		require.NotZero(t, result.CheckedAt)
		require.Equal(t, time.Duration(tc.hours)*time.Hour, NextPatrolCheck(db, tc.day))
		before := tc.day.AddDate(0, 0, 1).Add(-time.Second)
		require.NoError(t, (patrolState{Pending: before.UTC()}).save(db))
		run, err := RunScheduledPatrol(t.Context(), db, before)
		require.NoError(t, err)
		require.True(t, run.CheckedAt.Equal(before))
		next, err := RunScheduledPatrol(t.Context(), db, before.Add(time.Second))
		require.NoError(t, err)
		require.NotZero(t, next.CheckedAt)
		state, err := readPatrolState(db)
		require.NoError(t, err)
		require.True(t, state.LastSuccess.Location() == time.UTC)
	}
}

func TestPatrolLostLeaseAndFailure(t *testing.T) {
	// 取消 SQLite 事务时 database/sql 可丢弃底层连接。文件库能演练真实的
	// 重开连接和断点恢复，避免内存库随最后一条连接关闭而消失。
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "handoff.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.SyncConfig{}, &models.Workflow{}, &models.Job{}, &models.Report{}, &models.WorkflowPatrolFinding{}))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	patrolWorkflow(t, db, "日报", true)
	ctx, cancel := context.WithCancel(t.Context())
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("fixture:loss", func(tx *gorm.DB) {
		if tx.Statement.Table == "workflow_patrol_findings" {
			cancel()
		}
	}))
	_, err = RunScheduledPatrol(ctx, db, patrolNow)
	require.Error(t, err)
	s, err := readPatrolState(db)
	require.NoError(t, err)
	require.Empty(t, s.Day)
	require.True(t, s.LastSuccess.IsZero())
	require.True(t, s.Pending.Equal(patrolNow))
	require.Empty(t, findingKinds(t, db))
	result, err := RunScheduledPatrol(t.Context(), db, patrolNow.Add(time.Second))
	require.NoError(t, err)
	require.True(t, result.CheckedAt.Equal(patrolNow))
	require.Len(t, findingKinds(t, db), 1)
}

func TestPatrolNewEvidenceInvalidatesPlan(t *testing.T) {
	db := newPatrolDB(t)
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	wf := patrolWorkflow(t, db, "已补齐报告", false)
	job := patrolJob(t, db, wf.ID, "manual", patrolNow.Add(-time.Hour), models.JobStatusCompleted, time.Minute)
	var changed bool
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("patrol:change", func(tx *gorm.DB) {
		if !changed && tx.Statement.Table == "reports" && tx.Statement.Distinct {
			changed = true
			tx.AddError(db.Create(&models.Report{JobID: job.ID, GeneratedAt: patrolNow.Add(time.Minute)}).Error)
		}
	}))
	_, err := RunDailyPatrol(t.Context(), db, patrolNow)
	require.NoError(t, err)
	require.True(t, changed)
	require.Empty(t, findingKinds(t, db))
}

func TestPatrolVerifiedRecoverySharesAtomicWrite(t *testing.T) {
	db := newPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastFeedReview{}))
	wf := patrolWorkflow(t, db, "恢复窗口", false)
	from, until := patrolNow.Add(-24*time.Hour), patrolNow.Add(-time.Hour)
	job := patrolJob(t, db, wf.ID, "cron", until, models.JobStatusPartial, time.Minute)
	require.NoError(t, db.Create(&models.Report{JobID: job.ID, GeneratedAt: until, TimeRangeStart: from, TimeRangeEnd: until}).Error)
	podcast := models.Podcast{Title: "合成样本", FeedURL: "https://feed.xyzfm.space/fixture", XYZID: "629bf20356b3d7e17a71cfa1", IsSubscribed: true}
	require.NoError(t, db.Create(&podcast).Error)
	require.NoError(t, db.Create(&models.PodcastFeedReview{PodcastID: podcast.ID, PublicSuccessAt: &until}).Error)
	exec := models.JobExecution{JobID: job.ID, PodcastID: &podcast.ID, PodcastFeedURL: podcast.FeedURL, Status: models.ExecutionStatusFailed}
	require.NoError(t, db.Create(&exec).Error)
	injected := errors.New("abort finding insert")
	var fired bool
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("patrol:atomic", func(tx *gorm.DB) {
		if f, ok := tx.Statement.Dest.(*models.WorkflowPatrolFinding); ok && f.Kind == models.PatrolKindFeedFailed && !fired {
			fired = true
			tx.AddError(injected)
		}
	}))
	_, err := RunDailyPatrol(t.Context(), db, patrolNow)
	require.ErrorIs(t, err, injected)
	read := func() models.PodcastFeedReview {
		var row models.PodcastFeedReview
		require.NoError(t, db.First(&row, podcast.ID).Error)
		return row
	}
	require.Nil(t, read().RecoveryFrom)
	_, err = RunDailyPatrol(t.Context(), db, patrolNow.Add(time.Minute))
	require.NoError(t, err)
	review := read()
	require.NotNil(t, review.RecoveryFrom)
	require.True(t, review.RecoveryFrom.Equal(from))
	require.True(t, review.RecoveryUntil.Equal(until))
	require.NoError(t, db.Model(&review).Update("recovery_attempts", 3).Error)
	_, err = RunDailyPatrol(t.Context(), db, patrolNow.Add(2*time.Minute))
	require.NoError(t, err)
	after := read()
	require.Equal(t, 3, after.RecoveryAttempts)
	require.True(t, review.RecoveryNext.Equal(*after.RecoveryNext))
	require.NoError(t, db.Create(&models.JobExecution{JobID: job.ID, PodcastID: &podcast.ID, Status: models.ExecutionStatusSuccess}).Error)
	_, err = RunDailyPatrol(t.Context(), db, patrolNow.Add(3*time.Minute))
	require.NoError(t, err)
	var flag models.WorkflowPatrolFinding
	require.NoError(t, db.Where("kind=?", models.PatrolKindFeedFailed).First(&flag).Error)
	require.Equal(t, models.PatrolStatusArchived, flag.Status)
}

func TestPatrolLeaseWithdrawalBeforeWrite(t *testing.T) {
	db := newPatrolDB(t)
	patrolWorkflow(t, db, "合法交接", true)
	path := filepath.Join(t.TempDir(), "permit")
	t.Setenv("MAGICPODCAST_BACKGROUND_ACTIVATION", path)
	owner := []byte(fmt.Sprint(os.Getpid()))
	require.NoError(t, os.WriteFile(path+".owner", owner, 0600))
	require.NoError(t, os.WriteFile(path+".stable", owner, 0600))
	var lost bool
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("fixture:lose_lease", func(tx *gorm.DB) {
		if !lost && tx.Statement.Table == "workflow_patrol_findings" {
			lost = true
			tx.AddError(os.WriteFile(path+".owner", []byte("retired"), 0600))
		}
	}))
	_, err := RunScheduledPatrol(t.Context(), db, patrolNow)
	require.True(t, lost)
	require.ErrorIs(t, err, context.Canceled)
	state, err := readPatrolState(db)
	require.NoError(t, err)
	require.Empty(t, state.Day)
	require.Empty(t, findingKinds(t, db))
	require.NoError(t, os.WriteFile(path+".owner", owner, 0600))
	summary, err := RunScheduledPatrol(t.Context(), db, patrolNow.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, summary.CheckedAt.Equal(patrolNow))
	require.Len(t, findingKinds(t, db), 1)
}

func TestPatrolDailyMarkerSurvivesDatabaseReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old-profile.db")
	connect := func() *gorm.DB {
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(1)
		t.Cleanup(func() { require.NoError(t, pool.Close()) })
		return db
	}
	db := connect()
	require.NoError(t, db.AutoMigrate(&models.SyncConfig{}, &models.Workflow{}, &models.Job{}, &models.Report{}, &models.WorkflowPatrolFinding{}))
	previous := models.SyncConfig{ConfigKey: "existing-watermark", ConfigValue: "keep"}
	require.NoError(t, db.Create(&previous).Error)
	patrolWorkflow(t, db, "测试", true)
	_, err := RunDailyPatrol(t.Context(), db, patrolNow)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	next := connect()
	r, err := RunScheduledPatrol(t.Context(), next, patrolNow.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, r.CheckedAt.IsZero())
	var cfg models.SyncConfig
	require.NoError(t, next.First(&cfg, previous.ID).Error)
	require.Equal(t, "keep", cfg.ConfigValue)
	require.Len(t, findingKinds(t, next), 1)
}

func TestPatrolMeasuredWaitAndHold(t *testing.T) {
	db := newPatrolDB(t)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	conn, err := pool.Conn(t.Context())
	require.NoError(t, err)
	start := make(chan struct{})
	done := make(chan error, 1)
	run := patrolRun{check: patrolNow}
	go func() {
		close(start)
		done <- run.batch(db, func(conn *gorm.DB) error {
			// 仅本测试模拟慢 SQL 持有时间。
			time.Sleep(30 * time.Millisecond)
			return conn.Exec("SELECT 1").Error
		})
	}()
	<-start
	require.Eventually(t, func() bool { return pool.Stats().WaitCount > 0 }, 2*time.Second, time.Millisecond)
	time.Sleep(10 * time.Millisecond)
	require.NoError(t, conn.Close())
	require.NoError(t, <-done)
	require.GreaterOrEqual(t, run.longest, 30*time.Millisecond)
	require.GreaterOrEqual(t, run.wait, 10*time.Millisecond)
	time.Sleep(25 * time.Millisecond)
	require.Equal(t, run.longest, run.held)
}

func TestPatrolHistoryProgressDoesNotStarveReportChecks(t *testing.T) {
	db := newPatrolDB(t)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	wf := patrolWorkflow(t, db, "持续历史进度", false)
	patrolJob(t, db, wf.ID, "manual", patrolNow.Add(-time.Hour), models.JobStatusCompleted, time.Minute)
	require.NoError(t, db.Exec("CREATE TABLE fixture_sync_progress(id INTEGER PRIMARY KEY, progress INTEGER)").Error)
	require.NoError(t, db.Exec("INSERT INTO fixture_sync_progress VALUES(1,0)").Error)
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("fixture:history", func(tx *gorm.DB) {
		if tx.Statement.Table == "reports" && tx.Statement.Distinct {
			tx.AddError(db.Exec("UPDATE fixture_sync_progress SET progress=progress+1").Error)
		}
	}))
	summary, err := RunScheduledPatrol(t.Context(), db, patrolNow)
	require.NoError(t, err)
	require.Equal(t, 1, summary.ByKind[models.PatrolKindReportMissing])
	var progress int
	require.NoError(t, db.Raw("SELECT progress FROM fixture_sync_progress").Scan(&progress).Error)
	require.Equal(t, 1, progress)
	result, err := RunDailyPatrol(t.Context(), db, patrolNow.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, 1, result.Updated)
}

func TestPatrolGapAcrossPagesCountsOnce(t *testing.T) {
	db := newPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastFeedReview{}))
	wf := patrolWorkflow(t, db, "跨页", false)
	pod := models.Podcast{Title: "窗口", XYZID: "fixture-gap", FeedURL: "https://example.invalid/fixture.rss"}
	require.NoError(t, db.Create(&pod).Error)
	start := patrolNow.Add(-time.Hour)
	end := patrolNow
	row := models.PodcastFeedReview{PodcastID: pod.ID, RecoveryFrom: &start, RecoveryUntil: &end, RecoveryOutcome: "pending"}
	require.NoError(t, db.Create(&row).Error)
	for j := 0; j < patrolPageSize+1; j++ {
		job := patrolJob(t, db, wf.ID, "manual", start, models.JobStatusCompleted, time.Minute)
		require.NoError(t, db.Create(&models.JobExecution{JobID: job.ID, PodcastID: &pod.ID, Status: models.ExecutionStatusSuccess}).Error)
	}
	summary, err := RunDailyPatrol(t.Context(), db, patrolNow)
	require.NoError(t, err)
	require.Equal(t, 1, summary.ByKind[models.PatrolKindWindowShortfall])
	var rows []models.WorkflowPatrolFinding
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, summary.Detected)
	require.Len(t, rows, patrolPageSize+2)
}
