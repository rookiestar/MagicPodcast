package sync

import (
	"context"
	"errors"
	"testing"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPrimaryRecheckDelayEscalation 复查间隔按连续拒绝升级：24 小时 →
// 72 小时 → 7 天封顶。
func TestPrimaryRecheckDelayEscalation(t *testing.T) {
	assert.Equal(t, 24*time.Hour, primaryRecheckDelay(2))
	assert.Equal(t, 72*time.Hour, primaryRecheckDelay(3))
	assert.Equal(t, 7*24*time.Hour, primaryRecheckDelay(4))
	assert.Equal(t, 7*24*time.Hour, primaryRecheckDelay(9), "7 天封顶")
}

func newRecheckFixture(t *testing.T) (*Service, *models.Podcast) {
	t.Helper()
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastFeedReview{}))
	s, err := NewServiceWithFeedCoordinator(db, "", newAlternativeCoordinator(""))
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	podcast := models.Podcast{
		Title: "复查节目", FeedURL: "https://primary.example.com/rss", XYZID: "recheck-show", IsSubscribed: true,
	}
	require.NoError(t, db.Create(&podcast).Error)
	return s, &podcast
}

func TestVerifyPrimaryRecovery(t *testing.T) {
	s, podcast := newRecheckFixture(t)

	existing := models.Episode{
		PodcastID: podcast.ID, GUID: "known-guid-1", Title: "已知单集",
		PublishedDate: time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC),
	}
	require.NoError(t, s.db.Create(&existing).Error)

	// GUID 重叠：通过。
	hit := &feed.FetchResult{Feed: &gofeed.Feed{Title: podcast.Title, Items: []*gofeed.Item{
		{GUID: "known-guid-1", Title: "已知单集", PublishedParsed: &existing.PublishedDate},
		{GUID: "brand-new", Title: "新单集", PublishedParsed: &existing.PublishedDate},
	}}}
	assert.True(t, s.verifyPrimaryRecovery(podcast, hit))

	// 仅同名不能证明身份。
	titleOnly := &feed.FetchResult{Feed: &gofeed.Feed{Title: podcast.Title, Items: []*gofeed.Item{
		{GUID: "new-scheme-1", Title: "已知单集", PublishedParsed: &existing.PublishedDate},
	}}}
	assert.False(t, s.verifyPrimaryRecovery(podcast, titleOnly))

	// 无重叠（地址被改作他用）：拒绝。
	alien := &feed.FetchResult{Feed: &gofeed.Feed{Items: []*gofeed.Item{
		{GUID: "alien-1", Title: "无关内容"},
	}}}
	assert.False(t, s.verifyPrimaryRecovery(podcast, alien))

	// 空结果：拒绝。
	assert.False(t, s.verifyPrimaryRecovery(podcast, &feed.FetchResult{Feed: &gofeed.Feed{}}))

	// 无本地基线：禁止回切。
	var count int64
	require.NoError(t, s.db.Model(&models.Episode{}).Where("podcast_id = ?", podcast.ID).Count(&count).Error)
	require.Equal(t, int64(1), count)
	other := models.Podcast{Title: "新节目", FeedURL: "https://primary.example.com/other", XYZID: "recheck-new", IsSubscribed: true}
	require.NoError(t, s.db.Create(&other).Error)
	hit.Feed.Title = other.Title
	assert.False(t, s.verifyPrimaryRecovery(&other, hit))
}

