package sync

import (
	"testing"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"

	"github.com/mmcdole/gofeed"
	ext "github.com/mmcdole/gofeed/extensions"
	"github.com/stretchr/testify/require"
)

func TestXiaoyuzhouPublicListPreservesBackfillAndPrimaryCursor(t *testing.T) {
	db := setupTestDB(t)
	service := &Service{db: db}
	oldDate := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	cursor := oldDate.Add(-time.Hour)
	nextDate := oldDate.Add(48 * time.Hour)
	podcast := models.Podcast{
		Title: "Sample", XYZID: "temp_opml_1", IsSubscribed: true,
		FeedURL:           "https://feed.xyzfm.space/n67ujl39p8xq",
		Link:              "https://www.xiaoyuzhoufm.com/podcast/5e285856418a84a04627b7be",
		LastEpisodeSyncAt: &cursor, LastFetchedAt: &cursor,
	}
	require.NoError(t, db.Create(&podcast).Error)
	existing := models.Episode{
		PodcastID: podcast.ID, GUID: "xmly_track_1035245481",
		Title:         "东观西望丨从苏格兰格纹到日本和服，英日两国如何把传统布料做成现代生意？",
		PublishedDate: oldDate, Duration: 3544, Notes: "my notes", MyRate: 5, CollectionOnly: true,
		Link: "https://www.ximalaya.com/sound/1035245481", MediumURL: "https://example.org/old.m4a",
	}
	require.NoError(t, db.Create(&existing).Error)
	triage := models.EpisodeTriageDecision{EpisodeID: existing.ID, State: models.TriageStateShortlisted}
	require.NoError(t, db.Create(&triage).Error)
	olded := &gofeed.Item{
		Title: "东观西望丨14. 从苏格兰格纹到和服，英日两国如何把传统布料做成现代生意？",
		GUID:  "6b02d7816f7bbb70cd593795", Link: "https://www.xiaoyuzhoufm.com/episode/6b02d7816f7bbb70cd593795",
		PublishedParsed: &oldDate, ITunesExt: &ext.ITunesItemExtension{Duration: "3544"},
		Enclosures: []*gofeed.Enclosure{{URL: "https://media.xyzcdn.net/old.m4a", Type: "audio/mp4"}},
	}
	fresh := &gofeed.Item{
		Title: "A new episode", GUID: "6b02d28377e5b18a33310446",
		Link: "https://www.xiaoyuzhoufm.com/episode/6b02d28377e5b18a33310446", PublishedParsed: &nextDate,
		Enclosures: []*gofeed.Enclosure{{URL: "https://media.xyzcdn.net/new.m4a", Type: "audio/mp4"}},
	}

	missing, err := service.missingPublicEpisodes(t.Context(), &podcast, []*gofeed.Item{fresh, olded})
	require.NoError(t, err)
	require.Equal(t, []*gofeed.Item{fresh}, missing)
	config := EpisodeSyncConfig{preservePrimaryCursor: true}
	result, err := service.syncPodcastEpisodeItemsWithContext(t.Context(), &podcast, missing, config, false, nil)
	require.NoError(t, err)
	require.Equal(t, 1, result.Created)

	missing, err = service.missingPublicEpisodes(t.Context(), &podcast, []*gofeed.Item{fresh, olded})
	require.NoError(t, err)
	require.Empty(t, missing)
	result, err = service.syncPodcastEpisodeItemsWithContext(t.Context(), &podcast, missing, config, false, nil)
	require.NoError(t, err)
	require.Zero(t, result.Created)

	var promoted models.Episode
	require.NoError(t, db.First(&promoted, existing.ID).Error)
	require.False(t, promoted.CollectionOnly)
	require.Nil(t, promoted.FetchedAt)
	require.NoError(t, db.Model(&promoted).UpdateColumn("collection_only", true).Error)

	// If RSS resumes with the original GUID, keep the cross-platform backfill.
	rssConfig := EpisodeSyncConfig{UsePublicEpisodeList: true, UpdateExisting: true}
	rssResult := &EpisodeSyncResult{}
	require.NoError(t, service.syncEpisodeWindow(t.Context(), &podcast, []*gofeed.Item{olded}, rssConfig, rssResult))
	require.Zero(t, rssResult.Created)
	require.Equal(t, 1, rssResult.Skipped)

	// A verified alternate RSS can expose the public item under its own ID.
	altFresh := *fresh
	altFresh.GUID = "alternate-new"
	altFresh.Link = "https://example.org/new"
	altFresh.Enclosures = []*gofeed.Enclosure{{URL: "https://example.org/alternate-new.m4a", Type: "audio/mp4"}}
	altRSSResult := &EpisodeSyncResult{}
	require.NoError(t, service.syncEpisodeWindow(t.Context(), &podcast, []*gofeed.Item{&altFresh}, rssConfig, altRSSResult))
	require.Zero(t, altRSSResult.Created)
	require.Equal(t, 1, altRSSResult.Skipped)

	var stored models.Podcast
	require.NoError(t, db.First(&stored, podcast.ID).Error)
	require.Equal(t, podcast.FeedURL, stored.FeedURL)
	require.Equal(t, podcast.Link, stored.Link)
	require.True(t, stored.IsSubscribed)
	require.True(t, cursor.Equal(*stored.LastEpisodeSyncAt))
	require.True(t, cursor.Equal(*stored.LastFetchedAt))
	require.Equal(t, 2, stored.EpisodeCount)

	var storedEpisode models.Episode
	require.NoError(t, db.First(&storedEpisode, existing.ID).Error)
	require.Equal(t, existing.GUID, storedEpisode.GUID)
	require.Equal(t, existing.Notes, storedEpisode.Notes)
	require.Equal(t, existing.MyRate, storedEpisode.MyRate)
	require.False(t, storedEpisode.CollectionOnly)
	var storedTriage models.EpisodeTriageDecision
	require.NoError(t, db.First(&storedTriage, triage.ID).Error)
	require.Equal(t, triage.State, storedTriage.State)
}

