package sync

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
)

func setupRecoveryReplay(t *testing.T) (*Service, models.Podcast, time.Time, func(int) *gofeed.Item) {
	t.Helper()
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.PodcastFeedReview{}))
	s, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	s.videoProber = nil
	show := models.Podcast{XYZID: "fixture-810-a", Title: "合成访谈", FeedURL: "https://publisher.example.org/rss", ITunesID: "44", IsSubscribed: true}
	require.NoError(t, db.Create(&show).Error)
	require.NoError(t, saveAlternative(db, &show, alternativeIdentity{itunesID: 44}, models.AlternativeCacheVerified, "https://publisher.example.org/verified.xml", feed.IdentityVerificationVerifiedMetadata, ""))
	now := time.Now().UTC().Truncate(time.Second).Add(-3 * time.Hour)
	src := func(i int) *gofeed.Item {
		stamp := now.Add(-time.Duration(i) * 24 * time.Hour)
		return &gofeed.Item{Title: "节目记事", Link: "https://publisher.example.org/all", GUID: fmt.Sprintf("known-%d", i), PublishedParsed: &stamp, Enclosures: []*gofeed.Enclosure{{URL: fmt.Sprintf("https://audio.example.org/show/%d.mp3?sig=one", i), Type: "audio/mpeg"}}}
	}

	return s, show, now, src
}
func TestRecoverOnlySourceBackedEpisodes(t *testing.T) {
	s, show, now, src := setupRecoveryReplay(t)
	db := s.db
	require.NoError(t, db.AutoMigrate(&models.Tag{}, &models.EpisodeProcessingRun{}, &models.ReportEpisodeInclusion{}))
	base := src(1)
	orig := s.convertGofeedItemToEpisode(&show, base)
	orig.Notes = "隔离原记录"
	orig.MyRate = 4
	require.NoError(t, db.Create(orig).Error)
	marker := models.Tag{Name: "个人归属"}
	require.NoError(t, db.Model(orig).Association("Tags").Append(&marker))
	inclusion := models.ReportEpisodeInclusion{WorkflowID: 4, ReportID: 7, EpisodeID: orig.ID}
	require.NoError(t, db.Create(&inclusion).Error)
	at, q, position := now, "queue", int64(9)
	tri := models.EpisodeTriageDecision{EpisodeID: orig.ID, State: "keep", DecidedAt: at, QueueState: &q, QueuePosition: &position, InProgressAt: &at}
	require.NoError(t, db.Create(&tri).Error)
	run := models.EpisodeProcessingRun{EpisodeID: orig.ID, ProcessingKey: "isolated", AudioDigest: "original", PipelineVersion: "v1", TriggerSource: "manual", Status: "completed", RetryDeadlineAt: at}
	require.NoError(t, db.Create(&run).Error)
	// Known IDs and publication dates support two missing releases in this window.
	// A third candidate lacks a time. An audio check fails for the fourth candidate.
	gap1, gap2, unknown, unplayable, outside := src(2), src(3), src(4), src(5), src(14)
	unknown.PublishedParsed = nil
	altered := src(1)
	altered.Enclosures[0].URL = "https://audio.example.org/show/1.mp3?sig=rotated"
	window := []*gofeed.Item{altered, gap1, gap2, unknown, unplayable, outside}
	s.fetchPublicAlternative = func(ctx context.Context, loc string) (*feed.FetchResult, error) {
		require.Equal(t, "https://publisher.example.org/verified.xml", loc)
		return &feed.FetchResult{Feed: &gofeed.Feed{Items: window}}, nil
	}
	audit := func() {
		var list []models.Episode
		require.NoError(t, db.Preload("Tags").Order("id").Find(&list).Error)
		require.Len(t, list, 3)
		require.Equal(t, orig.ID, list[0].ID)
		require.Equal(t, orig.GUID, list[0].GUID)
		require.Equal(t, orig.Notes, list[0].Notes)
		require.Equal(t, orig.MyRate, list[0].MyRate)
		require.Len(t, list[0].Tags, 1)
		require.Equal(t, marker.ID, list[0].Tags[0].ID)
		require.ElementsMatch(t, []string{orig.GUID, gap1.GUID, gap2.GUID}, []string{list[0].GUID, list[1].GUID, list[2].GUID})
		var track models.EpisodeProcessingRun
		require.NoError(t, db.First(&track, run.ID).Error)
		require.Equal(t, orig.ID, track.EpisodeID)
		require.Equal(t, run.AudioDigest, track.AudioDigest)
		var proof models.ReportEpisodeInclusion
		require.NoError(t, db.First(&proof, inclusion.ID).Error)
		require.Equal(t, orig.ID, proof.EpisodeID)
		require.Equal(t, uint(7), proof.ReportID)
		var pos models.EpisodeTriageDecision
		require.NoError(t, db.First(&pos, tri.ID).Error)
		require.Equal(t, orig.ID, pos.EpisodeID)
		require.Equal(t, position, *pos.QueuePosition)
		require.True(t, at.Equal(*pos.InProgressAt))
		var same models.Podcast
		require.NoError(t, db.First(&same, show.ID).Error)
		require.Nil(t, same.LastEpisodeSyncAt)
	}
	for _, expected := range []int{2, 0, 0} {
		var checked int
		got, err := s.RecoverPodcastEpisodeWindow(t.Context(), show.ID, now.Add(-7*24*time.Hour), now.Add(time.Hour), func(ctx context.Context, addr string) error {
			checked++
			if addr == unplayable.Enclosures[0].URL {
				return fmt.Errorf("synthetic audio unavailable")
			}
			return nil
		})
		require.NoError(t, err)

		require.Equal(t, expected, got.Created)
		require.Len(t, got.Unplayable, 1)
		require.Nil(t, got.VerifiedFrom)
		audit()
		require.Equal(t, expected+1, checked)
		for a, b := 0, len(window)-1; a < b; a, b = a+1, b-1 {
			window[a], window[b] = window[b], window[a]
		}
	}
}