// TestDeniedCyclesCountOncePerCycle 同一计划周期内多次明确拒绝只计一次；
// 非拒绝类别不混入；复查间隔随连续拒绝升级。
func TestDeniedCyclesCountOncePerCycle(t *testing.T) {
	s, podcast := newRecheckFixture(t)
	ctx := WithScheduledFeedCycle(context.Background(), time.Unix(1800, 0)) // 周期 30

	denied := &feed.FetchResult{Access: feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryAccessDenied}}
	// 同一周期内两次拒绝只计一次；首个周期保持常规轮询（尚不推迟复查）。
	s.observePrimary(ctx, podcast.ID, denied, errors.New("403"))
	s.observePrimary(ctx, podcast.ID, denied, errors.New("403 again"))
	var row models.PodcastFeedReview
	loadReview := func() models.PodcastFeedReview {
		var fresh models.PodcastFeedReview
		require.NoError(t, s.db.First(&fresh, podcast.ID).Error)
		return fresh
	}
	row = loadReview()
	assert.Equal(t, 1, row.PrimaryDenials, "同批多次拒绝仅计一次")
	assert.Nil(t, row.PrimaryProbeAfter, "首个拒绝周期保持常规轮询")

	// 下一周期再拒绝：计第二次，推迟复查并按 24 小时错峰。
	nextCycle := WithScheduledFeedCycle(context.Background(), time.Unix(5400, 0)) // 周期 90
	s.observePrimary(nextCycle, podcast.ID, denied, errors.New("403 later"))
	row = loadReview()
	assert.Equal(t, 2, row.PrimaryDenials)
	require.NotNil(t, row.PrimaryProbeAfter)
	require.True(t, row.PrimaryProbeAfter.After(time.Now().UTC().Add(23*time.Hour)), "第 2 次拒绝后约 24 小时复查")
	require.True(t, row.PrimaryProbeAfter.Before(time.Now().UTC().Add(25*time.Hour)))

	// 跳过/超时/取消不混为明确拒绝。
	timeout := &feed.FetchResult{Access: feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryTimeout}}
	s.observePrimary(ctx, podcast.ID, timeout, errors.New("timeout"))
	cancelled := &feed.FetchResult{Access: feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryCancelled}}
	s.observePrimary(ctx, podcast.ID, cancelled, context.Canceled)
	row = loadReview()
	assert.Equal(t, 2, row.PrimaryDenials, "超时与取消不混入明确拒绝（维持第二次拒绝的计数）")

	// 第三个周期再拒绝：复查升级到 72 小时。
	thirdCycle := WithScheduledFeedCycle(context.Background(), time.Unix(360000, 0))
	s.observePrimary(thirdCycle, podcast.ID, denied, errors.New("403 much later"))
	row = loadReview()
	assert.Equal(t, 3, row.PrimaryDenials)
	require.True(t, row.PrimaryProbeAfter.After(time.Now().UTC().Add(71*time.Hour)), "第 3 次拒绝后约 72 小时复查")

	// 成功恢复优先级：拒绝清零、复查解除。
	s.observePrimary(thirdCycle, podcast.ID, &feed.FetchResult{Access: feed.AccessOutcome{}}, nil)
	row = loadReview()
	assert.Equal(t, 0, row.PrimaryDenials)
	assert.Nil(t, row.PrimaryProbeAfter, "成功恢复优先级时复查解除")
}

// TestRecoveryRejectedKeepsEscalation 恢复核对未通过：不恢复优先级，
// 不算明确拒绝。
func TestRecoveryRejectedKeepsEscalation(t *testing.T) {
	s, podcast := newRecheckFixture(t)
	ctx := WithScheduledFeedCycle(context.Background(), time.Unix(3600, 0))
	s.observePrimaryRecoveryRejected(ctx, podcast.ID)
	loadReview := func() models.PodcastFeedReview {
		var fresh models.PodcastFeedReview
		require.NoError(t, s.db.First(&fresh, podcast.ID).Error)
		return fresh
	}
	row := loadReview()
	assert.Equal(t, 0, row.PrimaryDenials)
	require.NotNil(t, row.PrimaryProbeAfter)
	// 同周期重复调用不叠加。
	s.observePrimaryRecoveryRejected(ctx, podcast.ID)
	row = loadReview()
	assert.Equal(t, 0, row.PrimaryDenials, "同周期不重复探测计数")
}

