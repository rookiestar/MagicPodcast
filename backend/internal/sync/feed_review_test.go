package sync

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/opml"
	"magicpodcast/internal/podcastindex"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
)

func TestImportedPendingSubscriptionDiscoversAfterCatalogUpdateAndRechecksFailedSource(t *testing.T) {
	primary := newImportTestServer(t, http.StatusForbidden, nil)
	main := primary.URL + "/rss"
	const old = "https://publisher.example.com/original.xml"
	const replacement = "https://publisher.example.com/replacement.xml"
	primaryRow := alternativeIndexRow{
		id: 1, title: "测试节目", author: "作者", feedURL: main, itunesID: 7788, status: 403,
	}
	makeCatalog := func(address string) string {
		rows := []alternativeIndexRow{primaryRow}
		if address != "" {
			rows = append(rows, alternativeIndexRow{
				id: 2, title: "测试节目", author: "作者", feedURL: address, itunesID: 7788, status: 200,
			})
		}
		return createAlternativeIndexFixture(t, rows)
	}
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastFeedReview{}))
	s, err := NewServiceWithFeedCoordinator(db, makeCatalog(""), newAlternativeCoordinator(main))
	require.NoError(t, err)
	defer s.Close()
	s.applyRetryPolicy(feed.RetryPolicy{})
	down := false
	s.fetchPublicAlternative = func(_ context.Context, url string) (*feed.FetchResult, error) {
		if url == old && down {
			return &feed.FetchResult{Access: feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryAccessDenied}}, errors.New("403")
		}
		return &feed.FetchResult{Feed: &gofeed.Feed{Title: primaryRow.title}}, nil
	}

	outline := opml.Outline{Title: primaryRow.title, XMLURL: main}
	for range 2 {
		result, err := s.ImportOPMLOutlinesFromPodcastIndexOnly([]opml.Outline{outline}, &progressReporter{})
		require.NoError(t, err)
		require.Len(t, result.Entries, 1)
		require.Equal(t, ImportOutcomePending, result.Entries[0].Outcome)
	}
	var show models.Podcast
	require.NoError(t, db.Where("feed_url = ?", main).First(&show).Error)
	var queueCount int64
	require.NoError(t, db.Model(&models.PodcastFeedReview{}).Count(&queueCount).Error)
	require.EqualValues(t, 1, queueCount)

	s.runFeedReviews(t.Context())
	var review models.PodcastFeedReview
	require.NoError(t, db.First(&review, show.ID).Error)
	firstRevision := review.CatalogRevision
	require.NotEmpty(t, firstRevision)
	require.Equal(t, "no_candidates", review.Outcome)
	require.Nil(t, review.CheckAfter)

	openCatalog := func(path string) {
		require.NoError(t, s.podcastIndexQuery.Close())
		var err error
		s.podcastIndexQuery, err = podcastindex.NewQuery(path)
		require.NoError(t, err)
	}
	openCatalog(makeCatalog(old))
	s.runFeedReviews(t.Context())
	require.NoError(t, db.First(&review, show.ID).Error)
	require.NotEqual(t, firstRevision, review.CatalogRevision)
	require.Equal(t, feed.UserAgentGateFeedFingerprint(old), review.AlternativeKey)

	down = true
	start := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	for _, cycle := range []time.Time{start, start, start.Add(time.Minute)} {
		cycleContext := WithScheduledFeedCycle(t.Context(), cycle)
		result, fetchErr := s.fetchPublicAlternative(cycleContext, old)
		s.observeAlternative(cycleContext, show.ID, old, result, fetchErr)
	}
	require.NoError(t, db.First(&review, show.ID).Error)
	require.Equal(t, 2, review.AlternativeFailures)
	require.NotNil(t, review.CheckAfter)
	openCatalog(makeCatalog(replacement))
	s.runFeedReviews(t.Context())
	require.NoError(t, db.First(&review, show.ID).Error)
	require.Equal(t, feed.UserAgentGateFeedFingerprint(replacement), review.AlternativeKey)
	require.Zero(t, review.AlternativeFailures)
	var binding models.PodcastAlternativeFeed
	require.NoError(t, db.Where("podcast_id = ?", show.ID).First(&binding).Error)
	require.Equal(t, replacement, binding.AlternativeFeedURL)
	require.NoError(t, db.First(&show, show.ID).Error)
	require.Equal(t, main, show.FeedURL)
}

