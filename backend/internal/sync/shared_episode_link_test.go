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
			created, err := s.SyncPodcastEpisodesWithContext(ctx, podcast.ID, &recordingReporter{}, cfg)
			require.NoError(t, err)
			actual := linkReuseCount(t, s, podcast.ID)
			require.Equal(t, int64(expected), actual)
			require.Equal(t, expected, created.Created)
			require.Zero(t, created.Conflicts)
			var rows []models.Episode
			require.NoError(t, db.Order("id").Find(&rows).Error)
			for left, right := 0, len(parsed.Items)-1; left < right; left, right = left+1, right-1 {
				parsed.Items[left], parsed.Items[right] = parsed.Items[right], parsed.Items[left]
				items[left], items[right] = items[right], items[left]
			}
			body = linkReuseFeed(items)
			for limit := 1; limit <= 3; limit++ {
				cfg.MaxEpisodesPerPodcast = limit
				repeat, err := s.SyncPodcastEpisodesWithContext(ctx, podcast.ID, &recordingReporter{}, cfg)
				require.NoError(t, err)
				require.Zero(t, repeat.Created)
				require.Zero(t, repeat.Conflicts)
				var after []models.Episode
				require.NoError(t, db.Order("id").Find(&after).Error)
				require.Len(t, after, expected)
				for idx, row := range after {
					require.Equal(t, rows[idx].ID, row.ID)
					require.Equal(t, rows[idx].GUID, row.GUID)
					require.Equal(t, rows[idx].Title, row.Title)
				}
			}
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

func TestWorkflowLimitIncludesExistingSelection(t *testing.T) {
	for _, seed := range []bool{true, false} {
		t.Run(fmt.Sprint("existing=", seed), func(t *testing.T) {
			db := setupTestDB(t)
			service := &Service{db: db}
			p := models.Podcast{Title: "Show", XYZID: "test", FeedURL: "https://example.invalid/rss", IsSubscribed: true}
			require.NoError(t, db.Create(&p).Error)
			at := time.Now().UTC().Truncate(time.Second)
			latest, older := at.Add(-time.Hour), at.Add(-2*time.Hour)
			first := &gofeed.Item{Title: "newer", GUID: "latest", PublishedParsed: &latest}
			second := &gofeed.Item{Title: "older", GUID: "older", PublishedParsed: &older}
			if seed {
				prior := service.convertGofeedItemToEpisode(&p, first)
				prior.Notes = "personal"
				require.NoError(t, db.Create(prior).Error)
			}
			cfg := EpisodeSyncConfig{Mode: SyncModeFull, WorkflowRules: &models.RulesConfig{MaxResults: 1}, TimeRangeEnd: &at, UpdateExisting: true}
			for _, order := range [][]*gofeed.Item{{second, first}, {first, second}, {second}} {
				_, err := service.syncPodcastEpisodeItems(&p, order, cfg)
				require.NoError(t, err)
				var rows []models.Episode
				require.NoError(t, db.Where("podcast_id=?", p.ID).Find(&rows).Error)
				require.Len(t, rows, 1)
				require.Equal(t, "newer", rows[0].Title)
				if seed {
					require.Equal(t, "personal", rows[0].Notes)
				}
			}
		})
	}

	t.Run("claimed rows only occupy slots in other workflows", func(t *testing.T) {
		db := setupTestDB(t)
		require.NoError(t, db.AutoMigrate(&models.ReportEpisodeInclusion{}))
		service := &Service{db: db}
		p := models.Podcast{Title: "Show", XYZID: "show", FeedURL: "https://example.invalid/rss", IsSubscribed: true}
		require.NoError(t, db.Create(&p).Error)
		at := time.Now().UTC().Truncate(time.Second)
		latest, older := at.Add(-time.Hour), at.Add(-2*time.Hour)
		prior := service.convertGofeedItemToEpisode(&p, &gofeed.Item{Title: "latest", GUID: "latest", PublishedParsed: &latest})
		require.NoError(t, db.Create(prior).Error)
		require.NoError(t, db.Create(&models.ReportEpisodeInclusion{WorkflowID: 8, ReportID: 1, EpisodeID: prior.ID}).Error)
		items := []*gofeed.Item{{Title: "older", GUID: "older", PublishedParsed: &older}}
		cfg := EpisodeSyncConfig{Mode: SyncModeFull, WorkflowRules: &models.RulesConfig{MaxResults: 1}, TimeRangeEnd: &at}
		for _, tc := range []struct {
			workflow uint
			created  int
		}{{9, 0}, {8, 1}, {8, 0}} {
			cfg.OfficialWorkflowID = tc.workflow
			result, err := service.syncPodcastEpisodeItems(&p, items, cfg)
			require.NoError(t, err)
			require.Equal(t, tc.created, result.Created)
		}
	})
}