func TestPrimaryProbeLeaseAndRecovery(t *testing.T) {
	s, p := newRecheckFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, s.db.Create(&models.Episode{PodcastID: p.ID, Title: "已知", GUID: "known", PublishedDate: now}).Error)
	past := now.Add(-time.Minute)
	require.NoError(t, s.db.Create(&models.PodcastFeedReview{PodcastID: p.ID, PrimaryDenials: 2, PrimaryProbeAfter: &past}).Error)
	calls := 0
	var fetch func(context.Context, string) (*feed.FetchResult, error)
	fetch = func(ctx context.Context, url string) (*feed.FetchResult, error) {
		calls++
		require.Equal(t, 1, calls)
		s.runPrimaryProbes(ctx, fetch)
		return &feed.FetchResult{Feed: &gofeed.Feed{Title: p.Title, Items: []*gofeed.Item{{GUID: "known", PublishedParsed: &now}}}}, nil
	}
	s.runPrimaryProbes(t.Context(), fetch)
	s.runPrimaryProbes(t.Context(), fetch)
	require.Equal(t, 1, calls)
	var row models.PodcastFeedReview
	require.NoError(t, s.db.First(&row, p.ID).Error)
	require.Zero(t, row.PrimaryDenials)
	require.Nil(t, row.PrimaryProbeAfter)
}

func TestRecoveryQueueRequiresVerifiedIdentityAndPreservesBudget(t *testing.T) {
	s, p := newRecheckFixture(t)
	addr := "https://www.xiaoyuzhoufm.com/podcast/65f3a1b2c3d4e5f6a7b8c9d0"
	require.NoError(t, s.db.Model(p).Update("feed_url", addr).Error)
	now := time.Now().UTC()
	from := now.Add(-time.Hour)
	s.ensureFeedReview(p.ID)
	load := func() models.PodcastFeedReview {
		var row models.PodcastFeedReview
		require.NoError(t, s.db.First(&row, p.ID).Error)
		return row
	}
	require.NoError(t, QueueVerifiedRecovery(s.db, p.ID, addr, from, now))
	require.Nil(t, load().RecoveryNext)
	require.NoError(t, s.db.Model(&models.PodcastFeedReview{}).Where("podcast_id=?", p.ID).Update("public_success_at", now).Error)
	require.NoError(t, QueueVerifiedRecovery(s.db, p.ID, addr, from, now))
	require.NotNil(t, load().RecoveryNext)
	past := now.Add(-5 * time.Minute)
	require.NoError(t, s.db.Model(&models.PodcastFeedReview{}).Where("podcast_id=?", p.ID).Updates(map[string]any{"recovery_attempts": 3, "recovery_next": past}).Error)
	s.runEpisodeRecoveries(t.Context())
	require.Equal(t, "manual_review", load().RecoveryOutcome)
	require.NoError(t, QueueVerifiedRecovery(s.db, p.ID, addr, from, now.Add(time.Hour)))
	require.Nil(t, load().RecoveryNext)
	require.Equal(t, 3, load().RecoveryAttempts)
}
func TestPrimaryProbeRejectsStaleSource(t *testing.T) {
	s, p := newRecheckFixture(t)
	past := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, s.db.Create(&models.PodcastFeedReview{PodcastID: p.ID, PrimaryDenials: 2, PrimaryProbeAfter: &past}).Error)
	s.runPrimaryProbes(t.Context(), func(ctx context.Context, url string) (*feed.FetchResult, error) {
		require.NoError(t, s.db.Model(p).Update("feed_url", "https://new.example/feed").Error)
		s.InvalidateAlternativeCache(p.ID)
		return &feed.FetchResult{Access: feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryAccessDenied}}, errors.New("403")
	})
	var row models.PodcastFeedReview
	require.NoError(t, s.db.First(&row, p.ID).Error)
	require.Zero(t, row.PrimaryDenials)
	require.Nil(t, row.PrimaryProbeAfter)
}