func TestAlternativeDiscoveryWithNameNeedsTwoDistinctEpisodes(t *testing.T) {
	db := setupTestDB(t)
	const correct = "https://publisher.example.com/verified.xml"
	const wrong = "https://publisher.example.com/unrelated.xml"
	path := createAlternativeIndexFixture(t, []alternativeIndexRow{
		{id: 1, title: "重名节目", author: "其他人", feedURL: wrong},
		{id: 2, title: "重名节目", author: "同一作者", feedURL: correct},
	})
	s, err := NewServiceWithFeedCoordinator(db, path, newAlternativeCoordinator(correct))
	require.NoError(t, err)
	defer s.Close()
	show := models.Podcast{XYZID: "discovery-fixture", Title: "重名节目", Author: "同一作者", FeedURL: "https://publisher.example.org/rss"}
	require.NoError(t, db.Create(&show).Error)
	now := time.Now().UTC()
	items := []*gofeed.Item{
		{Title: "这一集谈日常运动", PublishedParsed: &now},
		{Title: "下一集聊音乐创作", PublishedParsed: &now},
	}
	s.fetchPublicAlternative = func(_ context.Context, address string) (*feed.FetchResult, error) {
		require.Equal(t, correct, address)
		return &feed.FetchResult{Feed: &gofeed.Feed{Items: items}}, nil
	}
	identity := alternativeIdentity{title: show.Title, author: show.Author}
	for _, item := range items {
		address, _, _ := s.discoverAlternative(t.Context(), &show, identity, "")
		require.Empty(t, address)
		require.NoError(t, db.Create(&models.Episode{PodcastID: show.ID, Title: item.Title,
			GUID: item.Title, PublishedDate: now}).Error)
	}
	address, evidence, reason := s.discoverAlternative(t.Context(), &show, identity, "")
	require.Equal(t, correct, address)
	require.Equal(t, feed.IdentityVerificationVerifiedEpisode, evidence)
	require.Empty(t, reason)
}

func TestMissedFeedWindowSurvivesAndUsesOnlySubscribedShow(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastFeedReview{}))
	s, err := NewService(db, "")
	require.NoError(t, err)
	defer s.Close()
	from := time.Date(2026, 11, 14, 23, 31, 33, 0, time.UTC)
	until := from.Add(48 * time.Hour)
	cursor := from.Add(time.Hour)
	show := models.Podcast{XYZID: "629bf20356b3d7e17a71cfa1", Title: "原订阅",
		IsSubscribed: true, FeedURL: "https://feed.xyzfm.space/source", LastEpisodeSyncAt: &cursor}
	require.NoError(t, db.Create(&show).Error)

	s.queueMissedEpisodeWindow(WithMissedFeedWindow(t.Context(), from, until), &show)
	var queued models.PodcastFeedReview
	require.NoError(t, db.First(&queued, show.ID).Error)
	require.Equal(t, cursor, queued.RecoveryFrom.UTC())
	require.Equal(t, until, queued.RecoveryUntil.UTC())
	require.Equal(t, "pending", queued.RecoveryOutcome)
	require.NotNil(t, queued.RecoveryNext)

	s.queueMissedEpisodeWindow(WithMissedFeedWindow(t.Context(), from, until), &show)
	var unchanged models.PodcastFeedReview
	require.NoError(t, db.First(&unchanged, show.ID).Error)
	require.True(t, queued.RecoveryNext.Equal(*unchanged.RecoveryNext))
}

func TestDiscoveryContinuesAfterDeadStableCandidateAndRechecksNameOnlyBinding(t *testing.T) {
	db := setupTestDB(t)
	const dead = "https://publisher.example.com/old.xml"
	const reused = "https://publisher.example.com/reused.xml"
	const correct = "https://publisher.example.com/verified.xml"
	path := createAlternativeIndexFixture(t, []alternativeIndexRow{
		{id: 1, title: "重名节目", author: "同一作者", feedURL: dead, itunesID: 12},
		{id: 2, title: "重名节目", author: "同一作者", feedURL: correct},
	})
	s, err := NewServiceWithFeedCoordinator(db, path, newAlternativeCoordinator(correct))
	require.NoError(t, err)
	defer s.Close()
	show := models.Podcast{XYZID: "recheck-fixture", Title: "重名节目", Author: "同一作者", FeedURL: "https://publisher.example.org/rss"}
	require.NoError(t, db.Create(&show).Error)
	now := time.Now().UTC()
	items := []*gofeed.Item{
		{Title: "这一集谈日常运动", PublishedParsed: &now},
		{Title: "下一集聊音乐创作", PublishedParsed: &now},
	}
	for _, item := range items {
		require.NoError(t, db.Create(&models.Episode{PodcastID: show.ID, Title: item.Title,
			GUID: item.Title, PublishedDate: now}).Error)
	}
	var probed []string
	s.fetchPublicAlternative = func(_ context.Context, address string) (*feed.FetchResult, error) {
		probed = append(probed, address)
		switch address {
		case dead:
			return nil, errors.New("unavailable")
		case reused:
			return &feed.FetchResult{Feed: &gofeed.Feed{Title: show.Title}}, nil
		default:
			return &feed.FetchResult{Feed: &gofeed.Feed{Items: items}}, nil
		}
	}
	identity := alternativeIdentity{itunesID: 12, title: show.Title, author: show.Author}
	address, evidence, reason := s.discoverAlternative(t.Context(), &show, identity, reused)
	require.Equal(t, correct, address)
	require.Equal(t, feed.IdentityVerificationVerifiedEpisode, evidence)
	require.Empty(t, reason)
	require.Equal(t, []string{reused, dead, correct}, probed)
}

