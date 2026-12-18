package sync

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// #598 复核修复的回归测试。每例先在合入版本上复现缺陷，修复后转为通过。

// 共用单集页链接（多集同一 link）的来源：全量补录必须完整入库，不得从
// 第三条起被判为「复用歧义」跳过（P0）。
func TestSharedEpisodeLinkDoesNotDropDistinctEpisodes(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	sharedLink := "https://show.example.com/episodes/all"
	items := make([]string, 0, 5)
	for i := 1; i <= 5; i++ {
		variant := linkReuseBaseVariant(fmt.Sprintf("shared-guid-%d", i), fmt.Sprintf("https://audio.example.com/%d.mp3", i))
		variant.link = sharedLink
		variant.title = fmt.Sprintf("共用链接单集 %d", i)
		variant.pubDate = time.Date(2024, 1, i, 0, 0, 0, 0, time.UTC).Format(http.TimeFormat)
		items = append(items, linkReuseItem(variant))
	}
	body := linkReuseFeed(items)
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)

	result, err := service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	assert.Equal(t, int64(5), linkReuseCount(t, service, podcast.ID), "共用链接的不同单集必须全部入库")
	assert.Equal(t, 5, result.Created)
	assert.Zero(t, result.Conflicts)

	// 后续新集同样共用链接：日常/补录都要新增，不被既有多行挡住。
	extra := linkReuseBaseVariant("shared-guid-6", "https://audio.example.com/6.mp3")
	extra.link = sharedLink
	extra.title = "共用链接单集 6"
	extra.pubDate = time.Date(2024, 1, 6, 0, 0, 0, 0, time.UTC).Format(http.TimeFormat)
	body = linkReuseFeed(append(items, linkReuseItem(extra)))
	result, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	assert.Equal(t, int64(6), linkReuseCount(t, service, podcast.ID))
	assert.Equal(t, 1, result.Created)
	assert.Zero(t, result.Conflicts)
}

// 日常窗口：缺日期与未来日期条目不写入；窗口未覆盖上次游标时不推进游标。
func TestDailyWindowSkipsUndatedAndKeepsCursorBehindGap(t *testing.T) {
	db := setupTestDB(t)
	service := &Service{db: db}
	oldCursor := time.Now().AddDate(0, 0, -30)
	podcast := models.Podcast{Title: "Gap", XYZID: "gap-show", FeedURL: "https://example.com/gap.xml",
		IsSubscribed: true, LastEpisodeSyncAt: &oldCursor}
	require.NoError(t, db.Create(&podcast).Error)

	recent := time.Now().Add(-48 * time.Hour)
	future := time.Now().Add(72 * time.Hour)
	items := []*gofeed.Item{
		{GUID: "gap-recent", Title: "近期单集", PublishedParsed: &recent},
		{GUID: "gap-undated", Title: "缺日期单集"},
		{GUID: "gap-future", Title: "未来单集", PublishedParsed: &future},
	}
	result, err := service.syncPodcastEpisodeItems(&podcast, items, DefaultEpisodeSyncConfig)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Created, "只写入窗口内且有日期的条目")

	var guids []string
	require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id = ?", podcast.ID).Pluck("guid", &guids).Error)
	assert.Equal(t, []string{"gap-recent"}, guids)

	var refreshed models.Podcast
	require.NoError(t, db.First(&refreshed, podcast.ID).Error)
	require.NotNil(t, refreshed.LastEpisodeSyncAt)
	assert.WithinDuration(t, oldCursor, *refreshed.LastEpisodeSyncAt, time.Second,
		"窗口外 23 天未处理，游标不得推进越过未提交区间")
}

// 窗口覆盖上次游标时（近期有进度）照常推进游标。
func TestDailyWindowAdvancesCursorWhenContiguous(t *testing.T) {
	db := setupTestDB(t)
	service := &Service{db: db}
	cursor := time.Now().Add(-12 * time.Hour)
	podcast := models.Podcast{Title: "Fresh", XYZID: "fresh-show", FeedURL: "https://example.com/fresh.xml",
		IsSubscribed: true, LastEpisodeSyncAt: &cursor}
	require.NoError(t, db.Create(&podcast).Error)

	recent := time.Now().Add(-time.Hour)
	_, err := service.syncPodcastEpisodeItems(&podcast,
		[]*gofeed.Item{{GUID: "fresh-1", Title: "新集", PublishedParsed: &recent}}, DefaultEpisodeSyncConfig)
	require.NoError(t, err)
	var refreshed models.Podcast
	require.NoError(t, db.First(&refreshed, podcast.ID).Error)
	require.NotNil(t, refreshed.LastEpisodeSyncAt)
	assert.True(t, refreshed.LastEpisodeSyncAt.After(cursor), "连续进度下应推进游标")
}

