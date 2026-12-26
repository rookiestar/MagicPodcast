package sync

import (
	"context"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"

	"github.com/mmcdole/gofeed"
	"golang.org/x/text/unicode/norm"
)

func xiaoyuzhouSubscribedPodcastID(podcast *models.Podcast) string {
	main, err := url.Parse(podcast.FeedURL)
	if err != nil || main.User != nil || main.Port() != "" ||
		(main.Scheme != "https" && main.Scheme != "http") {
		return ""
	}
	id := xiaoyuzhouPodcastPathSegment(podcast.FeedURL)
	if id == "" && !strings.EqualFold(main.Hostname(), feed.XiaoyuzhouFeedDomain) {
		return ""
	}
	for _, candidate := range []string{xiaoyuzhouPodcastPathSegment(podcast.Link), strings.TrimSpace(podcast.XYZID)} {
		if !isXiaoyuzhouEpisodeID(candidate) {
			continue
		}
		if id != "" && id != candidate {
			return ""
		}
		id = candidate
	}
	return id
}

// A non-Xiaoyuzhou subscription can use a public list only when the existing
// durable alternative binding was verified with matching episodes.
func (s *Service) publicFallbackID(ctx context.Context, podcast *models.Podcast) string {
	if id := xiaoyuzhouSubscribedPodcastID(podcast); id != "" {
		return id
	}
	identity := alternativeIdentity{itunesID: parseITunesID(podcast.ITunesID), podcastGUID: normalizeIdentity(podcast.PodcastGUID)}
	if identity.itunesID == 0 && identity.podcastGUID == "" {
		return ""
	}
	cached, ok := s.readMatchingAlternative(ctx, podcast, identity)
	if !ok || cached.Status != models.AlternativeCacheVerified ||
		cached.Verification != feed.IdentityVerificationVerifiedEpisode {
		return ""
	}
	return xiaoyuzhouPodcastPathSegment(cached.AlternativeFeedURL)
}

type fallbackRetryKey struct{}

// RetryFallback carries only the previously observed domain. Each pass
// resolves candidates again through the current verified identity.
func RetryFallback(ctx context.Context, domain string) context.Context {
	return context.WithValue(ctx, fallbackRetryKey{}, domain)
}

func (s *Service) fetchEpisodeFallback(ctx context.Context, podcast *models.Podcast, since time.Time,
	incremental, allowPublicList bool, failure *feed.FetchResult) (result *feed.FetchResult, publicList bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	retryDomain, _ := ctx.Value(fallbackRetryKey{}).(string)
	if retryDomain != "" && retryDomain != feed.XiaoyuzhouWebDomain {
		allowPublicList = false
	}
	if allowPublicList {
		if id := s.publicFallbackID(ctx, podcast); id != "" {
			fetchPublicList := s.fetchPublicListFn
			if fetchPublicList == nil {
				fetchPublicList = s.feedFetcher.FetchXiaoyuzhouPublicList
			}
			public, err := fetchPublicList(ctx, id)
			if s.feedReviewsEnabled && err == nil && public != nil && public.Feed != nil {
				s.ensureFeedReview(podcast.ID)
				verified := time.Now().UTC()
				s.db.Model(&models.PodcastFeedReview{}).Where("podcast_id=? AND EXISTS (?)", podcast.ID, s.db.Model(&models.Podcast{}).Select("1").Where("id=? AND feed_url=?", podcast.ID, podcast.FeedURL)).Update("public_success_at", verified)
			}
			if err == nil && public != nil && public.Feed != nil {
				publicSince := since
				if !incremental {
					// A complete-history workflow falls back to recent updates only.
					publicSince = podcast.NewestEpisodeDate
					if podcast.LastEpisodeSyncAt != nil {
						publicSince = *podcast.LastEpisodeSyncAt
					}
				}
				public.SetIncrementalItems(publicSince)
				if publicListCoversWindow(public, publicSince) {
					return public, true
				}
				// 公开页成功但覆盖不足（最近列表未回溯到窗口起点）：继续核对
				// 可信备选补齐缺口；公开页实际所得保留，同步进度不受影响
				//（#756 §03）。
				logger.Infof("小宇宙公开页覆盖不足（节目 %d，窗口起点 %s）: 继续核对可信备选", podcast.ID, publicSince.Format("2006-01-02 15:04"))
				gap := missedFeedWindow{from: publicSince, until: time.Now().UTC()}
				if ctx.Err() != nil {
					s.queueRecoveryWindow(ctx, podcast, gap)
					return public, true
				}
				fetchAlternative := s.fetchVerifiedAlternativeFn
				if fetchAlternative == nil {
					fetchAlternative = s.fetchVerifiedAlternative
				}
				if alternative, ok := fetchAlternative(ctx, podcast, publicSince, true, failure); ok {
					if !publicListCoversWindow(alternative, publicSince) {
						s.queueRecoveryWindow(ctx, podcast, gap)
					}
					return mergePublicListWithAlternative(public, alternative), true
				}
				s.queueRecoveryWindow(ctx, podcast, gap)
				logger.Infof("可信备选不可用（节目 %d）: 保留公开页实际所得，缺口待后续复查", podcast.ID)
				return public, true
			}
			logger.Infof("小宇宙公开单集列表不可用（节目 %d）: %v", podcast.ID, err)
		}
	}
	if ctx.Err() != nil || retryDomain == feed.XiaoyuzhouWebDomain {
		return nil, false
	}
	if alternative, ok := s.fetchVerifiedAlternative(ctx, podcast, since, incremental, failure); ok {
		return alternative, false
	}
	return nil, false
}

