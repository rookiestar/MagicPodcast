package sync

import (
	"testing"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/services"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRecentSourceObservation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second).Add(-20 * 24 * time.Hour)
	db := setupTestDB(t).Session(&gorm.Session{NowFunc: func() time.Time { return now }})
	svc := &Service{db: db}
	p := models.Podcast{Title: "test", FeedURL: "https://feed.example/test", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	item := &gofeed.Item{GUID: "stable", Title: "A", Description: "<b>a</b> &amp; b", Content: "one", PublishedParsed: &now}
	cfg := EpisodeSyncConfig{Mode: SyncModeFull, UpdateExisting: true}
	run := func(c EpisodeSyncConfig) *models.Episode {
		t.Helper()
		_, err := svc.syncPodcastEpisodeItems(&p, []*gofeed.Item{item}, c)
		require.NoError(t, err)
		var row models.Episode
		require.NoError(t, db.First(&row).Error)
		return &row
	}
	first := run(cfg)
	require.NotNil(t, first.DiscoveryRecentMS)
	require.Equal(t, "imported", first.DiscoveryBasis)
	now = now.Add(19 * 24 * time.Hour)
	item.PublishedParsed = &first.PublishedDate
	repeat := run(cfg)
	require.Equal(t, first.DiscoveryRecentMS, repeat.DiscoveryRecentMS)
	require.True(t, repeat.FetchedAt.Equal(now))
	require.Greater(t, repeat.SourceObservedNS, first.SourceObservedNS)
	require.Equal(t, first.UpdatedAt, repeat.UpdatedAt)
	item.Description = "<a href='https://example.org/?token=hidden'>a</a>  & b"
	item.Content = ""
	item.Image = &gofeed.Image{URL: "https://secret.example/cover"}
	now = now.Add(time.Second)
	meta := run(cfg)
	require.Equal(t, first.DiscoveryRecentMS, meta.DiscoveryRecentMS)
	require.Equal(t, "one", meta.Content)
	require.Equal(t, item.Image.URL, meta.ImageURL)
	var changes []models.EpisodeChange
	require.NoError(t, db.Order("id").Find(&changes).Error)
	require.Len(t, changes, 2)
	require.Equal(t, "show_notes,image_url", changes[1].Fields)
	require.Empty(t, changes[1].Triggers)
	require.Equal(t, changes[1].BeforeMS, changes[1].AfterMS)
	require.NoError(t, db.Table("episodes").Where("id=?", meta.ID).UpdateColumn("video_availability", models.VideoAvailabilityAvailable).Error)
	oldRequest := cfg
	oldRequest.startObservation(now, nil)
	now = now.Add(time.Second)
	item.Title = "A!"

	item.Description = "a & b + 补充"
	changed := run(cfg)
	require.Equal(t, now.UnixMilli(), *changed.DiscoveryRecentMS)
	require.Equal(t, "content_changed", changed.DiscoveryBasis)
	require.Equal(t, models.VideoAvailabilityUnknown, models.NormalizeVideoAvailability(changed.VideoAvailability))
	require.Equal(t, now, changed.FetchedAt.UTC())
	require.NoError(t, db.Order("id").Find(&changes).Error)
	require.Len(t, changes, 3)
	require.Equal(t, "title,show_notes", changes[2].Fields)
	require.Equal(t, "title,show_notes", changes[2].Triggers)
	require.Equal(t, meta.DiscoveryRecentMS, changes[2].BeforeMS)
	require.Equal(t, changed.DiscoveryRecentMS, changes[2].AfterMS)
	now = now.Add(time.Second)
	item.Title = "old"
	stale := run(oldRequest)
	require.Equal(t, changed.Title, stale.Title)
	sameResponse := cfg
	sameResponse.startObservation(*changed.FetchedAt, nil)
	require.Equal(t, changed.Title, run(sameResponse).Title)
	cached := cfg
	cached.startObservation(now, &feed.AccessOutcome{SourceType: feed.AccessSourceLastGood})
	require.Equal(t, changed.FetchedAt, run(cached).FetchedAt)
	item.Title = changed.Title
	item.Content = "<p>&nbsp;</p>"
	require.Equal(t, changed.Content, run(cfg).Content)
	now = now.Add(time.Second)
	item.Content = ""
	cfg.confirmedRemoval = map[*gofeed.Item]map[string]bool{item: {"content": true}}
	now = now.Add(time.Second)
	require.Empty(t, run(cfg).Content)
	require.NoError(t, db.Exec("CREATE TRIGGER fail_log BEFORE INSERT ON episode_changes BEGIN SELECT RAISE(ABORT,'audit rejected'); END").Error)
	now = now.Add(time.Hour)
	item.Title = "rollback"
	_, err := svc.syncPodcastEpisodeItems(&p, []*gofeed.Item{item}, cfg)
	require.ErrorContains(t, err, "audit rejected")
	var after models.Episode
	require.NoError(t, db.First(&after).Error)
	require.Equal(t, changed.Title, after.Title)
	require.True(t, after.FetchedAt.Before(now))
	require.NoError(t, db.Exec("DROP TRIGGER fail_log").Error)
	retry := run(cfg)
	require.Equal(t, "rollback", retry.Title)
	require.Equal(t, retry.DiscoveryRecentMS, run(cfg).DiscoveryRecentMS)
	require.NoError(t, db.Find(&changes).Error)
	require.Len(t, changes, 5)
	require.Equal(t, "content", changes[3].Triggers)
	require.Equal(t, "title", changes[4].Triggers)
	require.NotEmpty(t, changes[4].Batch)
	require.Equal(t, 1, changes[4].RuleVersion)
	for _, entry := range changes {
		require.NotContains(t, entry.Fields+entry.Triggers+entry.Batch+entry.Source, "https://")
	}
}

func TestRecentSyncToDiscovery(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.Tag{}, &models.EpisodeTriageDecision{}))
	require.NoError(t, db.Exec(models.EpisodeDiscoveryRecentIndexSQL).Error)
	p := models.Podcast{Title: "test", FeedURL: "https://feed.example/test", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	svc := &Service{db: db}
	item := &gofeed.Item{GUID: "same", Title: "old", Description: "first"}
	config := EpisodeSyncConfig{Mode: SyncModeFull, UpdateExisting: true}
	for i := 0; i < 3; i++ {
		_, err := svc.syncPodcastEpisodeItems(&p, []*gofeed.Item{item}, config)
		require.NoError(t, err)
		page, err := services.NewDiscoveryService(db).ListRecentCandidateSummaries(8)
		require.NoError(t, err)
		if i == 1 {
			require.Empty(t, page)
		} else {
			require.Len(t, page, 1)
			require.Equal(t, []string{"imported", "", "content_changed"}[i], page[0].TimeBasis)
		}
		if i == 0 {
			require.NoError(t, db.Exec("UPDATE episodes SET discovery_recent_ms=?", time.Now().AddDate(0, 0, -15).UnixMilli()).Error)
			item.Image = &gofeed.Image{URL: "https://example.org/cover"}
		}
		if i == 1 {
			item.Description = "修改说明"
		}
	}
}