// 取消与收尾的竞态：取消读到 running 后、写入前任务已收尾为 completed，
// 取消不得把终态改回 cancelling（否则后续批次永远复用这个死任务）。
func TestSyncBatchCancelDoesNotReviveFinishedTask(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })
	manager := NewSyncBatchManager(db, service, "inst-race")

	task := models.SyncBatchTask{Kind: models.SyncBatchKindSubscriptions, Status: models.SyncBatchStatusRunning,
		PodcastProgress: "[]"}
	require.NoError(t, db.Create(&task).Error)

	// 在取消读取任务行之后、写入之前注入并发收尾。
	injected := false
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:finish-after-read", func(tx *gorm.DB) {
		if injected || tx.Statement.Table != "sync_batch_tasks" {
			return
		}
		injected = true
		finished := time.Now()
		require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Model(&models.SyncBatchTask{}).
			Where("id = ?", task.ID).
			Updates(map[string]interface{}{"status": models.SyncBatchStatusCompleted, "finished_at": &finished}).Error)
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove("test:finish-after-read") })

	err = manager.CancelBatchTask(task.ID)
	require.True(t, injected, "竞态注入必须生效")
	assert.ErrorIs(t, err, ErrSyncBatchNotActive)
	var stored models.SyncBatchTask
	require.NoError(t, db.First(&stored, task.ID).Error)
	assert.Equal(t, models.SyncBatchStatusCompleted, stored.Status, "已收尾任务不得被取消改回 cancelling")

	// 新的同步请求不得复用这个已结束任务。
	_, reused, err := manager.StartBatchTask(models.SyncBatchTriggerManual)
	require.NoError(t, err)
	assert.False(t, reused)
}

// 恢复不重复计数：旧执行者已记录 failed/no_update 的档不重跑，汇总仍等于
// 进度表（节目档位互斥合计 = 总数）。
func TestSyncBatchResumeDoesNotDoubleCountFinishedEntries(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	variant := linkReuseBaseVariant("resume-count-guid", "https://audio.example.com/resume-count.mp3")
	variant.pubDate = time.Now().AddDate(0, 0, -1).UTC().Format(http.TimeFormat)
	body := linkReuseFeed([]string{linkReuseItem(variant)})
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)

	other := models.Podcast{Title: "已失败档", XYZID: "resume-failed", FeedURL: "https://example.invalid/failed.xml", IsSubscribed: true}
	require.NoError(t, db.Create(&other).Error)
	third := models.Podcast{Title: "无更新档", XYZID: "resume-noupdate", FeedURL: "https://example.invalid/noupdate.xml", IsSubscribed: true}
	require.NoError(t, db.Create(&third).Error)

	progress := []batchPodcastProgress{
		{ID: other.ID, Title: other.Title, Status: "failed", Detail: "boom"},
		{ID: third.ID, Title: third.Title, Status: "no_update"},
		{ID: podcast.ID, Title: podcast.Title, Status: "pending"},
	}
	task := models.SyncBatchTask{Kind: models.SyncBatchKindSubscriptions, Status: models.SyncBatchStatusRunning,
		TotalPodcasts: 3, PodcastProgress: encodeBatchProgress(progress), InstanceID: "dead"}
	require.NoError(t, db.Create(&task).Error)

	manager := NewSyncBatchManager(db, service, "alive")
	manager.Start()
	t.Cleanup(manager.Stop)

	final := waitBatchFinished(t, manager, task.ID)
	assert.Equal(t, 3, final.SuccessPodcasts+final.FailedPodcasts+final.SkippedPodcasts+
		final.NoUpdatePodcasts+final.PendingPodcasts, "节目档位互斥合计必须等于总数")
	assert.Equal(t, 1, final.FailedPodcasts, "已失败档不得重复计数")
	assert.Equal(t, 1, final.NoUpdatePodcasts, "无更新档不得重复计数")
	assert.Equal(t, 1, final.SuccessPodcasts)
	assert.Equal(t, models.SyncBatchStatusPartial, final.Status, "有失败档不是完整完成")
	var count int64
	require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id = ?", other.ID).Count(&count).Error)
	assert.Zero(t, count)

	// 重试只补未完成（失败）档，无更新档保留。
	require.NoError(t, manager.RetryBatchTask(task.ID))
	retried := waitBatchFinished(t, manager, task.ID)
	entries := decodeBatchProgress(retried.PodcastProgress)
	require.Len(t, entries, 3)
	assert.Equal(t, "no_update", entries[1].Status, "无更新档不重跑")
	assert.Equal(t, "done", entries[2].Status, "已完成档保留")
	assert.Equal(t, 3, retried.SuccessPodcasts+retried.FailedPodcasts+retried.SkippedPodcasts+
		retried.NoUpdatePodcasts+retried.PendingPodcasts)
	assert.Equal(t, 1, retried.CreatedEpisodes, "重试不得虚增已提交的新增数")
}