func TestRecoveredXiaoyuzhouRSSReusesCreditedCoProduction(t *testing.T) {
	db := setupTestDB(t)
	service := &Service{db: db}
	show := models.Podcast{
		Title: "Partner", XYZID: "62694abdb221dd5908417d1e",
		FeedURL: "https://feed.xyzfm.space/jl8739ky8w9j",
	}
	publisher := models.Podcast{
		Title: "Publisher", XYZID: "6543750424e7ad2107e8b0b5",
		FeedURL: "https://feed.xyzfm.space/lulbgftcj6vw",
	}
	require.NoError(t, db.Create(&show).Error)
	require.NoError(t, db.Create(&publisher).Error)
	const episodeID = "6b0747fad234c4df10071d7a"
	require.NoError(t, db.Create(&models.Episode{PodcastID: publisher.ID, GUID: episodeID, Title: "Original"}).Error)
	local := models.Episode{
		PodcastID: show.ID, GUID: feed.XiaoyuzhouCoProductionGUID(show.XYZID, episodeID), Title: "Our copy", Notes: "Keep",
	}
	require.NoError(t, db.Create(&local).Error)
	rssItem := &gofeed.Item{GUID: episodeID, Link: "https://www.xiaoyuzhoufm.com/episode/" + episodeID, Title: "RSS copy"}
	// 条目无发布日期：日常 7 天窗口不处理缺日期条目（#605），身份复用
	// 语义在全量（补录）路径上验证。
	fullConfig := DefaultEpisodeSyncConfig
	fullConfig.Mode = SyncModeFull
	result, err := service.syncPodcastEpisodeItems(&show, []*gofeed.Item{rssItem}, fullConfig)
	require.NoError(t, err)
	require.Zero(t, result.Created)
	require.Equal(t, 1, result.Skipped)
	var stored models.Episode
	require.NoError(t, db.First(&stored, local.ID).Error)
	require.Equal(t, local.Notes, stored.Notes)
	require.Equal(t, local.Title, stored.Title)
}

func TestPublicFallbackRequiresEpisodeVerifiedBindingForDifferentPrimary(t *testing.T) {
	db := setupTestDB(t)
	service := &Service{db: db}
	const publicID = "5e285856418a84a04627b7be"
	podcast := models.Podcast{Title: "Sample", FeedURL: "https://example.com/sample.xml", ITunesID: "1234"}
	require.NoError(t, db.Create(&podcast).Error)
	identity := alternativeIdentity{itunesID: 1234}
	publicURL := "https://www.xiaoyuzhoufm.com/podcast/" + publicID
	require.Empty(t, service.publicFallbackID(t.Context(), &podcast))
	require.NoError(t, saveAlternative(db, &podcast, identity, models.AlternativeCacheVerified, publicURL, feed.IdentityVerificationVerifiedMetadata, ""))
	require.Empty(t, service.publicFallbackID(t.Context(), &podcast))
	require.NoError(t, saveAlternative(db, &podcast, identity, models.AlternativeCacheVerified, publicURL, feed.IdentityVerificationVerifiedEpisode, ""))
	require.Equal(t, publicID, service.publicFallbackID(t.Context(), &podcast))
	podcast.FeedURL = "https://example.com/a-different.xml"
	require.Empty(t, service.publicFallbackID(t.Context(), &podcast))
}
