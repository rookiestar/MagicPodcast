package sync

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
)

func TestGapRecoveryReconcilesBeforeReturningAndOnRestart(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	s := Service{db: db, feedReviewsEnabled: true}
	now := time.Now().UTC()
	p := models.Podcast{XYZID: "65f3a1b2c3d4e5f6a7b8c9d0", FeedURL: "https://www.xiaoyuzhoufm.com/podcast/65f3a1b2c3d4e5f6a7b8c9d0", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	start := now.Add(-7 * 24 * time.Hour)
	g := models.FeedGap{PodcastID: p.ID, JobID: 77, WorkflowID: 90, ReportID: 101, From: start, Until: now, Identity: FeedBinding(&p), State: models.GapPending, ScheduledAt: now}
	g.DueAt = nextGapDue(g, now)
	require.NoError(t, db.Create(&g).Error)
	calls := 0
	review := func(tx *gorm.DB, row *models.FeedGap, at time.Time) error {
		calls++
		require.NotNil(t, row.RecoveredAt)
		if calls == 1 {
			return errors.New("simulate report locked")
		}
		row.Pending, row.Evidence = 1, "待补 1 集"
		return nil
	}
	s.SetReportGapReviewer(review)
	probed := 0
	probe := func(ctx context.Context, id uint, from, until time.Time, _ func(context.Context, string) error, _ string) (*EpisodeRecoveryResult, error) {
		probed++
		if probed == 1 {
			return &EpisodeRecoveryResult{VerifiedFrom: &from, Unplayable: []string{"缺音频"}}, nil
		}
		if probed == 2 {
			return &EpisodeRecoveryResult{}, nil
		}
		return &EpisodeRecoveryResult{VerifiedFrom: &from}, nil
	}
	for i, d := range []time.Duration{15 * time.Minute, 2 * time.Hour, 24 * time.Hour} {
		when := now.Add(d)
		require.NoError(t, s.reviewDueGaps(t.Context(), when.Add(-time.Second), probe))
		require.Equal(t, i, probed)
		if i == 2 {
			expired := when.Add(-time.Minute)
			require.NoError(t, db.Model(&g).Update("lease_until", expired).Error)
		}
		require.NoError(t, s.reviewDueGaps(t.Context(), when, probe))
		var gap models.FeedGap
		require.NoError(t, db.First(&gap).Error)
		require.Equal(t, i+1, gap.Attempts)
		if i == 0 {
			require.Contains(t, gap.Evidence, "播放")
		}
		if i == 1 {
			require.Contains(t, gap.Evidence, "覆盖")
		}
		if i == 2 {
			require.NotNil(t, gap.RecoveredAt)
			require.Nil(t, gap.CheckedAt)
		}
	}
	require.Equal(t, 1, calls)
	restart := Service{db: db, feedReviewsEnabled: true}
	restart.SetReportGapReviewer(review)
	for i := 0; i < 3; i++ {
		restart.reconcileRecoveredGaps(t.Context(), now.Add(25*time.Hour))
	}
	require.Equal(t, 2, calls)
	var row models.FeedGap
	require.NoError(t, db.First(&row).Error)
	require.Equal(t, 1, row.Pending)
	require.NotNil(t, row.CheckedAt)
	require.Equal(t, 3, probed)
}

func TestGapOrdinarySyncSettlesOnceWithoutAnotherRequest(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	s := Service{db: db, feedReviewsEnabled: true}
	p := models.Podcast{XYZID: "ordinary", FeedURL: "https://fixture.invalid/ordinary", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	until := time.Now().UTC().Add(-time.Hour)
	from := until.Add(-24 * time.Hour)
	g := models.FeedGap{JobID: 17, PodcastID: p.ID, ReportID: 4, From: from, Until: until, Identity: FeedBinding(&p), Attempts: 3, State: models.GapManual}
	require.NoError(t, db.Create(&g).Error)
	calls := 0
	s.SetReportGapReviewer(func(tx *gorm.DB, row *models.FeedGap, at time.Time) error {
		calls++
		row.State = models.GapCovered
		row.Evidence = "原期没有新集"
		return nil
	})
	old, older := from.Add(-time.Hour), from.Add(-2*time.Hour)
	read := &feed.FetchResult{Feed: &gofeed.Feed{Items: []*gofeed.Item{{PublishedParsed: &old}, {PublishedParsed: &older}}}, Access: feed.AccessOutcome{Freshness: feed.FreshnessLive, SourceType: feed.AccessSourcePrimary}}
	read.Feed.Items = read.Feed.Items[:1]
	s.noteScheduledCoverage(t.Context(), &p, 0, read)
	var partial models.FeedGap
	require.NoError(t, db.First(&partial).Error)
	require.Contains(t, partial.Evidence, "覆盖")
	require.Nil(t, partial.RecoveredAt)
	read.Feed.Items = append(read.Feed.Items, &gofeed.Item{PublishedParsed: &older})
	s.noteScheduledCoverage(t.Context(), &p, 0, read)
	s.noteScheduledCoverage(t.Context(), &p, 99, read)
	s.reconcileRecoveredGaps(t.Context(), time.Now().UTC())
	require.Equal(t, 1, calls)
	var after models.FeedGap
	require.NoError(t, db.First(&after).Error)
	require.Equal(t, models.GapCovered, after.State)
	require.Equal(t, 3, after.Attempts)
}
