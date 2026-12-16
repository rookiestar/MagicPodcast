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

// T3（#601）同步结果口径：部分失败保留实际提交量、受限单独可见、
// 元数据未变但写入单集不得报「无更新」、HTTP 完成与业务结论分开。

func accountingFeedXML(items []string) string {
	body := ""
	for _, item := range items {
		body += item
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel><title>Accounting Show</title><link>https://example.com</link><description>t</description>
%s
  </channel></rss>`, body)
}

func accountingItem(index int, guid string) string {
	date := time.Now().AddDate(0, 0, -1).UTC().Format(http.TimeFormat)
	return fmt.Sprintf(`<item><title> Accounting Episode %d</title><guid>%s</guid>
<pubDate>%s</pubDate><description>body %d</description></item>`,
		index, guid, date, index)
}

func accountingFeedServer(tb testing.TB, body *string, status int) *httptest.Server {
	tb.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFoundSync(w, r) {
			return
		}
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("accounting injected failure"))
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(*body))
	}))
	tb.Cleanup(server.Close)
	return server
}

// 节目失败前已实际提交的单集必须计入汇总：3 集入库 + 1 条跨节目 GUID 冲突
// → failed=1、created=3、episode_errors=1、business_status=partial。
func TestSyncAggregatesPartialWritesWithPodcastFailure(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	// 别家先占用 guid-collide（不订阅：gorm 对 default 列忽略零值，需显式回写）。
	other := &models.Podcast{XYZID: "acc-other", Title: "别家节目", FeedURL: "https://other.example.com/feed",
		DataSource: "rss", IsSubscribed: false, FeedURLValid: true}
	require.NoError(t, db.Create(other).Error)
	require.NoError(t, db.Model(other).Update("is_subscribed", false).Error)
	require.NoError(t, db.Create(&models.Episode{
		PodcastID: other.ID, GUID: "guid-collide", Title: "别家的单集",
		PublishedDate: time.Date(2024, 1, 9, 0, 0, 0, 0, time.UTC),
	}).Error)

	body := accountingFeedXML([]string{
		accountingItem(1, "acc-1"), accountingItem(2, "acc-2"), accountingItem(3, "acc-3"),
		accountingItem(4, "guid-collide"),
	})
	server := accountingFeedServer(t, &body, 0)

	podcast := &models.Podcast{
		XYZID: "acc-main", Title: "对账主节目", FeedURL: server.URL,
		DataSource: "rss", IsSubscribed: true, FeedURLValid: true,
	}
	require.NoError(t, db.Create(podcast).Error)

	result, err := service.SyncAllPodcasts()
	// 存在未完成节目：本轮业务结论 partial 由结果承载，err 表达「有未完成」。
	require.Error(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "partial", result.BusinessStatus)
	assert.Equal(t, 1, result.FailedPodcasts)
	assert.Equal(t, 1, result.EpisodeErrors)
	// 冲突条目前已实际提交的 3 集必须被计入（新增或未变，按最后一次核对的实况）。
	assert.Equal(t, 3, result.NewEpisodes+result.UnchangedEpisodes, "已提交的 3 集不能从汇总里消失")
	// 库内核对：3 条真实存在。
	var count int64
	require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id = ?", podcast.ID).Count(&count).Error)
	assert.Equal(t, int64(3), count)
}

// 元数据无变化但写入了单集：节目档位按真实写入算「已提交」，不是「无更新」。
func TestSyncOutcomeCountsEpisodeWritesWhenMetadataUnchanged(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	// 甲/乙均为近期日期；既有集甲的发布时刻与 feed EP1 精确一致 → 未变分支。
	published := time.Now().AddDate(0, 0, -1).UTC().Truncate(time.Second)
	recentA := published.Format(http.TimeFormat)
	recentB := time.Now().UTC().Format(http.TimeFormat)
	// 标题不含可解析期号，保证「既有集」逐字段一致走未变分支。
	body := accountingFeedXML([]string{
		`<item><title>对账之甲</title><guid>meta-keep-1</guid>
<pubDate>` + recentA + `</pubDate><description>body-keep</description></item>`,
		`<item><title>对账之乙</title><guid>meta-new-2</guid>
<pubDate>` + recentB + `</pubDate><description>body-new</description></item>`,
	})
	server := accountingFeedServer(t, &body, 0)

	// 元数据与源完全一致（含 episode_count），但库里只有第 1 集。
	podcast := &models.Podcast{
		XYZID: "acc-meta", Title: "Accounting Show", FeedURL: server.URL,
		DataSource: "rss", IsSubscribed: true, FeedURLValid: true,
		EpisodeCount:      2,
		NewestEpisodeDate: published,
	}
	require.NoError(t, db.Create(podcast).Error)
	require.NoError(t, db.Create(&models.Episode{
		PodcastID: podcast.ID, GUID: "meta-keep-1", Title: "对账之甲",
		PublishedDate: published, ShowNotes: "body-keep",
	}).Error)

	result, err := service.SyncAllPodcasts()
	require.NoError(t, err)
	assert.Equal(t, "success", result.BusinessStatus)
	assert.Equal(t, 1, result.SuccessPodcasts, "写入单集的节目不得归入无更新")
	assert.Equal(t, 0, result.NoUpdatePodcasts)
	assert.Equal(t, 1, result.NewEpisodes)
	assert.Equal(t, 1, result.UnchangedEpisodes, "既有集未变单独计数")
}

// 来源受限（403）单独可见：不计失败、不与普通跳过混同。
func TestSyncRestrictedPodcastVisibleSeparately(t *testing.T) {
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	goodBody := accountingFeedXML([]string{accountingItem(1, "acc-ok-1")})
	goodServer := accountingFeedServer(t, &goodBody, 0)
	badServer := accountingFeedServer(t, &goodBody, http.StatusForbidden)

	for _, tc := range []struct{ xyzid, title, url string }{
		{"acc-ok", "受限对照好节目", goodServer.URL},
		{"acc-denied", "受限节目", badServer.URL},
	} {
		require.NoError(t, db.Create(&models.Podcast{
			XYZID: tc.xyzid, Title: tc.title, FeedURL: tc.url,
			DataSource: "rss", IsSubscribed: true, FeedURLValid: true,
		}).Error)
	}

	result, err := service.SyncAllPodcasts()
	require.NoError(t, err)
	assert.Equal(t, 1, result.SuccessPodcasts)
	assert.Equal(t, 0, result.FailedPodcasts, "受限是跳过不是失败")
	assert.Equal(t, 1, result.SkippedPodcasts)
	assert.Equal(t, 1, result.AccessRestrictedPodcasts, "受限节目必须单独可见")
}