func TestRecoveryKeepsVerifiedPrefixWhenNextAudioTimesOut(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastFeedReview{}))
	s, err := NewService(db, "")
	require.NoError(t, err)
	defer s.Close()
	show := models.Podcast{XYZID: "recovery-fixture", Title: "恢复节目", FeedURL: "https://publisher.example.org/rss", ITunesID: "44"}
	require.NoError(t, db.Create(&show).Error)
	require.NoError(t, saveAlternative(db, &show, alternativeIdentity{itunesID: 44}, models.AlternativeCacheVerified,
		"https://publisher.example.com/verified.xml", feed.IdentityVerificationVerifiedMetadata, ""))
	now := time.Now().UTC()
	earlier := now.Add(-time.Hour)
	items := []*gofeed.Item{
		{Title: "能播放的一集", GUID: "playable-first", PublishedParsed: &now,
			Enclosures: []*gofeed.Enclosure{{URL: "https://publisher.example.com/first.mp3", Type: "audio/mpeg"}}},
		{Title: "较慢的一集", GUID: "slow-second", PublishedParsed: &earlier,
			Enclosures: []*gofeed.Enclosure{{URL: "https://publisher.example.com/slow.mp3", Type: "audio/mpeg"}}},
	}
	s.fetchPublicAlternative = func(context.Context, string) (*feed.FetchResult, error) {
		return &feed.FetchResult{Feed: &gofeed.Feed{Items: items}}, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	probe := func(ctx context.Context, url string) error {
		if url == items[1].Enclosures[0].URL {
			cancel()
			return ctx.Err()
		}
		return nil
	}
	result, err := s.RecoverPodcastEpisodeWindow(ctx, show.ID, earlier, now.Add(time.Hour), probe)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, result.Created)
	result, err = s.RecoverPodcastEpisodeWindow(t.Context(), show.ID, earlier, now.Add(time.Hour),
		func(context.Context, string) error { return nil })
	require.NoError(t, err)
	require.Equal(t, 1, result.Created)
	require.Equal(t, 1, result.Skipped)
}

func TestRejectedBindingIsSuspendedUntilEpisodeIdentityMatchesAgain(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastFeedReview{}))
	const main = "https://publisher.example.org/rss"
	const alternate = "https://publisher.example.com/alternative.xml"
	path := createAlternativeIndexFixture(t, []alternativeIndexRow{
		{id: 1, title: "同名节目", author: "作者", feedURL: main},
	})
	s, err := NewServiceWithFeedCoordinator(db, path, newAlternativeCoordinator(main))
	require.NoError(t, err)
	defer s.Close()
	show := models.Podcast{XYZID: "binding-review-fixture", Title: "同名节目", Author: "作者", FeedURL: main}
	require.NoError(t, db.Create(&show).Error)
	identity := alternativeIdentity{title: show.Title, author: show.Author}
	require.NoError(t, saveAlternative(db, &show, identity, models.AlternativeCacheVerified,
		alternate, feed.IdentityVerificationVerifiedEpisode, ""))
	now := time.Now().UTC().Add(-time.Minute)
	review := models.PodcastFeedReview{PodcastID: show.ID, CheckAfter: &now, AlternativeFailures: 2}
	require.NoError(t, db.Create(&review).Error)
	requests := 0
	var items []*gofeed.Item
	s.fetchPublicAlternative = func(_ context.Context, address string) (*feed.FetchResult, error) {
		require.Equal(t, alternate, address)
		requests++
		return &feed.FetchResult{Feed: &gofeed.Feed{Title: "同名节目", Items: items}}, nil
	}
	s.runFeedReviews(t.Context())
	current, exists := s.readMatchingAlternative(t.Context(), &show, identity)
	require.True(t, exists)
	require.Equal(t, alternate, current.AlternativeFeedURL)
	require.Equal(t, models.AlternativeCacheSuspended, current.Status)
	_, ok := s.fetchVerifiedAlternative(t.Context(), &show, now, false, nil)
	require.False(t, ok)
	require.Equal(t, 1, requests)

	for _, title := range []string{"第一集节目证据", "第二集节目证据"} {
		require.NoError(t, db.Create(&models.Episode{PodcastID: show.ID, Title: title,
			GUID: title, PublishedDate: now}).Error)
		items = append(items, &gofeed.Item{Title: title, PublishedParsed: &now})
	}
	require.NoError(t, db.Model(&review).Update("check_after", now).Error)
	s.runFeedReviews(t.Context())
	current, exists = s.readMatchingAlternative(t.Context(), &show, identity)
	require.True(t, exists)
	require.Equal(t, models.AlternativeCacheVerified, current.Status)
	_, ok = s.fetchVerifiedAlternative(t.Context(), &show, now, false, nil)
	require.True(t, ok)
}
