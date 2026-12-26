package sync

import (
	"context"
	"fmt"
	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDistinctEpisodesSharedLink(t *testing.T) {
	for _, mode := range []string{"primary-no-identifier", "alternative-has-identifier", "primary-has-identifier"} {
		t.Run(mode, func(t *testing.T) {
			db := setupTestDB(t)
			service := &Service{db: db}
			podcast := models.Podcast{Title: "Distinct", XYZID: "test", FeedURL: "https://publisher.example.org/rss", IsSubscribed: true}
			require.NoError(t, db.Create(&podcast).Error)
			at := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
			var items []*gofeed.Item
			for i := 0; i < 5; i++ {
				d := at.Add(-time.Duration(i+1) * time.Hour)
				guid := fmt.Sprintf("distinct-guid-%d", i)
				if mode == "primary-no-identifier" {
					guid = ""
				}
				items = append(items, &gofeed.Item{Title: fmt.Sprintf("Episode %d", i), PublishedParsed: &d, Link: "https://show.example.org/episodes/all", GUID: guid, Enclosures: []*gofeed.Enclosure{{URL: fmt.Sprintf("https://publisher.example.org/%d.mp3", i)}}})
			}
			expected := len(items)
			if mode == "alternative-has-identifier" {
				public := &feed.FetchResult{NewItems: []*gofeed.Item{publicItem("sixth", "Sixth", at)}}
				alternative := &feed.FetchResult{NewItems: items}
				merged := mergePublicListWithAlternative(public, alternative)
				expected++
				var err error
				items, err = service.missingPublicEpisodes(t.Context(), &podcast, merged.NewItems)
				require.NoError(t, err)
			}
			result := EpisodeSyncResult{}
			require.NoError(t, service.syncEpisodeWindow(t.Context(), &podcast, items, EpisodeSyncConfig{UpdateExisting: true}, &result))
			var rows []models.Episode
			require.NoError(t, db.Find(&rows).Error)
			require.Len(t, rows, expected)
			require.NoError(t, db.Model(&rows[0]).Update("notes", "keep").Error)
			for left, right := 0, len(items)-1; left < right; left, right = left+1, right-1 {
				items[left], items[right] = items[right], items[left]
			}
			for _, item := range items {
				require.NoError(t, service.syncEpisodeWindow(t.Context(), &podcast, []*gofeed.Item{item}, EpisodeSyncConfig{UpdateExisting: true}, &result))
			}
			require.Equal(t, expected, result.Created)
			var kept models.Episode
			require.NoError(t, db.First(&kept, rows[0].ID).Error)
			require.Equal(t, "keep", kept.Notes)
			require.Equal(t, rows[0].Title, kept.Title)
		})
	}
}
func TestDistinctEpisodesSharedFeedLink(t *testing.T) {
	for _, mode := range []string{"primary-no-identifier", "alternative-has-identifier", "primary-has-identifier"} {
		t.Run(mode, func(t *testing.T) {
			at := time.Now().UTC().Truncate(time.Second)
			var items []string
			for i := 0; i < 5; i++ {
				v := linkReuseBaseVariant(fmt.Sprintf("episode-guid-%d", i), fmt.Sprintf("https://audio.example.org/%d.mp3", i))
				v.link = "https://show.example.org/episodes/all"
				v.pubDate = at.Add(-time.Duration(2+i) * time.Hour).Format(http.TimeFormat)
				v.title = fmt.Sprintf("共用节目主页的第 %d 期", i)
				item := linkReuseItem(v)
				if mode == "primary-no-identifier" {
					item = strings.ReplaceAll(item, "<guid isPermaLink=\"false\">"+v.guid+"</guid>", "")
				}
				items = append(items, item)
			}
			body := linkReuseFeed(items)
			parsed, err := gofeed.NewParser().ParseString(body)
			require.NoError(t, err)
			require.Len(t, parsed.Items, 5)
			db := setupTestDB(t)
			server := newMutableLinkReuseServer(t, &body)
			s, err := NewServiceWithFeedCoordinator(db, "", newAlternativeCoordinator(server.URL))
			require.NoError(t, err)
			defer s.Close()
			s.videoProber = nil
			podcast := models.Podcast{Title: "Test", XYZID: "test", FeedURL: server.URL + "/feed.xml", IsSubscribed: true}
			expected := 5
			ctx := t.Context()
			cfg := DefaultEpisodeSyncConfig
			if mode == "alternative-has-identifier" {
				expected = 6
				podcast.FeedURL = "https://www.xiaoyuzhoufm.com/podcast/65f3a1b2c3d4e5f6a7b8c9d0"
				podcast.XYZID = "65f3a1b2c3d4e5f6a7b8c9d0"
				s.fetchPublicListFn = func(context.Context, string) (*feed.FetchResult, error) {
					return &feed.FetchResult{Feed: &gofeed.Feed{Items: []*gofeed.Item{publicItem("public-guid", "Sixth", at.Add(-time.Hour))}}}, nil
				}
				s.fetchVerifiedAlternativeFn = func(ctx context.Context, p *models.Podcast, since time.Time, inc bool, f *feed.FetchResult) (*feed.FetchResult, bool) {
					alt := &feed.FetchResult{Feed: parsed}
					alt.SetIncrementalItems(since)
					return alt, true
				}
				ctx = RetryFallback(ctx, feed.XiaoyuzhouWebDomain)
				cfg.UsePublicEpisodeList = true
			}
			require.NoError(t, db.Create(&podcast).Error)
			_, err = s.SyncPodcastEpisodesWithContext(ctx, podcast.ID, &recordingReporter{}, cfg)
			require.NoError(t, err)
			actual := linkReuseCount(t, s, podcast.ID)
			require.Equal(t, int64(expected), actual)
		})
	}
}

func TestLegacyFallbackIdentitySurvivesUpgrade(t *testing.T) {
	for _, kind := range []string{"audio", "audio-no-date", "title-only"} {
		t.Run(kind, func(t *testing.T) {
			db := setupTestDB(t)
			service := &Service{db: db}
			podcast := models.Podcast{Title: "Distinct", XYZID: "legacy", FeedURL: "https://publisher.example.org/rss", IsSubscribed: true}
			require.NoError(t, db.Create(&podcast).Error)
			at := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

			item := &gofeed.Item{Title: "春日访谈", PublishedParsed: &at}
			if kind == "audio-no-date" {
				item.PublishedParsed = nil
			}
			if kind != "title-only" {
				item.Enclosures = []*gofeed.Enclosure{{URL: "https://media.example.org/spring.mp3"}}
			}
			row := service.convertGofeedItemToEpisode(&podcast, item)
			row.GUID = generateHashID(fmt.Sprintf("%d-%s", podcast.ID, item.Title))
			if kind != "title-only" {
				row.GUID = item.Enclosures[0].URL
			}
			row.Notes = "原记录"
			require.NoError(t, db.Create(row).Error)
			var result EpisodeSyncResult
			syncItem := func(in *gofeed.Item) {
				require.NoError(t, service.syncEpisodeWindow(t.Context(), &podcast, []*gofeed.Item{in}, EpisodeSyncConfig{UpdateExisting: true}, &result))
			}
			// Ensure a metadata change exercises the update path, too.
			item.Description = "updated by source"
			syncItem(item)
			require.Zero(t, result.Created)
			syncItem(item)
			require.Zero(t, result.Created)
			var previous models.Episode
			require.NoError(t, db.First(&previous, row.ID).Error)
			require.Equal(t, row.GUID, previous.GUID)
			require.Equal(t, item.Description, previous.ShowNotes)
			require.Equal(t, row.Notes, previous.Notes)
			other := *item
			other.Title = "夏日访谈"
			syncItem(&other)
			syncItem(&other)
			syncItem(item)
			require.Equal(t, 1, result.Created)
			var afterReplay models.Episode
			require.NoError(t, db.First(&afterReplay, row.ID).Error)
			require.Equal(t, row.Title, afterReplay.Title)
			require.Equal(t, row.Notes, afterReplay.Notes)
			var another models.Episode
			require.NoError(t, db.Where("id<>?", row.ID).First(&another).Error)
			require.Equal(t, other.Title, another.Title)
		})
	}
}
