package sync

import (
	"context"
	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"testing"
	"time"
)

func TestGapClaimMergeRestart(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	s := Service{db: db}
	now := time.Now().UTC()
	p := models.Podcast{FeedURL: "https://www.xiaoyuzhoufm.com/podcast/65f3a1b2c3d4e5f6a7b8c9d0", XYZID: "65f3a1b2c3d4e5f6a7b8c9d0", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	end := now.Add(-30 * time.Hour)
	for i := uint(1); i <= 2; i++ {
		j := models.Job{WorkflowID: i, TriggeredBy: "cron", EndTime: &end}
		j.ID = i
		r := models.Report{JobID: i, TimeRangeStart: end.Add(-time.Duration(i) * time.Hour), TimeRangeEnd: end}
		r.ID = i
		e := models.JobExecution{JobID: i, PodcastID: &p.ID, PodcastFeedURL: p.FeedURL}
		require.NoError(t, RegisterReportGap(db, &j, nil, e))
		require.NoError(t, RegisterReportGap(db, &j, &r, e))
	}
	calls := 0
	var probe recoveryProbe
	probe = func(ctx context.Context, id uint, from, until time.Time, _ func(context.Context, string) error, identity string) (*EpisodeRecoveryResult, error) {
		calls++
		require.Equal(t, FeedBinding(&p), identity)
		require.NoError(t, s.reviewDueGaps(ctx, now, probe))
		covered := end.Add(-time.Hour)
		return &EpisodeRecoveryResult{VerifiedFrom: &covered}, nil
	}
	require.NoError(t, s.reviewDueGaps(t.Context(), now, probe))
	require.Equal(t, 1, calls)
	var rows []models.FeedGap
	require.NoError(t, db.Order("job_id").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.NotNil(t, rows[0].RecoveredAt)
	require.Nil(t, rows[0].DueAt)
	require.Nil(t, rows[1].RecoveredAt)
	require.Equal(t, 1, rows[1].Attempts)
	require.True(t, rows[1].DueAt.After(now))
	require.NoError(t, s.reviewDueGaps(t.Context(), now, probe))
	require.Equal(t, 1, calls)
	for n := 1; n <= 2; n++ {
		now = now.Add(time.Hour)
		require.NoError(t, s.reviewDueGaps(t.Context(), now, probe))
	}
	var last models.FeedGap
	require.NoError(t, db.Where("job_id=?", 2).First(&last).Error)
	require.Equal(t, models.GapManual, last.State)
	require.Nil(t, last.DueAt)
	require.Equal(t, 3, calls)
}
func TestGapExpiredOwnerAndWindowChange(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	s := Service{db: db}
	now := time.Now().UTC()
	p := models.Podcast{FeedURL: "https://www.xiaoyuzhoufm.com/podcast/65f3a1b2c3d4e5f6a7b8c9d0", XYZID: "65f3a1b2c3d4e5f6a7b8c9d0", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	due := now.Add(-time.Hour)
	expired := now.Add(-time.Second)
	g := models.FeedGap{JobID: 12, PodcastID: p.ID, WorkflowID: 1, ReportID: 10, From: now.Add(-time.Hour), Until: now.Add(-time.Minute), ScheduledAt: due, State: models.GapPending, Identity: FeedBinding(&p), DueAt: &due, LeaseUntil: &expired}
	require.NoError(t, db.Create(&g).Error)
	attempts := 0
	probe := func(ctx context.Context, id uint, from, until time.Time, _ func(context.Context, string) error, identity string) (*EpisodeRecoveryResult, error) {
		attempts++
		if attempts == 1 {
			// A different owner corrects the original interval while the first one is waiting.
			require.NoError(t, db.Model(&models.FeedGap{}).Where("job_id=?", 12).Updates(map[string]any{"until": now, "evidence": "新证据", "lease_until": nil}).Error)
		} else {
			require.True(t, until.Equal(now.Add(time.Nanosecond)))
			require.NoError(t, db.Model(&p).Update("feed_url", "https://changed.invalid").Error)
		}
		return &EpisodeRecoveryResult{VerifiedFrom: &from}, nil
	}
	require.NoError(t, s.reviewDueGaps(t.Context(), now, probe))
	var current models.FeedGap
	require.NoError(t, db.First(&current).Error)
	require.Equal(t, "新证据", current.Evidence)
	require.Zero(t, current.Attempts)
	require.Nil(t, current.RecoveredAt)
	require.NoError(t, s.reviewDueGaps(t.Context(), now, probe))
	current = models.FeedGap{}
	require.NoError(t, db.First(&current).Error)
	require.Equal(t, models.GapManual, current.State)
	require.Nil(t, current.RecoveredAt)
	require.Nil(t, current.DueAt)
}

func TestGapCoverageRequiresCompleteOrderedSource(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	s := Service{db: db, feedReviewsEnabled: true}
	now := time.Now().UTC()
	p := models.Podcast{FeedURL: "https://fixture.invalid/rss", XYZID: "test", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	until := now.Add(-time.Hour)
	from := until.Add(-24 * time.Hour)
	g := models.FeedGap{JobID: 3, PodcastID: p.ID, ReportID: 4, From: from, Until: until, Identity: FeedBinding(&p), Attempts: 3, State: models.GapManual}
	require.NoError(t, db.Create(&g).Error)
	src := &feed.FetchResult{Feed: &gofeed.Feed{}, Access: feed.AccessOutcome{Freshness: feed.FreshnessLive, SourceType: feed.AccessSourcePrimary}}
	gapAt := func(delta time.Duration) *gofeed.Item {
		d := from.Add(delta)
		return &gofeed.Item{PublishedParsed: &d, Title: "演练"}
	}
	old, older, fresh := gapAt(-time.Hour), gapAt(-24*time.Hour), gapAt(time.Minute)
	for _, items := range [][]*gofeed.Item{nil, {old}, {old, nil}, {older, old}, {fresh, old}, {old, old}, {gapAt(30 * time.Hour), old}} {
		src.Feed.Items = items
		_, proof := verifiedRecoveryList(src, from, until, now)
		require.Nil(t, proof)
		s.noteScheduledCoverage(t.Context(), &p, 4, src)
	}
	var before models.FeedGap
	require.NoError(t, db.First(&before).Error)
	require.Nil(t, before.RecoveredAt)
	src.Feed.Items = []*gofeed.Item{old, older}
	s.noteScheduledCoverage(t.Context(), &p, 4, src)
	var after models.FeedGap
	require.NoError(t, db.First(&after).Error)
	require.NotNil(t, after.RecoveredAt)
	require.Equal(t, 3, after.Attempts)
	require.Equal(t, models.GapAwaitReport, after.State)
}