func TestRecoveryChecksReleaseIdentityForSharedAudio(t *testing.T) {
	for _, run := range []string{"daily", "recovery", "duplicate"} {
		t.Run(run, func(t *testing.T) {

			s, show, now, src := setupRecoveryReplay(t)
			db := s.db
			base := src(1)
			orig := s.convertGofeedItemToEpisode(&show, base)
			orig.Notes = "隔离原记录"
			orig.MyRate = 4
			require.NoError(t, db.Create(orig).Error)

			incoming := src(2)
			incoming.Title = "第102集：跨年改编特辑"
			incoming.Enclosures[0].URL = base.Enclosures[0].URL
			incoming.Link = "https://publisher.example.org/posts/102"
			if run == "duplicate" {
				incoming = src(1)
				incoming.GUID = "other-feed-token"
			}
			expected := 1
			if run == "duplicate" {
				expected = 0
			}
			require.NotEqual(t, incoming.GUID, base.GUID)
			require.NotEmpty(t, orig.MediumURL)
			if run == "daily" {
				out, err := s.syncPodcastEpisodeItems(&show, []*gofeed.Item{incoming}, EpisodeSyncConfig{Mode: SyncModeFull, UpdateExisting: true})
				require.NoError(t, err)
				require.Equal(t, 1, out.Created)
			}
			s.fetchPublicAlternative = func(ctx context.Context, loc string) (*feed.FetchResult, error) {
				return &feed.FetchResult{Feed: &gofeed.Feed{Items: []*gofeed.Item{incoming, src(12)}}}, nil
			}
			for j := 0; j < 2; j++ {
				if j == 1 || run == "daily" {
					expected = 0
				}
				checked := 0
				got, err := s.RecoverPodcastEpisodeWindow(t.Context(), show.ID, now.Add(-7*24*time.Hour), now.Add(time.Hour), func(_ context.Context, address string) error {
					checked++
					require.Equal(t, base.Enclosures[0].URL, address)
					return nil
				})
				require.NoError(t, err)
				var kept []models.Episode
				require.NoError(t, db.Order("id").Find(&kept).Error)
				require.Equal(t, orig.ID, kept[0].ID)
				require.Equal(t, orig.Notes, kept[0].Notes)
				require.Equal(t, orig.Title, kept[0].Title)
				require.Equal(t, expected, checked, "sources=%v unavailable=%v", got.Sources, got.Unavailable)
				require.Equal(t, expected, got.Created)
				if run != "duplicate" {
					require.Len(t, kept, 2)
					require.Equal(t, incoming.Title, kept[1].Title)
				} else {
					require.Len(t, kept, 1)
				}
			}
		})
	}
}

func TestGapCoverageVerifiesEveryEpisodeSharingAudio(t *testing.T) {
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

	success := 0
	probe := func(_ context.Context, addr string) error {
		require.Equal(t, "https://audio.example.org/announcement.mp3", addr)
		success++
		return nil
	}
	makeEpisode := func(num int, at time.Time) *gofeed.Item {
		return &gofeed.Item{Title: fmt.Sprintf("第%d集", num), GUID: fmt.Sprintf("release-%d", num), PublishedParsed: &at,
			Link: "https://show.example.org/all", Enclosures: []*gofeed.Enclosure{{URL: "https://audio.example.org/announcement.mp3", Type: "audio/mpeg"}}}
	}
	recorded := makeEpisode(1, until.Add(-time.Hour))
	missing := makeEpisode(2, until.Add(-2*time.Hour))
	older := makeEpisode(3, from.Add(-time.Hour))
	src.Feed.Items = []*gofeed.Item{recorded, missing, older}
	checked, proof := verifiedRecoveryList(src, from, until, now)
	require.NotNil(t, proof)
	require.Len(t, checked, 2)
	require.NoError(t, db.Create(s.convertGofeedItemToEpisode(&p, recorded)).Error)
	s.noteScheduledCoverageWithProbe(t.Context(), &p, 4, src, probe)
	var row models.FeedGap
	require.NoError(t, db.First(&row).Error)
	require.Equal(t, models.GapManual, row.State)
	require.Nil(t, row.RecoveredAt)
	require.Equal(t, 1, success)
	require.NoError(t, db.Create(s.convertGofeedItemToEpisode(&p, missing)).Error)
	s.noteScheduledCoverageWithProbe(t.Context(), &p, 4, src, probe)
	require.NoError(t, db.First(&row).Error)
	require.NotNil(t, row.RecoveredAt)
	require.Equal(t, models.GapAwaitReport, row.State)
	require.Equal(t, 3, row.Attempts)
	require.Equal(t, 2, success)
}