// 运行中取消必须停止尚未开始的节目（派发通道有完整缓冲，只在入队时检查
// 的取消从不生效）。
func TestSyncBatchCancelStopsUnstartedPodcasts(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	release := make(chan struct{})
	started := make(chan struct{}, 64)
	slow := newBlockingFeedServer(t, started, release)
	for i := 0; i < 30; i++ {
		require.NoError(t, db.Create(&models.Podcast{Title: fmt.Sprintf("慢源 %02d", i),
			XYZID: fmt.Sprintf("slow-%02d", i), FeedURL: fmt.Sprintf("%s/feed-%02d.xml", slow.URL, i),
			IsSubscribed: true, FeedURLValid: true}).Error)
	}

	manager := NewSyncBatchManager(db, service, "inst-cancel-running")
	manager.Start()
	t.Cleanup(manager.Stop)
	task, _, err := manager.StartBatchTask(models.SyncBatchTriggerManual)
	require.NoError(t, err)

	// 等首批 worker 进入抓取后再取消（任务已 running）。
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("worker 未开始抓取")
	}
	require.Eventually(t, func() bool {
		current, err := manager.GetBatchTask(task.ID)
		return err == nil && current.Status == models.SyncBatchStatusRunning
	}, 5*time.Second, 20*time.Millisecond)
	require.NoError(t, manager.CancelBatchTask(task.ID))
	time.Sleep(1100 * time.Millisecond) // 越过取消检查的 1 秒节流
	close(release)

	final := waitBatchFinished(t, manager, task.ID)
	assert.Contains(t, []string{models.SyncBatchStatusCancelled, models.SyncBatchStatusPartial}, final.Status)
	assert.Greater(t, final.PendingPodcasts, 0, "取消后未开始的节目必须保留为未处理")
	assert.Equal(t, 30, final.SuccessPodcasts+final.FailedPodcasts+final.SkippedPodcasts+
		final.NoUpdatePodcasts+final.PendingPodcasts)
}

// 历史任务领取：未关注节目的工作流/手动任务照常执行，只有导入触发的任务
// 在取消关注后停止。
func TestHistoryClaimOnlyCancelsUnsubscribedImportTasks(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })
	manager := newHistorySyncManager(db, service)

	custom := models.Podcast{Title: "自定义源", XYZID: "custom-claim", FeedURL: "https://example.com/custom.xml"}
	require.NoError(t, db.Create(&custom).Error)
	require.NoError(t, db.Model(&custom).Update("is_subscribed", false).Error)

	manual := models.PodcastHistorySyncTask{PodcastID: custom.ID, Trigger: models.HistorySyncTriggerManual,
		Status: models.HistorySyncStatusQueued}
	require.NoError(t, db.Create(&manual).Error)
	assert.True(t, manager.claimHistoryTask(&manual), "未关注节目的手动任务应可领取")
	require.NoError(t, db.Model(&manual).Update("status", models.HistorySyncStatusCompleted).Error)

	imported := models.PodcastHistorySyncTask{PodcastID: custom.ID, Trigger: models.HistorySyncTriggerImport,
		Status: models.HistorySyncStatusQueued}
	require.NoError(t, db.Create(&imported).Error)
	assert.False(t, manager.claimHistoryTask(&imported), "取消关注后导入补录应停止")
	var stored models.PodcastHistorySyncTask
	require.NoError(t, db.First(&stored, imported.ID).Error)
	assert.Equal(t, models.HistorySyncStatusCancelled, stored.Status)

	// 重新关注再导入：已取消的导入任务不阻断再次登记。
	created, err := EnsureHistoryTasks(db, []uint{custom.ID}, models.HistorySyncTriggerImport, false)
	require.NoError(t, err)
	assert.Empty(t, created, "已完成的手动任务仍代表历史已处理，不重复登记")
	require.NoError(t, db.Model(&manual).Update("status", models.HistorySyncStatusCancelled).Error)
	created, err = EnsureHistoryTasks(db, []uint{custom.ID}, models.HistorySyncTriggerImport, false)
	require.NoError(t, err)
	assert.Len(t, created, 1, "仅有已取消任务时可重新登记补录")
}

