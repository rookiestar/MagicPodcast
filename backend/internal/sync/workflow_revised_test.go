package sync

import (
	"testing"
	"time"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
)

func TestWorkflowLimitAfterExistingDateCorrection(t *testing.T) {
	db := setupTestDB(t)
	svc := &Service{db: db}
	p := models.Podcast{Title: "fixture", XYZID: "capped", FeedURL: "https://example.invalid/episodes", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	now := time.Now().UTC().Truncate(time.Second)
	once := now.Add(-time.Hour)
	next := now.Add(-2 * time.Hour)
	corrected := now.Add(-3 * time.Hour)
	top := &gofeed.Item{GUID: "old-guid", Title: "episode A", PublishedParsed: &once}
	stored := svc.convertGofeedItemToEpisode(&p, top)
	stored.Notes = "keep"
	require.NoError(t, db.Create(stored).Error)
	top.PublishedParsed = &corrected
	candidate := &gofeed.Item{GUID: "candidate", Title: "episode B", PublishedParsed: &next}
	cfg := EpisodeSyncConfig{Mode: SyncModeFull, WorkflowRules: &models.RulesConfig{MaxResults: 1}, TimeRangeEnd: &now, UpdateExisting: true, MaxEpisodesPerPodcast: 1}
	result, err := svc.syncPodcastEpisodeItems(&p, []*gofeed.Item{top, candidate}, cfg)
	require.NoError(t, err)
	var kept models.Episode
	require.NoError(t, db.First(&kept, stored.ID).Error)
	require.Equal(t, "keep", kept.Notes)
	require.True(t, corrected.Equal(kept.PublishedDate))
	require.Equal(t, 1, result.Created)
	require.Equal(t, 1, result.Updated)
	require.Zero(t, result.Skipped)
	require.False(t, result.Incomplete)
	again, err := svc.syncPodcastEpisodeItems(&p, []*gofeed.Item{candidate, top}, cfg)
	require.NoError(t, err)
	require.Zero(t, again.Created)
	var ranked []models.Episode
	require.NoError(t, db.Where("podcast_id=?", p.ID).Order("published_date DESC, id DESC").Find(&ranked).Error)
	require.Len(t, ranked, 2)
	require.Equal(t, candidate.Title, ranked[0].Title)
}

func TestWorkflowLimitCountsFirstPassInsertsOnce(t *testing.T) {
	db := setupTestDB(t)
	svc := &Service{db: db}
	p := models.Podcast{Title: "fixture", XYZID: "shared", FeedURL: "https://example.invalid/episodes", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	now := time.Now().UTC().Truncate(time.Second)
	item := func(guid string, age int) *gofeed.Item {
		at := now.Add(-time.Duration(age) * time.Hour)
		return &gofeed.Item{GUID: guid, Title: guid, PublishedParsed: &at}
	}
	for _, row := range []*gofeed.Item{item("A", 2), item("B", 3), item("C", 6)} {
		require.NoError(t, db.Create(svc.convertGofeedItemToEpisode(&p, row)).Error)
	}
	// D enters immediately. B moves below E but C still outranks F.
	d, e, f := item("D", 1), item("E", 4), item("F", 7)
	batch := []*gofeed.Item{f, item("B", 8), e, d}
	cfg := EpisodeSyncConfig{Mode: SyncModeFull, WorkflowRules: &models.RulesConfig{MaxResults: 3}, UpdateExisting: true, TimeRangeEnd: &now, MaxEpisodesPerPodcast: 1}
	result, err := svc.syncPodcastEpisodeItems(&p, batch, cfg)
	require.NoError(t, err)
	require.Equal(t, 2, result.Created)
	require.Equal(t, 1, result.Updated)
	require.Equal(t, 1, result.Skipped)
	var seen []string
	require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id=?", p.ID).Order("published_date DESC, id DESC").Pluck("title", &seen).Error)
	require.Equal(t, []string{"D", "A", "E", "C", "B"}, seen)
}
