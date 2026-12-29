package sync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

func TestVerifiedAlternativeHistoryWithoutNumber(t *testing.T) {
	const common = "这是一段只属于当前单集的节目介绍，用来验证两个来源对同一次录音的描述。主持人先聊起凌晨出发穿过山谷的经历，接着回忆傍晚回到营地搭帐篷的过程，最后谈到如何在雨天准备下一次远行。"
	const conversation = "在清晨和傍晚之间，两个人沿着河道走到接近入海口的小镇，一路访问经营客栈的居民，询问他们怎么在潮起潮落的时候挑选船只靠岸的位置，为什么起初决定在这里住下来。" + "这一段对话包含他们准备登上渡船和选择返程路线的判断，也谈到了小镇中其他居民对旱季水流的担心和夏季暴雨频发时人们面对危险通常会有哪些准备。" + "一位来到这里八年的厨师回顾了他在不同店铺尝试烹饪新鲜鱼类的过程，讨论不同季节的水温、鱼群迁移和渔民出海安排会如何影响菜式和采购周期。" + "傍晚的路程里，主持人决定先去寻找口述历史中那座改建了三次的石桥，再看看曾经两代人居住过的老房子，以及道路尽头新修的车站和学校。"
	body := `<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel><title>稳定节目</title><description>archive</description>
 <item><title>山谷访谈</title><guid>mirror-key</guid><pubDate>Mon, 18 May 2026 23:00:00 GMT</pubDate><itunes:duration>01:00:00</itunes:duration><description>渠道说明：` + common + `</description><enclosure url="https://example.org/other.aac" type="audio/aac" length="12345"/></item>
 <item><title>山谷访谈</title><guid>new-recording</guid><pubDate>Mon, 18 May 2026 23:00:00 GMT</pubDate><itunes:duration>01:01:00</itunes:duration><description>另一场访谈</description><enclosure url="https://example.org/next.aac" type="audio/aac" length="23456"/></item>
 <item><title>山谷访谈</title><guid>other-id</guid><link>https://www.xiaoyuzhoufm.com/episode/6a0b0f8f1b7bd50295623a92</link><pubDate>Mon, 18 May 2026 23:00:00 GMT</pubDate><itunes:duration>01:00:00</itunes:duration><description>渠道说明：` + common + `</description><enclosure url="https://example.org/other-id.aac" type="audio/aac" length="44444"/></item>
 <item><title>河道尽头的船只和小镇</title><guid>alternate-drift</guid><pubDate>Mon, 18 May 2026 20:55:55 GMT</pubDate><itunes:duration>01:03:39</itunes:duration><description>` + conversation + `</description><enclosure url="https://example.org/alternate.mp3" type="audio/mpeg" length="1151"/></item>
 <item><title>河道尽头的船只和小镇</title><guid>next-day</guid><pubDate>Tue, 19 May 2026 20:55:55 GMT</pubDate><itunes:duration>01:03:39</itunes:duration><description>` + conversation + `</description><enclosure url="https://example.org/tomorrow.mp3" type="audio/mpeg" length="1841"/></item>
 </channel></rss>`
	source, err := gofeed.NewParser().Parse(strings.NewReader(body))
	require.NoError(t, err)
	primary := newImportTestServer(t, http.StatusForbidden, nil)
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastFeedReview{}))
	service, err := NewServiceWithFeedCoordinator(db, "", newAlternativeCoordinator(primary.URL))
	require.NoError(t, err)
	defer service.Close()
	podcast := &models.Podcast{XYZID: "archive-fixture", Title: "稳定节目", FeedURL: primary.URL + "/rss", ITunesID: "654"}
	require.NoError(t, db.Create(podcast).Error)
	const mirror = "https://publisher.example.com/verified.xml"
	require.NoError(t, saveAlternative(db, podcast, alternativeIdentity{itunesID: 654}, models.AlternativeCacheVerified,
		mirror, feed.IdentityVerificationVerifiedMetadata, ""))
	service.fetchPublicAlternative = func(_ context.Context, address string) (*feed.FetchResult, error) {
		require.Equal(t, mirror, address)
		return &feed.FetchResult{Feed: source}, nil
	}
	prior := models.Episode{
		PodcastID:     podcast.ID,
		GUID:          "6a0b0f8f1b7bd50295623a91",
		Link:          "https://www.xiaoyuzhoufm.com/episode/6a0b0f8f1b7bd50295623a91",
		Title:         "山谷访谈",
		MediumURL:     "https://example.org/original.mp3",
		PublishedDate: time.Date(2026, 5, 18, 23, 0, 0, 0, time.UTC),
		Duration:      3600,
		Notes:         "原备注",
		ShowNotes:     "<p>" + common + "</p>节目主页",
	}
	require.NoError(t, db.Create(&prior).Error)
	old := models.Episode{
		PodcastID: podcast.ID, GUID: "710b0f8f1b7bd50295623a92",
		Link:  "https://www.xiaoyuzhoufm.com/episode/710b0f8f1b7bd50295623a92",
		Title: "219. 河道尽头的船只和小镇", EpisodeNo: "219",
		MediumURL:     "https://example.org/initial.mp3",
		PublishedDate: time.Date(2026, 5, 18, 21, 0, 0, 0, time.UTC), Duration: 3819,
		ShowNotes: "平台说明<p>" + conversation + "</p>后记", Notes: "原来那条的笔记",
	}
	require.NoError(t, db.Create(&old).Error)
	for round, want := range []int{3, 0} {
		cfg := DefaultEpisodeSyncConfig
		cfg.Mode = SyncModeFull
		cfg.historyImport = true
		cfg.UpdateExisting = true
		result, err := service.SyncPodcastEpisodesWithContext(t.Context(), podcast.ID, &progressReporter{}, cfg)
		require.NoError(t, err)
		require.Equal(t, feed.AccessSourceAlternative, result.FeedAccess.SourceType)
		require.Equal(t, want, result.Created, "round %d", round)
		require.Equal(t, 2, result.Conflicts)
		require.Zero(t, result.Errors)
		var episodes []models.Episode
		require.NoError(t, db.Order("id").Find(&episodes).Error)
		require.Len(t, episodes, 5)
		require.Equal(t, prior.ID, episodes[0].ID)
		require.Equal(t, prior.ShowNotes, episodes[0].ShowNotes)
		require.Equal(t, prior.Notes, episodes[0].Notes)
		require.Equal(t, prior.GUID, episodes[0].GUID)
		require.Equal(t, prior.MediumURL, episodes[0].MediumURL)
		require.Equal(t, old.ID, episodes[1].ID)
		require.Equal(t, old.GUID, episodes[1].GUID)
		require.Equal(t, old.Notes, episodes[1].Notes)
		require.True(t, old.PublishedDate.Equal(episodes[1].PublishedDate))
		require.Equal(t, old.Title, episodes[1].Title)
		require.Equal(t, old.Link, episodes[1].Link)
		require.ElementsMatch(t, []string{"new-recording", "other-id", "next-day"}, []string{episodes[2].GUID, episodes[3].GUID, episodes[4].GUID})
	}
}