// 过滤后的 NewItems 不含窗口起点之前的条目，必须用完整来源举证。
func publicListCoversWindow(public *feed.FetchResult, since time.Time) bool {
	if public == nil || public.Feed == nil {
		return false
	}
	for _, item := range public.Feed.Items {
		if item != nil && item.PublishedParsed != nil && !item.PublishedParsed.After(since) {
			return true
		}
	}
	return public.Feed.Custom["xyz_complete"] == "true"
}

// mergePublicListWithAlternative 合并公开页与可信备选的条目（按 GUID 与
// 链接去重），保留双方实际所得；结果沿用公开页的访问事实，备选来源在
// 日志与复查记录中可查。
func mergePublicListWithAlternative(public, alternative *feed.FetchResult) *feed.FetchResult {
	if alternative == nil || len(alternative.NewItems) == 0 {
		return public
	}
	if public == nil {
		return alternative
	}
	seenGUID, seenLink := map[string]bool{}, map[string]bool{}
	merged := make([]*gofeed.Item, 0, len(public.NewItems)+len(alternative.NewItems))
	for _, items := range [][]*gofeed.Item{public.NewItems, alternative.NewItems} {
		for _, item := range items {
			if item == nil || item.PublishedParsed == nil || seenGUID[item.GUID] || seenLink[item.Link] {
				continue
			}
			if item.GUID != "" {
				seenGUID[item.GUID] = true
			}
			if item.Link != "" {
				seenLink[item.Link] = true
			}
			merged = append(merged, item)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].PublishedParsed.After(*merged[j].PublishedParsed) })
	public.NewItems = merged
	return public
}

// The previous RSS and public website can use different IDs for the same
// episode. Reconcile the recent slice against old RSS rows before it can
// create a second record. Known but different Xiaoyuzhou IDs stay distinct.
func (s *Service) missingPublicEpisodes(ctx context.Context, podcast *models.Podcast, items []*gofeed.Item) ([]*gofeed.Item, error) {
	if len(items) == 0 {
		return items, nil
	}
	existing, err := s.nearbyXiaoyuzhouEpisodes(ctx, podcast.ID, *items[len(items)-1].PublishedParsed, *items[0].PublishedParsed)
	if err != nil {
		return nil, err
	}

	missing := make([]*gofeed.Item, 0, len(items))
	for _, item := range items {
		candidate := s.convertGofeedItemToEpisode(podcast, item)
		prior := matchPriorPublicEpisode(xiaoyuzhouEpisodePathSegment(item.Link), candidate, existing)
		if prior == nil {
			missing = append(missing, item)
			continue
		}
		if err := s.promoteCollectionEpisode(ctx, prior); err != nil {
			return nil, err
		}
	}
	return missing, nil
}

