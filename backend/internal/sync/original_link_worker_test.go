package sync

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"magicpodcast/internal/cache"
	"magicpodcast/internal/models"
	ol "magicpodcast/internal/originallink"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
)

func TestOriginalLinkQueue(t *testing.T) {
	db := setupTestDB(t)
	svc := &Service{db: db}
	p := models.Podcast{Title: "示例", XYZID: "demo", FeedURL: "https://example.org/feed", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &linkWorker{svc: svc, ctx: ctx}
	svc.links = w
	var requests int
	w.lookup = func(show ol.Show) ol.Lookup {
		return func(_ context.Context, s ol.Source, items []ol.Target) ol.Candidates {
			if s == ol.SourceOfficial {
				return ol.Candidates{}
			}
			requests++
			if s == ol.SourceXiaoyuzhou {
				return ol.Candidates{Err: context.DeadlineExceeded}
			}
			if requests <= 2 {
				return ol.Candidates{Err: errors.New("429")}
			}
			target := items[0]
			return ol.Candidates{ShowID: "101", Items: []ol.Candidate{{ShowID: "101", EpisodeID: "123", Title: target.Title, GUID: target.Input.GUID, Published: target.Published, URL: "https://podcasts.apple.com/cn/podcast/id101?i=123"}}}
		}
	}
	for _, g := range []string{"one", "two"} {
		ep := models.Episode{Title: g, GUID: g, PodcastID: p.ID, PublishedDate: time.Now().Truncate(time.Second)}
		require.NoError(t, svc.createEpisodeWithLinkTask(&p, &ep))
	}
	require.NoError(t, w.drain())
	require.Equal(t, 2, requests)
	require.NoError(t, w.drain())
	require.Equal(t, 2, requests)
	require.NoError(t, w.activate(p.ID))
	require.NoError(t, w.drain())
	require.Equal(t, 4, requests)
	require.NoError(t, w.activate(p.ID))
	require.NoError(t, w.drain())
	require.Equal(t, 4, requests)
	var eps []models.Episode
	require.NoError(t, db.Order("id").Find(&eps).Error)
	require.Len(t, eps, 2)
	require.Equal(t, "https://podcasts.apple.com/cn/podcast/id101?i=123", eps[0].Link)
	require.Empty(t, eps[1].Link)
	var gaps int64
	require.NoError(t, db.Model(&models.SyncConfig{}).Where("config_value LIKE ?", "gap:%").Count(&gaps).Error)
	require.EqualValues(t, 1, gaps)
}

func TestOriginalLinkBackgroundEntrypoints(t *testing.T) {
	for _, cfg := range []EpisodeSyncConfig{{Mode: SyncModeIncremental}, {Mode: SyncModeFull}, {Mode: SyncModeFull, historyImport: true}} {
		t.Run(fmt.Sprintf("%s-%v", cfg.Mode, cfg.historyImport), func(t *testing.T) {
			db := setupTestDB(t)
			p := models.Podcast{Title: "入口", FeedURL: "https://example.test/feed", XYZID: "fixture", IsSubscribed: true}
			require.NoError(t, db.Create(&p).Error)
			ctx, cancel := context.WithCancel(context.Background())
			svc := &Service{db: db}
			w := &linkWorker{ctx: ctx, svc: svc, cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{})}
			entered := make(chan struct{})
			w.lookup = func(show ol.Show) ol.Lookup {
				return func(ctx context.Context, s ol.Source, items []ol.Target) ol.Candidates {
					if s == ol.SourceOfficial {
						close(entered)
						<-ctx.Done()
					}
					return ol.Candidates{Err: context.DeadlineExceeded}
				}
			}
			svc.links = w
			go w.run()
			defer func() { cancel(); <-w.done }()
			when := time.Now().Add(-time.Hour)
			result, err := svc.syncPodcastEpisodeItems(&p, []*gofeed.Item{{Title: "新集", GUID: "new", PublishedParsed: &when}}, cfg)
			require.NoError(t, err)
			require.Equal(t, 1, result.Created)
			require.Zero(t, result.Errors)
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("后台补链未启动")
			}
			cancel()
			<-w.done
			var task models.SyncConfig
			require.NoError(t, db.Where("config_key LIKE ?", linkPrefix+"%").First(&task).Error)
			require.Equal(t, "pending", task.ConfigValue)
			var ep models.Episode
			require.NoError(t, db.First(&ep).Error)
			require.NoError(t, db.Model(&ep).UpdateColumn("link", "https://example.org/existing").Error)
			resumed := &linkWorker{ctx: context.Background(), svc: svc, lookup: func(ol.Show) ol.Lookup {
				return func(context.Context, ol.Source, []ol.Target) ol.Candidates {
					t.Fatal("已有链接仍发起查询")
					return ol.Candidates{}
				}
			}}
			require.NoError(t, resumed.drain())
			var count int64
			require.NoError(t, db.Model(&models.SyncConfig{}).Where("config_key=?", task.ConfigKey).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestLinkWorkerSharesSyncSlotAndNeverUpgrades(t *testing.T) {
	db := setupTestDB(t)
	p := models.Podcast{Title: "并发", XYZID: "fixture", FeedURL: "https://example.test/rss", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	svc := &Service{db: db}
	w := &linkWorker{svc: svc, ctx: t.Context(), wake: make(chan struct{}, 1)}
	svc.links = w
	when := time.Now().UTC().Truncate(time.Second)
	items := []*gofeed.Item{{Title: "第一期", GUID: "g1", PublishedParsed: &when}, {Title: "第二期", GUID: "g2", PublishedParsed: &when}}
	// A wake-up for another show cannot consume a partially written batch.
	require.True(t, svc.TryAcquirePodcastEpisodeSync(p.ID))
	result, err := svc.syncPodcastEpisodeItems(&p, items, EpisodeSyncConfig{Mode: SyncModeFull})
	require.NoError(t, err)
	require.Equal(t, 2, result.Created)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	blocked := &linkWorker{ctx: ctx, svc: svc}
	_, err = blocked.readJobs(p.ID)
	require.ErrorIs(t, err, context.Canceled)
	svc.ReleasePodcastEpisodeSync(p.ID)

	key := cache.NewKeyBuilder().EpisodeList(p.ID, 1, 20)
	cache.GetCache().Set(key, "empty link")
	defer cache.GetCache().Delete(key)
	var requests []ol.Source
	w.lookup = func(ol.Show) ol.Lookup {
		return func(ctx context.Context, src ol.Source, targets []ol.Target) ol.Candidates {
			require.Len(t, targets, 2)
			if src == ol.SourceOfficial {
				return ol.Candidates{}
			}
			requests = append(requests, src)
			if src == ol.SourceXiaoyuzhou {
				return ol.Candidates{}
			}
			// Simulate another sync finishing during the Apple lookup.
			require.True(t, svc.TryAcquirePodcastEpisodeSync(p.ID))
			defer svc.ReleasePodcastEpisodeSync(p.ID)
			require.NoError(t, db.Model(&models.Episode{}).Where("guid = ?", "g2").UpdateColumn("link", "https://example.test/manual").Error)
			var candidates []ol.Candidate
			for _, ep := range targets {
				id := fmt.Sprint(ep.ID)
				candidates = append(candidates, ol.Candidate{ShowID: "101", EpisodeID: id, GUID: ep.Input.GUID, Title: ep.Title, Published: ep.Published, URL: "https://podcasts.apple.com/cn/podcast/id101?i=" + id})
			}
			return ol.Candidates{ShowID: "101", Items: candidates}
		}
	}
	require.NoError(t, w.drain())
	_, cached := cache.GetCache().Get(key)
	require.False(t, cached, "补链入库后应刷新节目列表")
	var before []models.Episode
	require.NoError(t, db.Order("guid").Find(&before).Error)
	require.Contains(t, before[0].Link, "podcasts.apple.com")
	require.Equal(t, "https://example.test/manual", before[1].Link)
	w.lookup = func(ol.Show) ol.Lookup { t.Fatal("已补单集不应再查询"); return nil }
	for _, mode := range []EpisodeSyncMode{SyncModeSmart, SyncModeFull} {
		result, err := svc.syncPodcastEpisodeItems(&p, items, EpisodeSyncConfig{Mode: mode, UpdateExisting: true})
		require.NoError(t, err)
		require.Zero(t, result.Created)
		require.NoError(t, w.drain())
	}
	var after []models.Episode
	require.NoError(t, db.Order("guid").Find(&after).Error)
	require.Len(t, after, len(before))
	for i := range after {
		require.True(t, after[i].FetchedAt.After(*before[i].FetchedAt))
		require.Greater(t, after[i].SourceObservedNS, before[i].SourceObservedNS)
		before[i].FetchedAt = after[i].FetchedAt
		before[i].SourceObservedNS = after[i].SourceObservedNS
	}
	require.Equal(t, before, after)
	require.Equal(t, []ol.Source{ol.SourceXiaoyuzhou, ol.SourceApple}, requests)
}