func waitBatchFinished(t *testing.T, manager *SyncBatchManager, id uint) models.SyncBatchTask {
	t.Helper()
	var task models.SyncBatchTask
	require.Eventually(t, func() bool {
		var err error
		task, err = manager.GetBatchTask(id)
		return err == nil && task.FinishedAt != nil &&
			task.Status != models.SyncBatchStatusQueued && task.Status != models.SyncBatchStatusRunning &&
			task.Status != models.SyncBatchStatusCancelling
	}, 30*time.Second, 100*time.Millisecond)
	return task
}

// newBlockingFeedServer 返回一个在 release 关闭前阻塞每个 feed 请求的源；
// 每个请求开始时向 started 发信号。
func newBlockingFeedServer(t *testing.T, started chan<- struct{}, release <-chan struct{}) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFoundSync(w, r) {
			return
		}
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0"?><rss version="2.0"><channel><title>Slow</title><link>https://slow.example.com</link><description>d</description></channel></rss>`))
	}))
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	return server
}

// 批量 worker 等待被历史补录/工作流占用的节目同步槽时，批量取消必须能
// 打断等待：任务不得被槽的持有者拖住，也不得在槽释放后继续抓取该节目
// （Codex 评审 P2）。
func TestSyncBatchCancelInterruptsSlotWait(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	var fetched sync.Map
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFoundSync(w, r) {
			return
		}
		fetched.Store(r.URL.Path, true)
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>t</title></channel></rss>`)
	}))
	t.Cleanup(server.Close)

	held := models.Podcast{Title: "被占用", XYZID: "held", FeedURL: server.URL + "/held.xml", IsSubscribed: true, FeedURLValid: true}
	require.NoError(t, db.Create(&held).Error)

	// 模拟历史补录持有该节目的同步槽。
	releaseSlot, err := service.AcquirePodcastEpisodeSync(context.Background(), held.ID)
	require.NoError(t, err)
	slotReleased := false
	t.Cleanup(func() {
		if !slotReleased {
			releaseSlot()
		}
	})

	manager := NewSyncBatchManager(db, service, "inst-slot-wait")
	manager.Start()
	t.Cleanup(manager.Stop)
	task, _, err := manager.StartBatchTask(models.SyncBatchTriggerManual)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		current, err := manager.GetBatchTask(task.ID)
		return err == nil && current.Status == models.SyncBatchStatusRunning
	}, 5*time.Second, 20*time.Millisecond)
	time.Sleep(300 * time.Millisecond) // worker 已进入等槽

	require.NoError(t, manager.CancelBatchTask(task.ID))
	// 槽仍被占用：批量任务必须自行收尾，而不是等槽释放。
	final := waitBatchFinished(t, manager, task.ID)
	assert.Contains(t, []string{models.SyncBatchStatusCancelled, models.SyncBatchStatusPartial}, final.Status)
	assert.Equal(t, 1, final.PendingPodcasts, "未开始同步的节目保留为未完成")

	releaseSlot()
	slotReleased = true
	time.Sleep(500 * time.Millisecond)
	_, wasFetched := fetched.Load("/held.xml")
	assert.False(t, wasFetched, "取消后释放槽也不得再抓取该节目")
}

// 取得槽后、开始同步前再核对一次取消：取消恰在取槽之后到达时，该档不抓取。
func TestSlotWaitRechecksCancelAfterAcquire(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	var fetches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFoundSync(w, r) {
			return
		}
		fetches.Add(1)
	}))
	t.Cleanup(server.Close)
	podcast := models.Podcast{Title: "取槽后取消", XYZID: "after-acquire", FeedURL: server.URL + "/a.xml", IsSubscribed: true, FeedURLValid: true}
	require.NoError(t, db.Create(&podcast).Error)

	var calls atomic.Int32
	control := &MetadataBatchControl{ShouldStopDispatch: func() bool {
		// 第一次（取槽后的核对）即报告取消。
		return calls.Add(1) >= 1
	}}
	result, started := service.syncPodcastMetadataWithSlot(&podcast, 0, control)
	assert.False(t, started)
	assert.Nil(t, result.podcast)
	assert.Zero(t, fetches.Load(), "取消后不得抓取")

	// 槽已随返回释放：可以立即再次取得。
	release, err := service.AcquirePodcastEpisodeSync(context.Background(), podcast.ID)
	require.NoError(t, err)
	release()
}