func TestFallbackIdentityDoesNotTransferConflictingAudio(t *testing.T) {
	db := setupTestDB(t)
	s := &Service{db: db}
	p := models.Podcast{Title: "Show", XYZID: "same-audit", FeedURL: "https://example.invalid/rss", Link: "https://example.invalid/home", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	source := func(url string) *gofeed.Item {
		return &gofeed.Item{Title: "Weekly edition", Link: p.Link, PublishedParsed: &at, Enclosures: []*gofeed.Enclosure{{URL: url}}}
	}
	old := s.convertGofeedItemToEpisode(&p, source("https://cdn.example.invalid/first.mp3?s=old"))
	old.Notes = "personal"
	require.NoError(t, db.Create(old).Error)
	cfg := EpisodeSyncConfig{Mode: SyncModeFull, UpdateExisting: true}
	first := source("https://cdn.example.invalid/first.mp3?s=new")
	result, err := s.syncPodcastEpisodeItems(&p, []*gofeed.Item{first}, cfg)
	require.NoError(t, err)
	require.Equal(t, 1, result.Updated)
	other := source("https://cdn.example.invalid/unrelated.mp3?s=one")
	for _, items := range [][]*gofeed.Item{{other}, {other, first}, {first, other}} {
		got, err := s.syncPodcastEpisodeItems(&p, items, cfg)
		require.NoError(t, err)
		require.Equal(t, 1, got.Conflicts)
		require.Zero(t, got.Updated)
		require.Zero(t, got.Created)
		var rows []models.Episode
		require.NoError(t, db.Find(&rows).Error)
		require.Len(t, rows, 1)
		require.Equal(t, old.ID, rows[0].ID)
		require.Equal(t, old.GUID, rows[0].GUID)
		require.Equal(t, "personal", rows[0].Notes)
		require.Equal(t, first.Enclosures[0].URL, rows[0].MediumURL)
	}
}

func TestDistinctPublisherEpisodesShareNumberAndInstant(t *testing.T) {
	for _, single := range []bool{true, false} {
		t.Run(fmt.Sprintf("one_batch_%t", single), func(t *testing.T) {
			db := setupTestDB(t)
			svc := &Service{db: db}
			show := models.Podcast{Title: "同一节目", XYZID: "600000000000000000000001", FeedURL: "https://fixture.invalid/rss", IsSubscribed: true}
			require.NoError(t, db.Create(&show).Error)
			at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
			items := []*gofeed.Item{}
			for i, half := range []string{"上", "下"} {
				key := fmt.Sprintf("69000000000000000000000%d", i)
				items = append(items, &gofeed.Item{
					Title: "第229期 访谈" + half, GUID: key, PublishedParsed: &at,
					Link:       "https://www.xiaoyuzhoufm.com/episode/" + key,
					Enclosures: []*gofeed.Enclosure{{URL: fmt.Sprintf("https://media.fixture.invalid/%d.mp3", i)}},
				})
			}
			result := EpisodeSyncResult{}
			save := func(batch ...*gofeed.Item) {
				require.NoError(t, svc.syncEpisodeWindow(t.Context(), &show, batch, EpisodeSyncConfig{UpdateExisting: true, UsePublicEpisodeList: true}, &result))
			}
			if single {
				save(items...)
			} else {
				save(items[1])
				save(items[0])
			}
			require.Equal(t, 2, result.Created)
			var rows []models.Episode
			require.NoError(t, db.Order("guid").Find(&rows).Error)
			require.Len(t, rows, 2)
			for i, row := range rows {
				require.Equal(t, items[i].GUID, row.GUID)
				require.Equal(t, items[i].Title, row.Title)
				require.Equal(t, items[i].Enclosures[0].URL, row.MediumURL)
				require.NoError(t, db.Model(&row).Update("notes", row.Title).Error)
			}
			save(items[1], items[0])
			// A verified alternate can assign its own GUID to both releases.
			// The exact episode links still point to their original public IDs.
			for i, item := range items {
				alias := *item
				alias.GUID = fmt.Sprintf("alternate-%d", i)
				save(&alias)
			}
			// A source with only a show page and no verifiable single-episode
			// identifier cannot choose either part by issue number.
			weak := *items[0]
			weak.GUID = "unverified"
			weak.Link = "https://fixture.invalid/episodes"
			save(&weak)
			require.Equal(t, 1, result.Conflicts)
			require.Equal(t, 2, result.Created)
			var got []models.Episode
			require.NoError(t, db.Order("guid").Find(&got).Error)
			require.Len(t, got, 2)
			for i, row := range got {
				require.Equal(t, rows[i].ID, row.ID)
				require.Equal(t, rows[i].Title, row.Notes)
			}
		})
	}
}

func TestPublisherEvidenceForNumberedEpisode(t *testing.T) {
	const a = "690000000000000000000011"
	const b = "690000000000000000000012"
	const site = "https://www.xiaoyuzhoufm.com/episode/"
	prior := models.Episode{GUID: a}
	item := &gofeed.Item{GUID: b}
	got, ambiguous := numberedEpisodeMatch([]models.Episode{prior}, item)
	require.NotNil(t, got, "an unrelated service may use 24-digit GUIDs")
	require.False(t, ambiguous)
	prior.Link = site + a
	item.GUID = site + b
	got, ambiguous = numberedEpisodeMatch([]models.Episode{prior}, item)
	require.Nil(t, got)
	require.False(t, ambiguous)
	// A recognized URL is stronger than a source-specific GUID.
	item.Link = site + a + "?tracking=remove"
	got, ambiguous = numberedEpisodeMatch([]models.Episode{prior}, item)
	require.NotNil(t, got)
	require.False(t, ambiguous)
	got, ambiguous = numberedEpisodeMatch([]models.Episode{prior, prior}, item)
	require.Nil(t, got)
	require.True(t, ambiguous)
}

func TestRecoveryRespectsDistinctPublicIDsDespiteReusedAudio(t *testing.T) {
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	const link = "https://www.xiaoyuzhoufm.com/episode/"
	prior := models.Episode{PodcastID: 11, GUID: "rss-original", Link: link + "690000000000000000000011", Title: "第229期 特辑", PublishedDate: at, MediumURL: "https://media.fixture.invalid/clip.mp3"}
	next := prior
	next.GUID = "rss-additional"
	next.Link = link + "690000000000000000000012"
	entry := &gofeed.Item{GUID: next.GUID, Link: next.Link}
	require.False(t, existingRecoveryEpisode(entry, &next, []models.Episode{prior}))
	entry.Link = prior.Link
	require.True(t, existingRecoveryEpisode(entry, &next, []models.Episode{prior}))
}

func TestNumberedEpisodeFromAlternativeUsesActualSource(t *testing.T) {
	db := setupTestDB(t)
	svc := &Service{db: db}
	const showID = "600000000000000000000001"
	show := models.Podcast{Title: "原订阅", XYZID: showID, FeedURL: "https://feed.xyzfm.space/fixture", Link: "https://www.xiaoyuzhoufm.com/podcast/" + showID, IsSubscribed: true}
	require.NoError(t, db.Create(&show).Error)
	require.NotEmpty(t, xiaoyuzhouSubscribedPodcastID(&show))
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	const id = "690000000000000000000011"
	prior := models.Episode{PodcastID: show.ID, GUID: id, Title: "第229期 访谈", Link: "https://www.xiaoyuzhoufm.com/episode/" + id, PublishedDate: at, Notes: "旧编号笔记"}
	require.NoError(t, db.Create(&prior).Error)
	other := &gofeed.Item{Title: prior.Title, GUID: "abc123000000000000000001", Link: "https://fixture.invalid/edition/229", PublishedParsed: &at, Enclosures: []*gofeed.Enclosure{{URL: "https://fixture.invalid/alt.mp3"}}}
	result := EpisodeSyncResult{}
	require.NoError(t, svc.syncEpisodeWindow(t.Context(), &show, []*gofeed.Item{other}, EpisodeSyncConfig{UsePublicEpisodeList: true}, &result))
	require.Zero(t, result.Created)
	require.Equal(t, 1, result.Skipped)
	var episode models.Episode
	require.NoError(t, db.First(&episode, prior.ID).Error)
	require.Equal(t, id, episode.GUID)
	require.Equal(t, prior.Notes, episode.Notes)
}

func TestDistinctPublicLinksWithoutFeedGUID(t *testing.T) {
	for _, mode := range []string{"one batch", "separate batches", "old import", "same audio"} {
		t.Run(mode, func(t *testing.T) {
			db := setupTestDB(t)
			svc := &Service{db: db}
			show := models.Podcast{Title: "同名访谈", XYZID: "600000000000000000000001", FeedURL: "https://fixture.invalid/show", IsSubscribed: true}
			require.NoError(t, db.Create(&show).Error)
			at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
			var items []*gofeed.Item
			for i := 0; i < 2; i++ {
				audio := fmt.Sprintf("https://media.fixture.invalid/%d.mp3", i)
				if mode == "same audio" {
					audio = "https://media.fixture.invalid/share.mp3"
				}
				items = append(items, &gofeed.Item{Title: "每周访谈", PublishedParsed: &at,
					Link:       fmt.Sprintf("https://www.xiaoyuzhoufm.com/episode/69000000000000000000000%d", i),
					Enclosures: []*gofeed.Enclosure{{URL: audio}}})
			}
			merged := mergePublicListWithAlternative(&feed.FetchResult{NewItems: items[:1]}, &feed.FetchResult{NewItems: items[1:]})
			require.Len(t, merged.NewItems, 2)
			var original uint
			if mode == "old import" {
				row := svc.convertGofeedItemToEpisode(&show, items[0])
				row.GUID = generateHashID(fmt.Sprintf("feed:%d:%d:%s", show.ID, at.UnixNano(), row.Title))
				row.Link = items[0].Link
				row.Notes = "第一集的备注"
				require.NoError(t, db.Create(row).Error)
				original = row.ID
			}
			save := func(batch ...*gofeed.Item) {
				t.Helper()
				result, err := svc.syncPodcastEpisodeItems(&show, batch, EpisodeSyncConfig{Mode: SyncModeFull, UpdateExisting: true})
				require.NoError(t, err)
				require.Zero(t, result.Conflicts)
			}
			if mode == "separate batches" {
				save(items[0])
				save(items[1])
			} else {
				save(items[1], items[0])
			}
			for pass := 0; pass < 2; pass++ {
				var rows []models.Episode
				require.NoError(t, db.Order("link").Find(&rows).Error)
				require.Len(t, rows, 2)
				for i, row := range rows {
					require.Equal(t, xiaoyuzhouEpisodePathSegment(items[i].Link), xiaoyuzhouEpisodePathSegment(row.Link))
					require.Equal(t, items[i].Enclosures[0].URL, row.MediumURL)
					if i == 0 && original != 0 {
						require.Equal(t, original, row.ID)
						require.Equal(t, "第一集的备注", row.Notes)
					}
					if pass == 0 {
						require.NoError(t, db.Model(&row).Update("notes", xiaoyuzhouEpisodePathSegment(row.Link)).Error)
					} else {
						require.Equal(t, xiaoyuzhouEpisodePathSegment(row.Link), row.Notes)
					}
				}
				if pass == 0 {
					original = 0
					items[0].Link += "?utm_source=retry"
					items[1].Link += "?utm_source=retry"
					save(items[0], items[1])
					// A retry without either public ID cannot choose one of the two notes.
					noLink := *items[0]
					noLink.Link = ""
					noLink.Description = "不能凭节目名挂到任意一集"
					conflict, err := svc.syncPodcastEpisodeItems(&show, []*gofeed.Item{&noLink}, EpisodeSyncConfig{Mode: SyncModeFull, UpdateExisting: true})
					require.NoError(t, err)
					require.Equal(t, 1, conflict.Conflicts)
					require.Zero(t, conflict.Created)
					require.Zero(t, conflict.Updated)
				}
			}
		})
	}
}

func TestPublicEpisodeMissingLinkOnRetry(t *testing.T) {
	db := setupTestDB(t)
	svc := &Service{db: db}
	show := models.Podcast{Title: "每周", XYZID: "600000000000000000000001", FeedURL: "https://fixture.invalid/show", IsSubscribed: true}
	require.NoError(t, db.Create(&show).Error)
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	const link = "https://www.xiaoyuzhoufm.com/episode/690000000000000000000001"
	item := &gofeed.Item{Title: "每周访谈", PublishedParsed: &at, Link: link, Enclosures: []*gofeed.Enclosure{{URL: "https://media.fixture.invalid/interview.mp3"}}}
	save := func() {
		t.Helper()
		_, err := svc.syncPodcastEpisodeItems(&show, []*gofeed.Item{item}, EpisodeSyncConfig{Mode: SyncModeFull, UpdateExisting: true})
		require.NoError(t, err)
	}
	save()
	var first models.Episode
	require.NoError(t, db.First(&first).Error)
	require.NoError(t, db.Model(&first).Update("notes", "我的原稿").Error)
	item.Link = ""
	item.Description = "节目补充说明"
	save()
	save()
	var rows []models.Episode
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, first.ID, rows[0].ID)
	require.Equal(t, first.GUID, rows[0].GUID)
	require.Equal(t, link, rows[0].Link)
	require.Equal(t, "我的原稿", rows[0].Notes)
	require.Equal(t, item.Description, rows[0].ShowNotes)
}
