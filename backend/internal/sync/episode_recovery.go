package sync

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"

	"github.com/mmcdole/gofeed"
)

// EpisodeRecoveryResult states what the accessible sources actually covered.
// An empty or truncated list leaves the beginning of the window unverified.
type EpisodeRecoveryResult struct {
	Created      int
	Skipped      int
	CoveredFrom  *time.Time
	VerifiedFrom *time.Time
	Sources      []string
	Unplayable   []string
	Unavailable  []string
}

// RecoverPodcastEpisodeWindow checks the two verified fallback sources for one
// exact [from, until) window. The primary cursor and all existing episodes are
// left to the normal sync path. probeAudio may be nil to verify public audio
// with the same public-network transport used to fetch candidate feeds.
func (s *Service) RecoverPodcastEpisodeWindow(ctx context.Context, id uint, from, until time.Time, probeAudio func(context.Context, string) error) (*EpisodeRecoveryResult, error) {
	if from.IsZero() || !until.After(from) {
		return nil, fmt.Errorf("invalid episode recovery window")
	}
	return s.recoverBoundWindow(ctx, id, from, until, probeAudio, "")
}
func (s *Service) recoverBoundWindow(ctx context.Context, id uint, from, until time.Time, probeAudio func(context.Context, string) error, binding string) (*EpisodeRecoveryResult, error) {
	release, err := s.AcquirePodcastEpisodeSync(ctx, id)
	if err != nil {
		return nil, err
	}
	defer release()
	var podcast models.Podcast
	if err := s.db.WithContext(ctx).First(&podcast, id).Error; err != nil {
		return nil, err
	}
	if binding != "" && (!podcast.IsSubscribed || binding != FeedBinding(&podcast)) {
		return nil, fmt.Errorf("节目绑定已变化")
	}
	if probeAudio == nil {
		probeAudio = s.publicAlternativeFetcher.CheckPublicAudio
	}
	result := &EpisodeRecoveryResult{}
	save := func(name string, fetched *feed.FetchResult, err error) (saveErr error) {
		if err != nil || fetched == nil || fetched.Feed == nil {
			result.Unavailable = append(result.Unavailable, name)
			return ctx.Err()
		}
		result.Sources = append(result.Sources, name)
		candidates, verified := verifiedRecoveryList(fetched, from, until, time.Now())
		if verified != nil && (result.VerifiedFrom == nil || verified.Before(*result.VerifiedFrom)) {
			result.VerifiedFrom = verified
		}
		for _, item := range fetched.Feed.Items {
			if item != nil && item.PublishedParsed != nil && (result.CoveredFrom == nil || item.PublishedParsed.Before(*result.CoveredFrom)) {
				result.CoveredFrom = item.PublishedParsed
			}
		}
		if len(candidates) == 0 {
			return nil
		}
		sort.SliceStable(candidates, func(i, j int) bool {
			return candidates[i].PublishedParsed.After(*candidates[j].PublishedParsed)
		})
		existing, err := s.nearbyXiaoyuzhouEpisodes(ctx, id, *candidates[len(candidates)-1].PublishedParsed, *candidates[0].PublishedParsed)
		if err != nil {
			return err
		}
		var written EpisodeSyncResult
		defer func() {
			result.Created += written.Created
			result.Skipped += written.Skipped
			if written.Created > 0 {
				refreshErr := s.refreshPodcastEpisodeSyncFields(context.Background(), &podcast, false, nil)
				if saveErr == nil {
					saveErr = refreshErr
				}
			}
		}()
		config := EpisodeSyncConfig{preservePrimaryCursor: true, UsePublicEpisodeList: true}
		config.startObservation(s.db.NowFunc(), &fetched.Access)
		config.observation.Source = "recovery"
		for _, item := range candidates {
			episode := s.convertGofeedItemToEpisode(&podcast, item)
			if binding == "" && existingRecoveryEpisode(item, episode, existing) {
				result.Skipped++
				continue
			}
			if err := probeAudio(ctx, item.Enclosures[0].URL); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				result.Unplayable = append(result.Unplayable, item.Title)
				continue
			}
			if existingRecoveryEpisode(item, episode, existing) {
				result.Skipped++
				continue
			}
			// Commit each verified item while the request still has time.
			// The next run will skip the committed prefix after a timeout.
			if binding != "" {
				var current models.Podcast
				if err := s.db.WithContext(ctx).First(&current, id).Error; err != nil {
					return err
				}
				if !current.IsSubscribed || FeedBinding(&current) != binding {
					return fmt.Errorf("节目绑定已变化")
				}
			}
			before := written.Created
			if err := s.syncEpisodeWindow(ctx, &podcast, []*gofeed.Item{item}, config, &written); err != nil {
				return err
			}
			// A conflicting or otherwise skipped write provides no new
			// evidence of coverage, even during a manual replay.
			if written.Created == before {
				result.VerifiedFrom = nil
			}
			existing = append(existing, *episode)
		}
		return nil
	}
	alternative, ok := s.fetchVerifiedAlternative(ctx, &podcast, from, false, nil)
	if ok {
		if err := save("已核实备用 RSS", alternative, nil); err != nil {
			return result, err
		}
	}
	if publicID := xiaoyuzhouSubscribedPodcastID(&podcast); publicID != "" && (binding == "" || result.VerifiedFrom == nil || len(result.Unplayable) > 0) {
		fetched, err := s.feedFetcher.FetchXiaoyuzhouPublicList(ctx, publicID)
		if err := save("小宇宙公开列表", fetched, err); err != nil {
			return result, err
		}
	} else {
		result.Unavailable = append(result.Unavailable, "小宇宙节目身份待确认")
	}
	return result, ctx.Err()
}

