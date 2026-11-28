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
	Created     int
	Skipped     int
	CoveredFrom *time.Time
	Sources     []string
	Unplayable  []string
	Unavailable []string
}

// RecoverPodcastEpisodeWindow checks the two verified fallback sources for one
// exact [from, until) window. The primary cursor and all existing episodes are
// left to the normal sync path. probeAudio may be nil to verify public audio
// with the same public-network transport used to fetch candidate feeds.
func (s *Service) RecoverPodcastEpisodeWindow(ctx context.Context, id uint, from, until time.Time, probeAudio func(context.Context, string) error) (*EpisodeRecoveryResult, error) {
	if from.IsZero() || !until.After(from) {
		return nil, fmt.Errorf("invalid episode recovery window")
	}
	release, err := s.AcquirePodcastEpisodeSync(ctx, id)
	if err != nil {
		return nil, err
	}
	defer release()
	var podcast models.Podcast
	if err := s.db.WithContext(ctx).First(&podcast, id).Error; err != nil {
		return nil, err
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
		var candidates []*gofeed.Item
		for _, item := range fetched.Feed.Items {
			if item == nil || item.PublishedParsed == nil {
				continue
			}
			date := *item.PublishedParsed
			if result.CoveredFrom == nil || date.Before(*result.CoveredFrom) {
				result.CoveredFrom = &date
			}
			if !date.Before(from) && date.Before(until) && publicRecoveryCandidate(item) {
				candidates = append(candidates, item)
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
				refreshErr := s.refreshPodcastEpisodeSyncFieldsWithCursor(&podcast, &written, false, nil)
				if saveErr == nil {
					saveErr = refreshErr
				}
			}
		}()
		config := EpisodeSyncConfig{preservePrimaryCursor: true, UsePublicEpisodeList: true}
		for _, item := range candidates {
			episode := s.convertGofeedItemToEpisode(&podcast, item)
			if existingRecoveryEpisode(item, episode, existing) {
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
			// Commit each verified item while the request still has time.
			// The next run will skip the committed prefix after a timeout.
			if err := s.syncEpisodeWindow(ctx, &podcast, []*gofeed.Item{item}, config, &written); err != nil {
				return err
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
	if publicID := xiaoyuzhouSubscribedPodcastID(&podcast); publicID != "" {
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
	for _, prior := range candidates {
		if prior.GUID == episode.GUID ||
			(episode.MediumURL != "" && episode.MediumURL == prior.MediumURL) ||
			(episode.Link != "" && episode.Link == prior.Link) {
			return true
		}
	}
	return matchPriorPublicEpisode(xiaoyuzhouEpisodePathSegment(item.Link), episode, candidates) != nil
}