// previousXiaoyuzhouBackfills checks new RSS GUIDs for an existing public
// episode, including when a verified alternate RSS has a source-specific ID.
func (s *Service) previousXiaoyuzhouBackfills(ctx context.Context, podcastID uint, items []*gofeed.Item,
	episodes []*models.Episode, known map[string]models.Episode) (map[string]*models.Episode, error) {
	type pendingEpisode struct {
		index int
		id    string
	}
	var pending []pendingEpisode
	var oldest, newest time.Time
	for index, episode := range episodes {
		if _, exists := known[episode.GUID]; exists || episode.PublishedDate.IsZero() {
			continue
		}
		id := xiaoyuzhouEpisodePathSegment(items[index].Link)
		if id == "" && isXiaoyuzhouEpisodeID(items[index].GUID) {
			id = items[index].GUID
		}
		pending = append(pending, pendingEpisode{index: index, id: id})
		date := episode.PublishedDate
		if oldest.IsZero() || date.Before(oldest) {
			oldest = date
		}
		if date.After(newest) {
			newest = date
		}
	}
	if len(pending) == 0 {
		return nil, nil
	}
	existing, err := s.nearbyXiaoyuzhouEpisodes(ctx, podcastID, oldest, newest)
	if err != nil {
		return nil, err
	}
	matches := make(map[string]*models.Episode)
	for _, item := range pending {
		episode := episodes[item.index]
		if prior := matchPriorPublicEpisode(item.id, episode, existing); prior != nil {
			matches[episode.GUID] = prior
		}
	}
	return matches, nil
}

func (s *Service) nearbyXiaoyuzhouEpisodes(ctx context.Context, podcastID uint, oldest, newest time.Time) ([]models.Episode, error) {
	var existing []models.Episode
	err := s.db.WithContext(ctx).Unscoped().Select("id", "guid", "link", "title", "medium_url", "duration", "published_date", "collection_only", "deleted_at").
		Where("podcast_id = ? AND julianday(published_date) BETWEEN julianday(?) AND julianday(?)",
			podcastID, oldest.Add(-48*time.Hour).UTC().Format(time.RFC3339), newest.Add(48*time.Hour).UTC().Format(time.RFC3339)).
		Find(&existing).Error
	return existing, err
}

func matchPriorPublicEpisode(id string, candidate *models.Episode, existing []models.Episode) *models.Episode {
	title := publicEpisodeTitle(candidate.Title)
	var sameTimeAndDuration *models.Episode
	matchingDurations := 0
	for index := range existing {
		prior := &existing[index]
		priorID := xiaoyuzhouEpisodePathSegment(prior.Link)
		if priorID == "" && isXiaoyuzhouEpisodeID(prior.GUID) {
			priorID = prior.GUID
		}
		if (priorID == "" && id == "") || (priorID != "" && id != "" && priorID != id) {
			continue
		}
		if (id != "" && priorID == id) || prior.GUID == candidate.GUID ||
			(candidate.MediumURL != "" && prior.MediumURL == candidate.MediumURL) {
			return prior
		}
		difference := candidate.PublishedDate.Sub(prior.PublishedDate).Abs()
		if difference < 48*time.Hour && title != "" && title == publicEpisodeTitle(prior.Title) {
			return prior
		}
		if candidate.Duration == prior.Duration && ((difference <= time.Second && candidate.Duration >= 60) ||
			(difference < 24*time.Hour && candidate.Duration >= 300 && sameRenamedEpisode(title, publicEpisodeTitle(prior.Title)))) {
			sameTimeAndDuration = prior
			matchingDurations++
		}
	}
	if matchingDurations == 1 {
		return sameTimeAndDuration
	}
	return nil
}

var episodeNumberMarker = regexp.MustCompile(`(?:vol|ep)[0-9]+$`)

func sameRenamedEpisode(left, right string) bool {
	if len([]rune(left)) >= 8 && len([]rune(right)) >= 8 &&
		(strings.Contains(left, right) || strings.Contains(right, left)) {
		return true
	}
	marker := episodeNumberMarker.FindString(left)
	if marker == "" || marker != episodeNumberMarker.FindString(right) {
		return false
	}
	// Require a shared series name immediately before the episode number.
	leftPrefix, rightPrefix := []rune(strings.TrimSuffix(left, marker)), []rune(strings.TrimSuffix(right, marker))
	return len(leftPrefix) >= 2 && len(rightPrefix) >= 2 &&
		string(leftPrefix[len(leftPrefix)-2:]) == string(rightPrefix[len(rightPrefix)-2:])
}

func publicEpisodeTitle(title string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, norm.NFKC.String(title))
}