func publicRecoveryCandidate(item *gofeed.Item) bool {
	if len(item.Enclosures) == 0 || item.Enclosures[0] == nil {
		return false
	}
	enclosure := item.Enclosures[0]
	if !feed.IsPublicAlternativeURL(enclosure.URL) ||
		(enclosure.Type != "" && !strings.HasPrefix(strings.ToLower(enclosure.Type), "audio/")) {
		return false
	}
	text := strings.ToLower(item.Title + " " + enclosure.URL)
	for _, marker := range []string{"试听", "付费预览", "付费专享", "会员专享", "/preview/", "trailer"} {
		if strings.Contains(text, marker) {
			return false
		}
	}
	return item.ITunesExt == nil || !strings.EqualFold(item.ITunesExt.EpisodeType, "trailer")
}

func existingRecoveryEpisode(item *gofeed.Item, episode *models.Episode, candidates []models.Episode) bool {
	incomingID := xiaoyuzhouEpisodeURLID(item.Link, item.GUID)
	// Reused media (for instance a trailer) does not by itself prove that
	// a different release was saved. Use the same title/date guard as import.
	for i := range candidates {
		prior := &candidates[i]
		if prior.PodcastID != episode.PodcastID {
			continue
		}
		if episode.GUID != "" && episode.GUID == prior.GUID {
			return true
		}
		if incomingID != "" {
			if priorID := xiaoyuzhouEpisodeURLID(prior.Link, prior.GUID); priorID != "" && priorID != incomingID {
				continue
			}
		}
		if episode.MediumURL != "" && episode.MediumURL == prior.MediumURL && matchesLegacyFallback(prior, episode) {
			return true
		}
	}
	return matchPriorPublicEpisode(incomingID, episode, candidates) != nil
}

// verifiedRecoveryList keeps the independently usable subset even when the
// list as a whole cannot prove absence. Coverage needs a live, ordered list
// crossing the lower edge. Truncated lists with a single old item cannot pass.
func verifiedRecoveryList(fetched *feed.FetchResult, from, until, observed time.Time) ([]*gofeed.Item, *time.Time) {
	if fetched == nil || fetched.Feed == nil {
		return nil, nil
	}
	var items []*gofeed.Item
	var earliest, previous *time.Time
	complete := fetched.Access.Freshness == feed.FreshnessLive && !observed.Before(until)
	for _, item := range fetched.Feed.Items {
		if item == nil || item.PublishedParsed == nil || item.PublishedParsed.IsZero() {
			complete = false
			continue
		}
		d := item.PublishedParsed
		if d.After(observed.Add(5*time.Minute)) || (previous != nil && d.After(*previous)) {
			complete = false
		}
		previous = d
		if earliest == nil || d.Before(*earliest) {
			earliest = d
		}
		if d.Before(from) || !d.Before(until) {
			continue
		}
		if !publicRecoveryCandidate(item) {
			complete = false
			continue
		}
		items = append(items, item)
	}
	if !complete || earliest == nil || !earliest.Before(from) || len(fetched.Feed.Items) < 2 || !fetched.Feed.Items[0].PublishedParsed.After(*earliest) {
		return items, nil
	}
	return items, earliest
}