func TestPrimaryRecoveryAfterVerifiedMirrorWithPublicationSkew(t *testing.T) {
	const conversation = "在清晨和傍晚之间，两个人沿着河道走到接近入海口的小镇，一路访问经营客栈的居民，询问他们怎么在潮起潮落的时候挑选船只靠岸的位置，为什么起初决定在这里住下来。" + "这一段对话包含他们准备登上渡船和选择返程路线的判断，也谈到了小镇中其他居民对旱季水流的担心和夏季暴雨频发时人们面对危险通常会有哪些准备。" + "一位来到这里八年的厨师回顾了他在不同店铺尝试烹饪新鲜鱼类的过程，讨论不同季节的水温、鱼群迁移和渔民出海安排会如何影响菜式和采购周期。" + "傍晚的路程里，主持人决定先去寻找口述历史中那座改建了三次的石桥，再看看曾经两代人居住过的老房子，以及道路尽头新修的车站和学校。"
	rss := func(label, tag, link, stamp string) string {
		return fmt.Sprintf(`<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel><title>稳定节目</title><description>test</description><item><title>%s</title><guid>%s</guid><link>%s</link><pubDate>%s</pubDate><itunes:duration>01:03:39</itunes:duration><description>%s</description><enclosure url="https://cdn.example.org/%s.mp3" type="audio/mpeg" length="1701"/></item></channel></rss>`, label, tag, link, stamp, conversation, tag)
	}
	const mainID = "6a0b0f8f1b7bd50295623a91"
	canonical := rss("219. 河道尽头的船只和小镇", mainID, "https://www.xiaoyuzhoufm.com/episode/"+mainID, "Mon, 18 May 2026 21:00:00 GMT")
	mirrorBody := rss("河道尽头的船只和小镇", "backup-52", "https://feed.example.org/items/52", "Mon, 18 May 2026 20:55:55 GMT")
	source, err := gofeed.NewParser().Parse(strings.NewReader(mirrorBody))
	require.NoError(t, err)
	var attempts atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFoundSync(w, r) {
			return
		}
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, canonical)
	}))
	t.Cleanup(primary.Close)
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastFeedReview{}))
	saved := feed.NewMemorySnapshotStore(feed.LastGoodStoreConfig{})
	buildCoordinator := func() *feed.Coordinator {
		return feed.NewCoordinator(feed.CoordinatorConfig{LastGoodStore: saved, DomainPolicies: map[string]feed.DomainPolicy{
			feed.TargetDomain(primary.URL): {MaxConcurrency: 1, MinRefreshInterval: 5 * time.Minute},
		}})
	}
	coordinator := buildCoordinator()
	service, err := NewServiceWithFeedCoordinator(db, "", coordinator)
	require.NoError(t, err)
	defer service.Close()
	podcast := &models.Podcast{XYZID: "archive-fixture", Title: "稳定节目", FeedURL: primary.URL + "/rss", ITunesID: "654"}
	require.NoError(t, db.Create(podcast).Error)
	const mirror = "https://publisher.example.com/verified.xml"
	require.NoError(t, saveAlternative(db, podcast, alternativeIdentity{itunesID: 654}, models.AlternativeCacheVerified,
		mirror, feed.IdentityVerificationVerifiedMetadata, ""))
	service.fetchPublicAlternative = func(_ context.Context, address string) (*feed.FetchResult, error) {
		require.Equal(t, mirror, address)
		require.NoError(t, saved.Save(feed.FeedSnapshot{FeedURL: mirror, RawContent: []byte(mirrorBody), SourceAtCapture: string(feed.AccessSourceAlternative)}))
		return &feed.FetchResult{Feed: source}, nil
	}

	cfg := DefaultEpisodeSyncConfig
	cfg.Mode = SyncModeFull
	cfg.UpdateExisting = true
	first, err := service.SyncPodcastEpisodesWithContext(t.Context(), podcast.ID, &progressReporter{}, cfg)
	require.NoError(t, err)
	require.Equal(t, feed.AccessSourceAlternative, first.FeedAccess.SourceType)
	require.Equal(t, 1, first.Created)
	var old models.Episode
	require.NoError(t, db.Where("podcast_id=?", podcast.ID).First(&old).Error)
	require.NoError(t, db.Model(&old).Update("notes", "已写笔记").Error)
	require.NotEmpty(t, old.ShowNotes)
	require.Equal(t, 3819, old.Duration)
	require.Equal(t, "backup-52", old.GUID)
	require.Equal(t, "https://cdn.example.org/backup-52.mp3", old.MediumURL)

	// 重新创建服务。来源证明保存在抓取快照中，不依赖第一次同步的内存结果。
	renewed := buildCoordinator()
	restored, err := NewServiceWithFeedCoordinator(db, "", renewed)
	require.NoError(t, err)
	defer restored.Close()
	restarted, err := NewServiceWithFeedCoordinator(db, "", buildCoordinator())
	require.NoError(t, err)
	defer restarted.Close()
	tests := []struct {
		svc  *Service
		want feed.AccessSource
	}{
		{restored, feed.AccessSourcePrimary},
		{restored, feed.AccessSourceSharedCache},
		{restarted, feed.AccessSourceLocalCache},
	}
	for _, tc := range tests {
		next, err := tc.svc.SyncPodcastEpisodesWithContext(t.Context(), podcast.ID, &progressReporter{}, cfg)
		require.NoError(t, err)
		require.Equal(t, tc.want, next.FeedAccess.SourceType)
		require.Zero(t, next.Created)
		require.Equal(t, 1, next.Conflicts)
		var kept []models.Episode
		require.NoError(t, db.Where("podcast_id=?", podcast.ID).Find(&kept).Error)
		require.Len(t, kept, 1)
		require.Equal(t, old.ID, kept[0].ID)
		require.Equal(t, old.GUID, kept[0].GUID)
		require.Equal(t, old.MediumURL, kept[0].MediumURL)
		require.Equal(t, old.Link, kept[0].Link)
		require.True(t, old.PublishedDate.Equal(kept[0].PublishedDate))
		require.Equal(t, "已写笔记", kept[0].Notes)
	}

	// 只认同节目当前核实的备用来源。迁移前的绑定和过期抓取不能用作归属证据。

	changed := *podcast
	changed.FeedURL += "/moved"
	require.Empty(t, service.priorMirror(t.Context(), &changed))
	changed = *podcast
	changed.ITunesID = "999999"
	require.Empty(t, service.priorMirror(t.Context(), &changed))
	changed = *podcast
	changed.ID++
	require.Empty(t, service.priorMirror(t.Context(), &changed))
	known := service.priorMirror(t.Context(), podcast)
	require.True(t, known.matches(&old))
	mixed := old
	mixed.MediumURL += "?different=1"
	require.False(t, known.matches(&mixed))
	mixed = old
	mixed.Link = "https://www.xiaoyuzhoufm.com/episode/6a0b0f8f1b7bd50295623a92"
	require.False(t, known.matches(&mixed))
	require.Equal(t, int32(2), attempts.Load())
	// 验证来源身份不等于证明旧行由备用源抓到。不凭备注和标题直接认定。
	stale := feed.FeedSnapshot{FeedURL: mirror, RawContent: []byte(mirrorBody), SourceAtCapture: string(feed.AccessSourceAlternative), RetrievedAt: time.Now().Add(-90 * 24 * time.Hour)}
	require.NoError(t, saved.Save(stale))
	require.Empty(t, service.priorMirror(t.Context(), podcast))
	require.NoError(t, saved.Save(feed.FeedSnapshot{FeedURL: mirror, RawContent: []byte(mirrorBody), SourceAtCapture: string(feed.AccessSourcePrimary)}))
	require.Empty(t, service.priorMirror(t.Context(), podcast))
	require.NoError(t, saved.Save(feed.FeedSnapshot{FeedURL: mirror, RawContent: []byte("<broken"), SourceAtCapture: string(feed.AccessSourceAlternative)}))
	require.Empty(t, service.priorMirror(t.Context(), podcast))
	doubled := strings.Replace(mirrorBody, "</channel>", "<item><title>另一条编号碰撞的记录</title><guid>backup-52</guid></item></channel>", 1)
	require.NoError(t, saved.Save(feed.FeedSnapshot{FeedURL: mirror, RawContent: []byte(doubled), SourceAtCapture: string(feed.AccessSourceAlternative)}))
	require.False(t, service.priorMirror(t.Context(), podcast).matches(&old))
	require.NoError(t, saved.Delete(mirror))
	require.Empty(t, service.priorMirror(t.Context(), podcast))
}
