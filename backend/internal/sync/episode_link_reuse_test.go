package sync

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// T2（#600）单集身份复用：无期数、guid 与音频地址同时变化时，
// 仅在「同节目唯一稳定单集链接 + 标题 + 发布时间 + 时长一致且归属无冲突」时
// 复用原单集 ID；冲突、串台、同名不同集、软删除等场景不得误合并。

type linkReuseVariant struct {
	guid     string
	audioURL string
	title    string
	link     string
	pubDate  string
	duration string
	notes    string
}

func linkReuseItem(v linkReuseVariant) string {
	notes := v.notes
	if notes == "" {
		notes = "固定描述"
	}
	return fmt.Sprintf(`    <item>
      <title>%s</title>
      <link>%s</link>
      <guid isPermaLink="false">%s</guid>
      <pubDate>%s</pubDate>
      <enclosure url="%s" length="48000000" type="audio/mpeg"/>
      <itunes:duration xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd">%s</itunes:duration>
      <description>%s</description>
    </item>`, v.title, v.link, v.guid, v.pubDate, v.audioURL, v.duration, notes)
}

func linkReuseFeed(items []string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd">
  <channel>
    <title>Link Reuse Show</title>
    <link>https://show.example.com</link>
    <description>身份复用验证源</description>
%s
  </channel>
</rss>`, strings.Join(items, "\n"))
}

func newMutableLinkReuseServer(tb testing.TB, body *string) *httptest.Server {
	tb.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFoundSync(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(*body))
	}))
	tb.Cleanup(server.Close)
	return server
}

func importLinkReusePodcast(t *testing.T, service *Service, serverURL string) *models.Podcast {
	t.Helper()
	path := writeTestOPML(t, serverURL+"/feed.xml")
	result, err := service.ImportOPMLFromPodcastIndexOnly(path, &recordingReporter{})
	require.NoError(t, err)
	require.Equal(t, 1, result.SuccessPodcasts)
	var podcast models.Podcast
	require.NoError(t, service.db.First(&podcast).Error)
	return &podcast
}

func linkReuseCount(t *testing.T, service *Service, podcastID uint) int64 {
	t.Helper()
	var count int64
	require.NoError(t, service.db.Model(&models.Episode{}).
		Where("podcast_id = ?", podcastID).Count(&count).Error)
	return count
}

// 基线变体：无期数标题、稳定单集链接、固定标题/日期/时长。
func linkReuseBaseVariant(guid, audio string) linkReuseVariant {
	return linkReuseVariant{
		guid:     guid,
		audioURL: audio,
		title:    "夏日特辑：不说再见的一晚",
		link:     "https://show.example.com/episodes/summer-night",
		pubDate:  "Mon, 01 Jan 2024 00:00:00 GMT",
		duration: "3600",
	}
}

// linkReuseFullConfig 全量同步（绕过增量窗口，直接驱动身份核对路径）。
func linkReuseFullConfig() EpisodeSyncConfig {
	config := DefaultEpisodeSyncConfig
	config.Mode = SyncModeFull
	return config
}

// 核心复现：无期数、guid 与音频地址同时更换 → 必须复用原单集 ID。
func TestSyncReusesEpisodeWhenGuidAndAudioChangeWithoutEpisodeNo(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	body := linkReuseFeed([]string{linkReuseItem(linkReuseBaseVariant("xmly-guid-a", "https://audio.example.com/v1/summer.m4a"))})
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)

	result, err := service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	require.Equal(t, int64(1), linkReuseCount(t, service, podcast.ID), "首轮应只有一条单集")
	var first models.Episode
	require.NoError(t, service.db.Where("podcast_id = ?", podcast.ID).First(&first).Error)
	require.NoError(t, service.db.Model(&first).Update("notes", "我的原始笔记").Error)

	// 喜马拉雅式变化：guid 与音频地址同时更换；链接/标题/日期/时长不变。
	body = linkReuseFeed([]string{linkReuseItem(linkReuseBaseVariant("xmly-guid-b", "https://audio.example.com/v2/summer.m4a"))})
	result, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	assert.Equal(t, int64(1), linkReuseCount(t, service, podcast.ID), "标识变化后不得新增重复单集")

	var reused models.Episode
	require.NoError(t, service.db.Where("podcast_id = ?", podcast.ID).First(&reused).Error)
	assert.Equal(t, first.ID, reused.ID, "必须复用原单集 ID")
	assert.Equal(t, "xmly-guid-b", reused.GUID, "复用后应采纳来源新标识")
	assert.Equal(t, "https://audio.example.com/v2/summer.m4a", reused.MediumURL, "音频地址更新应生效")
	assert.Equal(t, "我的原始笔记", reused.Notes, "复用时用户笔记必须保留")
	assert.GreaterOrEqual(t, result.Updated, 1, "复用路径应计为更新")
}

// 新旧来源交替回放：每次都回到同一条单集，不重复、不丢内容修订。
func TestSyncKeepsSingleEpisodeAcrossAlternatingSources(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	oldVariant := linkReuseBaseVariant("xmly-guid-a", "https://audio.example.com/v1/summer.m4a")
	newVariant := linkReuseBaseVariant("xmly-guid-b", "https://audio.example.com/v2/summer.m4a")

	body := linkReuseFeed([]string{linkReuseItem(oldVariant)})
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)

	var originalID uint
	var original models.Episode
	require.NoError(t, service.db.Where("podcast_id = ?", podcast.ID).First(&original).Error)
	originalID = original.ID

	// 新→旧→新→旧 交替回放。
	for i, variant := range []linkReuseVariant{newVariant, oldVariant, newVariant, oldVariant} {
		body = linkReuseFeed([]string{linkReuseItem(variant)})
		_, err := service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
		require.NoError(t, err, "round %d", i)
		assert.Equal(t, int64(1), linkReuseCount(t, service, podcast.ID), "round %d: 交替回放只保留一条", i)
		var current models.Episode
		require.NoError(t, service.db.Where("podcast_id = ?", podcast.ID).First(&current).Error)
		assert.Equal(t, originalID, current.ID, "round %d: 始终同一条单集", i)
	}
}

// 批内重复：同一份 feed 同时包含旧标识与新标识两个变体 → 只保留一条。
func TestSyncDeduplicatesInBatchVariants(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	oldVariant := linkReuseBaseVariant("xmly-guid-a", "https://audio.example.com/v1/summer.m4a")
	body := linkReuseFeed([]string{linkReuseItem(oldVariant)})
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	var original models.Episode
	require.NoError(t, service.db.Where("podcast_id = ?", podcast.ID).First(&original).Error)

	// 同一份文档里旧、新变体并存（换源过渡期的真实形态）。
	newVariant := linkReuseBaseVariant("xmly-guid-b", "https://audio.example.com/v2/summer.m4a")
	body = linkReuseFeed([]string{linkReuseItem(oldVariant), linkReuseItem(newVariant)})
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	assert.Equal(t, int64(1), linkReuseCount(t, service, podcast.ID), "批内变体只保留一条")
	var kept models.Episode
	require.NoError(t, service.db.Where("podcast_id = ?", podcast.ID).First(&kept).Error)
	assert.Equal(t, original.ID, kept.ID)
}

// 同名不同集：标题相同、发布日期不同 → 不得复用，各自成行。
func TestSyncDoesNotMergeSameTitleDifferentDate(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	first := linkReuseBaseVariant("guid-first", "https://audio.example.com/a.mp3")
	body := linkReuseFeed([]string{linkReuseItem(first)})
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)

	// 同名、同年同月不同日、不同链接（各自的单集页）。
	other := first
	other.guid = "guid-second"
	other.audioURL = "https://audio.example.com/b.mp3"
	other.pubDate = "Tue, 02 Jan 2024 00:00:00 GMT"
	other.link = "https://show.example.com/episodes/summer-night-2"
	body = linkReuseFeed([]string{linkReuseItem(other)})
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	assert.Equal(t, int64(2), linkReuseCount(t, service, podcast.ID), "同名不同日期是两集")
}

// 复用链接：两个既有单集共享同一链接 → 链接匹配有歧义，不得复用任一行。
func TestSyncDoesNotMergeWhenLinkSharedByMultipleEpisodes(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	sharedLink := "https://show.example.com/episodes/shared"
	variantA := linkReuseBaseVariant("guid-a", "https://audio.example.com/a.mp3")
	variantA.link = sharedLink
	variantB := linkReuseBaseVariant("guid-b", "https://audio.example.com/b.mp3")
	variantB.link = sharedLink
	variantB.pubDate = "Tue, 02 Jan 2024 00:00:00 GMT"

	body := linkReuseFeed([]string{linkReuseItem(variantA), linkReuseItem(variantB)})
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	require.Equal(t, int64(2), linkReuseCount(t, service, podcast.ID))

	// 第三方变体：新 guid、同一共享链接 → 有歧义，不得复用/覆盖任一行。
	variantC := linkReuseBaseVariant("guid-c", "https://audio.example.com/c.mp3")
	variantC.link = sharedLink
	body = linkReuseFeed([]string{linkReuseItem(variantC)})
	result, err := service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	assert.Equal(t, int64(2), linkReuseCount(t, service, podcast.ID), "复用链接有歧义时不得新增或合并")
	assert.Equal(t, 0, result.Updated, "歧义时不得覆盖既有行")
	var rowA, rowB models.Episode
	require.NoError(t, service.db.Where("guid = ?", "guid-a").First(&rowA).Error)
	require.NoError(t, service.db.Where("guid = ?", "guid-b").First(&rowB).Error)
	assert.Equal(t, "https://audio.example.com/a.mp3", rowA.MediumURL, "歧义时既有行不得被改写")
	assert.Equal(t, "https://audio.example.com/b.mp3", rowB.MediumURL, "歧义时既有行不得被改写")
}

// 通用节目页链接：条目链接与频道主页相同 → 不视为稳定单集链接，不参与复用。
func TestSyncDoesNotReuseGenericChannelLink(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	first := linkReuseBaseVariant("guid-first", "https://audio.example.com/a.mp3")
	first.link = "https://show.example.com"
	body := linkReuseFeed([]string{linkReuseItem(first)})
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	require.Equal(t, int64(1), linkReuseCount(t, service, podcast.ID))
	var original models.Episode
	require.NoError(t, service.db.Where("podcast_id = ?", podcast.ID).First(&original).Error)

	second := first
	second.guid = "guid-second"
	second.audioURL = "https://audio.example.com/b.mp3"
	body = linkReuseFeed([]string{linkReuseItem(second)})
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	assert.Equal(t, int64(2), linkReuseCount(t, service, podcast.ID),
		"频道主页不是稳定单集链接，不得作为复用依据")
	var untouched models.Episode
	require.NoError(t, service.db.Where("guid = ?", "guid-first").First(&untouched).Error)
	assert.Equal(t, "https://audio.example.com/a.mp3", untouched.MediumURL, "通用链接不得触发改写")
}

// 软删除：链接命中的原单集已被用户删除 → 不得复活，也不得改写已删行。
func TestSyncDoesNotResurrectSoftDeletedEpisodeByLink(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	first := linkReuseBaseVariant("guid-first", "https://audio.example.com/a.mp3")
	body := linkReuseFeed([]string{linkReuseItem(first)})
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)
	var original models.Episode
	require.NoError(t, service.db.Where("podcast_id = ?", podcast.ID).First(&original).Error)
	require.NoError(t, service.db.Delete(&original).Error)

	second := first
	second.guid = "guid-second"
	second.audioURL = "https://audio.example.com/b.mp3"
	body = linkReuseFeed([]string{linkReuseItem(second)})
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)

	var deleted models.Episode
	require.NoError(t, service.db.Unscoped().Where("guid = ?", "guid-first").First(&deleted).Error)
	assert.True(t, deleted.DeletedAt.Valid, "已删行不得复活")
	assert.Equal(t, "https://audio.example.com/a.mp3", deleted.MediumURL, "已删行不得被改写")
	assert.Equal(t, int64(1), linkReuseCount(t, service, podcast.ID), "活跃行只有新行")
}

// 串台保护：新 guid 已属于其他播客 → 即使链接在本地命中也不得跨节目复用。
func TestSyncKeepsCrossPodcastGuidOwnership(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	mine := linkReuseBaseVariant("guid-mine", "https://audio.example.com/mine.mp3")
	body := linkReuseFeed([]string{linkReuseItem(mine)})
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)

	// 另一档节目先占用了「新版 guid」。
	other := models.Podcast{Title: "另一档节目", FeedURL: server.URL + "/other.xml", IsSubscribed: true}
	require.NoError(t, service.db.Create(&other).Error)
	squatter := models.Episode{
		PodcastID: other.ID, GUID: "guid-mine-b", Title: "别家的单集",
		PublishedDate: time.Date(2024, 1, 5, 0, 0, 0, 0, time.UTC), MediumURL: "https://audio.example.com/other.mp3",
	}
	require.NoError(t, service.db.Create(&squatter).Error)

	incoming := mine
	incoming.guid = "guid-mine-b" // 与别家冲突的新标识
	incoming.audioURL = "https://audio.example.com/v2/mine.mp3"
	body = linkReuseFeed([]string{linkReuseItem(incoming)})
	// 既有守卫：跨节目 GUID 冲突以错误结束本次单集同步（防误合并的第一道闸）。
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.Error(t, err)
	require.Contains(t, err.Error(), "已属于播客")

	var mineRow models.Episode
	require.NoError(t, service.db.Where("podcast_id = ?", podcast.ID).First(&mineRow).Error)
	assert.Equal(t, "guid-mine", mineRow.GUID, "跨节目冲突时本地行不得被改写")
	assert.Equal(t, "https://audio.example.com/mine.mp3", mineRow.MediumURL, "跨节目冲突时不得更新音频")
	var squatterRow models.Episode
	require.NoError(t, service.db.Where("id = ?", squatter.ID).First(&squatterRow).Error)
	assert.Equal(t, other.ID, squatterRow.PodcastID, "别家的单集不得被挪用")
}

// 并发重试：同节目两个并发同步 → 仍只一条。
func TestSyncConcurrentRetriesKeepSingleEpisode(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	variants := []linkReuseVariant{
		linkReuseBaseVariant("guid-a", "https://audio.example.com/a.mp3"),
		linkReuseBaseVariant("guid-b", "https://audio.example.com/b.mp3"),
	}
	current := variants[0]
	body := linkReuseFeed([]string{linkReuseItem(current)})
	server := newMutableLinkReuseServer(t, &body)
	podcast := importLinkReusePodcast(t, service, server.URL)

	// 首轮落库后，两路并发各推一个变体。
	_, err = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
	require.NoError(t, err)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, linkReuseFullConfig())
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "并发同步 %d", i)
	}
	assert.Equal(t, int64(1), linkReuseCount(t, service, podcast.ID), "并发重试只保留一条")
}
