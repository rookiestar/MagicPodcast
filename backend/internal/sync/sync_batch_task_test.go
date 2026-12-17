package sync

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 复用活动任务：queued/running 期间的再次启动返回同一任务，不新建。
func TestSyncBatchStartReusesActiveTask(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	seedPodcast := &models.Podcast{XYZID: "batch-seed", Title: "批量种子节目",
		FeedURL: "https://example.com/feed.xml", DataSource: "rss",
		IsSubscribed: true, FeedURLValid: true}
	require.NoError(t, db.Create(seedPodcast).Error)
	require.NoError(t, db.Model(seedPodcast).Update("is_subscribed", true).Error)

	manager := NewSyncBatchManager(db, service, "inst-test")
	first, reused, err := manager.StartBatchTask(models.SyncBatchTriggerManual)
	require.NoError(t, err)
	assert.False(t, reused)
	assert.Equal(t, models.SyncBatchStatusQueued, first.Status)
	assert.Equal(t, 1, first.TotalPodcasts)

	second, reused, err := manager.StartBatchTask(models.SyncBatchTriggerSSE)
	require.NoError(t, err)
	assert.True(t, reused, "活动任务必须复用")
	assert.Equal(t, first.ID, second.ID)
}

// 取消：排队直接取消；执行中停派发，保留已提交计数，不自动复活。
func TestSyncBatchCancelKeepsCommittedContent(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	// 24 个互不相同的真实单集：各自独立的链接与发布日期。
	variants := make([]string, 0, 24)
	for i := 1; i <= 24; i++ {
		variant := linkReuseBaseVariant(
			fmt.Sprintf("batch-guid-%02d", i),
			fmt.Sprintf("https://audio.example.com/batch-%02d.mp3", i))
		variant.title = fmt.Sprintf("批量单集 %02d 号", i)
		variant.link = fmt.Sprintf("https://show.example.com/episodes/batch-%02d", i)
		variant.pubDate = time.Now().AddDate(0, 0, -1).UTC().Format(http.TimeFormat)
		variants = append(variants, linkReuseItem(variant))
	}
	body := linkReuseFeed(variants)
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)

	manager := NewSyncBatchManager(db, service, "inst-cancel")
	task, reused, err := manager.StartBatchTask(models.SyncBatchTriggerManual)
	require.NoError(t, err)
	assert.False(t, reused)

	// 在排队状态取消，随后才启动执行器：取消与领取不再竞争。执行器若先领取
	// 并跑完，任务会以全部完成收尾，没有未完成档可重试，断言随之不成立。
	// 运行中取消另由 TestSyncBatchCancelStopsUnstartedPodcasts 覆盖。
	require.NoError(t, manager.CancelBatchTask(task.ID))
	manager.Start()

	// 等取消落定（cancelled/partial 且已结束）。
	var settled models.SyncBatchTask
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		settled, err = manager.GetBatchTask(task.ID)
		require.NoError(t, err)
		if settled.FinishedAt != nil {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	require.NotNil(t, settled.FinishedAt, "取消应落定结束")
	assert.Contains(t, []string{models.SyncBatchStatusCancelled, models.SyncBatchStatusPartial},
		settled.Status, "取消后不得复活为 running")
	assert.True(t, settled.CancelRequested)

	// 重试回到队列（只补未完成 = 全部），随后完整执行并推进。
	require.NoError(t, manager.RetryBatchTask(task.ID))

	deadline = time.Now().Add(20 * time.Second)
	var final models.SyncBatchTask
	for time.Now().Before(deadline) {
		final, err = manager.GetBatchTask(task.ID)
		require.NoError(t, err)
		if final.Status == models.SyncBatchStatusCompleted {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	assert.Equal(t, models.SyncBatchStatusCompleted, final.Status, "重试后应完整执行")
	assert.Equal(t, 1, final.SuccessPodcasts)
	var count int64
	require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id = ?", podcast.ID).Count(&count).Error)
	assert.Equal(t, int64(24), count, "取消与重试不重复不漏项")
}

// 恢复：旧执行者遗留的 running 行在 Start 时回到队列并保留进度；
// 新执行者跳过已完成档（重试只补未完成项）。
func TestSyncBatchResumeSkipsCompletedPodcasts(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	// 两档节目：A 已完成（预置进度），B 待处理。
	feeds := map[string]*string{}
	servers := map[string]*httptest.Server{}
	for _, spec := range []struct {
		title string
	slug  string
	}{{"批量甲", "resume-a"}, {"批量乙", "resume-b"}} {
		variant := linkReuseBaseVariant(
			"resume-"+spec.slug, "https://audio.example.com/"+spec.slug+".mp3")
		variant.pubDate = time.Now().AddDate(0, 0, -1).UTC().Format(http.TimeFormat)
		body := linkReuseFeed([]string{linkReuseItem(variant)})
		feeds[spec.slug] = &body
		servers[spec.slug] = newMutableLinkReuseServer(t, &body)
	}
	for _, spec := range []struct{ title, slug string }{{"批量甲", "resume-a"}, {"批量乙", "resume-b"}} {
		path := writeTestOPML(t, servers[spec.slug].URL+"/feed.xml")
		result, err := service.ImportOPMLFromPodcastIndexOnly(path, &recordingReporter{})
		require.NoError(t, err)
		require.Equal(t, 1, result.SuccessPodcasts)
	}

	// 预置一个「旧执行者」的 running 任务：A 已完成（真实 ID），B 待处理。
	// 导入建档用 feed 频道标题（两档同名），按唯一 feed_url 区分。
	var podcastA, podcastB models.Podcast
	require.NoError(t, db.Where("feed_url = ?", servers["resume-a"].URL+"/feed.xml").First(&podcastA).Error)
	require.NoError(t, db.Where("feed_url = ?", servers["resume-b"].URL+"/feed.xml").First(&podcastB).Error)
	progress := []batchPodcastProgress{
		{ID: podcastA.ID, Title: "批量甲", Status: "done", Created: 1},
		{ID: podcastB.ID, Title: "批量乙", Status: "pending"},
	}
	task := models.SyncBatchTask{
		Kind: models.SyncBatchKindSubscriptions, Status: models.SyncBatchStatusRunning,
		Trigger: models.SyncBatchTriggerManual, TotalPodcasts: 2, PendingPodcasts: 1,
		PodcastProgress: encodeBatchProgress(progress), InstanceID: "dead-instance",
	}
	require.NoError(t, db.Create(&task).Error)

	manager := NewSyncBatchManager(db, service, "new-instance")
	manager.Start()

	var final models.SyncBatchTask
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		final, err = manager.GetBatchTask(task.ID)
		require.NoError(t, err)
		if final.Status == models.SyncBatchStatusCompleted {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	assert.Equal(t, models.SyncBatchStatusCompleted, final.Status, "旧执行者任务由新实例接管并完成")
	entries := decodeBatchProgress(final.PodcastProgress)
	require.Len(t, entries, 2)
	assert.Equal(t, "done", entries[0].Status, "已完成档保留")
	assert.Equal(t, "done", entries[1].Status, "未完成档补齐")
	var countA, countB int64
	require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id = ?", podcastA.ID).Count(&countA).Error)
	require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id = ?", podcastB.ID).Count(&countB).Error)
	// A 档种子标记 done 且无单集行：若被重跑会写入 1 行，保持 0 行证明未被重跑。
	assert.Equal(t, int64(0), countA, "已完成档不得重跑（重试只补未完成项）")
	assert.Equal(t, int64(1), countB, "未完成档被补齐")
}
