package sync

import (
	"context"
	"testing"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func publicItem(guid, title string, published time.Time) *gofeed.Item {
	return &gofeed.Item{GUID: guid, Title: title, Link: "https://www.xiaoyuzhoufm.com/episode/" + guid, PublishedParsed: &published}
}

// TestPublicListCoversWindow 覆盖判定：无新内容或最旧条目不晚于窗口起点
// 视为足够；最旧条目晚于起点为覆盖不足。
func TestPublicListCoversWindow(t *testing.T) {
	since := time.Date(2026, 12, 17, 7, 30, 0, 0, time.UTC)

	empty := &feed.FetchResult{}
	assert.False(t, publicListCoversWindow(empty, since), "缺少原始列表无法推断覆盖范围")

	recent := &feed.FetchResult{NewItems: []*gofeed.Item{
		publicItem("a", "较新", since.Add(48*time.Hour)),
		publicItem("b", "最旧", since.Add(24*time.Hour)),
	}}
	assert.False(t, publicListCoversWindow(recent, since), "最旧条目晚于窗口起点：覆盖不足")

	full := &feed.FetchResult{NewItems: []*gofeed.Item{
		publicItem("a", "较新", since.Add(48*time.Hour)),
		publicItem("b", "回溯到起点", since.Add(-time.Minute)),
	}}
	full.Feed = &gofeed.Feed{Items: full.NewItems}
	full.SetIncrementalItems(since)
	require.Len(t, full.NewItems, 1)
	assert.True(t, publicListCoversWindow(full, since), "最旧条目回溯到窗口起点")
}

// TestMergePublicListWithAlternative 合并保留双方实际所得并按 GUID 去重。
func TestMergePublicListWithAlternative(t *testing.T) {
	at := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	public := &feed.FetchResult{NewItems: []*gofeed.Item{publicItem("p1", "公开页条目", at)}}
	alternative := &feed.FetchResult{NewItems: []*gofeed.Item{
		publicItem("p1", "公开页条目", at), // 重复
		publicItem("alt1", "备选补齐条目", at.Add(-24*time.Hour)),
	}}
	merged := mergePublicListWithAlternative(public, alternative)
	require.Len(t, merged.NewItems, 2, "重复条目去重")
	assert.Equal(t, "公开页条目", merged.NewItems[0].Title)
	assert.Equal(t, "备选补齐条目", merged.NewItems[1].Title)

	// 备选不可用：仅保留公开页实际所得（使用独立结果，合并会原位变更）。
	solo := &feed.FetchResult{NewItems: []*gofeed.Item{publicItem("p2", "另一条目", at)}}
	onlyPublic := mergePublicListWithAlternative(solo, nil)
	require.Len(t, onlyPublic.NewItems, 1)
}

// TestFetchEpisodeFallbackInsufficientCoverage 公开页成功但覆盖不足时：
// 继续核对可信备选；备选补齐缺口；备选不可用时保留公开页实际所得。
func TestFetchEpisodeFallbackInsufficientCoverage(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastAlternativeFeed{}, &models.PodcastFeedReview{}))
	s, err := NewServiceWithFeedCoordinator(db, "", newAlternativeCoordinator(""))
	require.NoError(t, err)
	defer s.Close()
	s.applyRetryPolicy(feed.RetryPolicy{})

	podcast := models.Podcast{
		Title: "覆盖节目",
		// 小宇宙主域 URL 使公开页兜底 ID 识别生效；公开页与备选均经测试钩子注入。
		FeedURL:      "https://www.xiaoyuzhoufm.com/podcast/65f3a1b2c3d4e5f6a7b8c9d0",
		XYZID:        "65f3a1b2c3d4e5f6a7b8c9d0",
		IsSubscribed: true, NewestEpisodeDate: time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC),
	}
	require.NoError(t, db.Create(&podcast).Error)

	gapStart := time.Date(2026, 12, 15, 7, 30, 0, 0, time.UTC)
	// 公开页只回溯到 gapStart+24h：窗口 (gapStart, gapStart+24h) 缺口。
	publicItems := []*gofeed.Item{
		publicItem("pub-2", "公开页较新", gapStart.Add(48*time.Hour)),
		publicItem("pub-1", "公开页最旧", gapStart.Add(24*time.Hour)),
	}
	var alternativeCalls int
	s.fetchPublicListFn = func(ctx context.Context, id string) (*feed.FetchResult, error) {
		// 公开页视图由 Feed.Items 经 SetIncrementalItems 派生（与真实实现一致）。
		result := &feed.FetchResult{Feed: &gofeed.Feed{Title: "覆盖节目", Items: publicItems}}
		result.SetIncrementalItems(gapStart)
		return result, nil
	}

	// 已验证备选（episode 级验证）：覆盖缺口时段。
	alternative := &feed.FetchResult{Feed: &gofeed.Feed{Title: "覆盖节目"}, NewItems: []*gofeed.Item{
		publicItem("alt-gap", "备选补齐缺口", gapStart.Add(6*time.Hour)),
	}}
	s.fetchVerifiedAlternativeFn = func(ctx context.Context, podcast *models.Podcast, since time.Time, incremental bool, failure *feed.FetchResult) (*feed.FetchResult, bool) {
		alternativeCalls++
		require.True(t, incremental, "补缺口用增量视图")
		require.True(t, since.Equal(gapStart), "备选窗口从缺口起点开始")
		return alternative, true
	}

	result, publicList := s.fetchEpisodeFallback(context.Background(), &podcast, gapStart, true, true,
		&feed.FetchResult{Access: feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryAccessDenied}})
	require.NotNil(t, result)
	require.True(t, publicList)
	assert.Equal(t, 1, alternativeCalls, "覆盖不足时核对可信备选")
	titles := map[string]bool{}
	for _, item := range result.NewItems {
		titles[item.Title] = true
	}
	assert.True(t, titles["公开页最旧"] && titles["备选补齐缺口"], "保留公开页所得并补齐缺口")
	assert.True(t, titles["公开页较新"], "公开页全部条目保留")

	// 备选不可用：仍返回公开页实际所得（不吞结果）。
	s.fetchVerifiedAlternativeFn = func(ctx context.Context, podcast *models.Podcast, since time.Time, incremental bool, failure *feed.FetchResult) (*feed.FetchResult, bool) {
		return nil, false
	}
	result2, publicList2 := s.fetchEpisodeFallback(context.Background(), &podcast, gapStart, true, true, nil)
	require.NotNil(t, result2)
	require.True(t, publicList2)
	assert.Len(t, result2.NewItems, len(publicItems), "备选不可用时保留公开页实际所得")

	// 覆盖充足：不调用备选。
	s.fetchPublicListFn = func(ctx context.Context, id string) (*feed.FetchResult, error) {
		result := &feed.FetchResult{Feed: &gofeed.Feed{Title: "覆盖节目", Items: []*gofeed.Item{
			publicItem("pub-full-2", "新内容", gapStart.Add(time.Hour)),
			publicItem("pub-full-1", "回溯到窗口起点", gapStart.Add(-time.Minute)),
		}}}
		result.SetIncrementalItems(gapStart)
		return result, nil
	}
	s.fetchVerifiedAlternativeFn = func(context.Context, *models.Podcast, time.Time, bool, *feed.FetchResult) (*feed.FetchResult, bool) {
		alternativeCalls++
		return nil, false
	}
	alternativeCalls = 0
	result3, publicList3 := s.fetchEpisodeFallback(context.Background(), &podcast, gapStart, true, true, nil)
	require.True(t, publicList3)
	require.NotNil(t, result3)
	assert.Equal(t, 0, alternativeCalls, "覆盖充足不额外探测备选")
}
