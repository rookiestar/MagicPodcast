package sync

import (
	"context"
	"slices"
	"strings"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/podcastindex"

	"github.com/mmcdole/gofeed"
	"golang.org/x/text/unicode/norm"
)

func (s *Service) discoverAlternative(ctx context.Context, podcast *models.Podcast, identity alternativeIdentity, previous string) (address, verification, reason string) {
	if previous != "" {
		ctx = feed.WithForceLiveFeedFetch(ctx)
		// Recheck the verified binding first. It can simply have recovered.
		previousResult, err := s.fetchPublicAlternative(ctx, previous)
		if err == nil && previousResult != nil && previousResult.Feed != nil &&
			!discoveryIdentityConflict(identity, parseITunesID(extractITunesID(previousResult.Feed)), extractPodcastGUID(previousResult.Feed)) &&
			(candidateFeedMetadataEvidence(identity, previousResult.Feed) ||
				hasDiscoveryEpisodeMatches(s.discoveryEpisodeEvidence(ctx, podcast), previousResult.Feed.Items)) {
			return previous, feed.IdentityVerificationVerifiedMetadata, ""
		}
	}
	candidates, err := s.podcastIndexQuery.FindCandidatesByIdentityContext(ctx, identity.itunesID, identity.podcastGUID)
	if err != nil {
		return "", "", "candidate_query_error"
	}
	var reference []*gofeed.Item
	if identity.author == "" || identity.title == "" {
		if id := xiaoyuzhouSubscribedPodcastID(podcast); id != "" {
			if public, err := s.feedFetcher.FetchXiaoyuzhouPublicList(ctx, id); err == nil {
				identity.title = public.Feed.Title
				if public.Feed.Author != nil {
					identity.author = public.Feed.Author.Name
				}
				reference = public.Feed.Items
			}
		}
	}
	name := strings.TrimSpace(identity.title)
	author := publicEpisodeTitle(identity.author)
	seen := map[string]bool{feed.CanonicalizeURL(previous): true}
	stable := make([]*podcastindex.PodcastInfo, 0)
	for _, candidate := range filterAlternativeCandidates(candidates, podcast.FeedURL) {
		if !candidateIdentityCompatible(candidate, identity) {
			return "", "", "identity_conflict"
		}
		key := feed.CanonicalizeURL(candidate.FeedURL)
		if seen[key] || !feed.IsPublicAlternativeURL(candidate.FeedURL) {
			continue
		}
		seen[key] = true
		stable = append(stable, candidate)
	}
	if len(stable) > 0 {
		return s.verifyDiscoveryCandidates(ctx, podcast, identity, stable, true, reference)
	}
	if name == "" {
		return "", "", "insufficient_evidence"
	}
	titles := []string{name}
	if normalized := norm.NFKC.String(name); normalized != name {
		titles = append(titles, normalized)
	}
	candidates = nil
	if author != "" {
		candidates, err = s.podcastIndexQuery.FindAlternativeTitles(ctx, titles)
		if err != nil {
			return "", "", "candidate_query_error"
		}
	}
	byName := make([]*podcastindex.PodcastInfo, 0)
	for _, candidate := range filterAlternativeCandidates(candidates, podcast.FeedURL) {
		key := feed.CanonicalizeURL(candidate.FeedURL)
		if seen[key] || !feed.IsPublicAlternativeURL(candidate.FeedURL) ||
			publicEpisodeTitle(candidate.Author) != author || publicEpisodeTitle(candidate.Title) != publicEpisodeTitle(name) ||
			discoveryIdentityConflict(identity, candidate.ITunesID, candidate.PodcastGUID) {
			continue
		}
		seen[key] = true
		byName = append(byName, candidate)
	}
	if len(byName) == 0 && feed.IsPublicAlternativeURL(podcast.Link) &&
		feed.CanonicalizeURL(podcast.Link) != feed.CanonicalizeURL(podcast.FeedURL) {
		for _, address := range s.publicAlternativeFetcher.DiscoverWebsiteRSS(ctx, podcast.Link) {
			key := feed.CanonicalizeURL(address)
			if seen[key] || key == feed.CanonicalizeURL(podcast.FeedURL) {
				continue
			}
			seen[key] = true
			byName = append(byName, &podcastindex.PodcastInfo{FeedURL: address})
		}
	}
	return s.verifyDiscoveryCandidates(ctx, podcast, identity, byName, false, reference)
}

func discoveryIdentityConflict(identity alternativeIdentity, itunesID int, guid string) bool {
	return (identity.itunesID > 0 && itunesID > 0 && identity.itunesID != itunesID) ||
		(identity.podcastGUID != "" && guid != "" && identity.podcastGUID != normalizeIdentity(guid))
}

func (s *Service) verifyDiscoveryCandidates(ctx context.Context, podcast *models.Podcast, identity alternativeIdentity, candidates []*podcastindex.PodcastInfo, stable bool, evidence []*gofeed.Item) (address, verification, reason string) {
	if len(candidates) == 0 {
		return "", "", "no_candidates"
	}
	if len(candidates) > 3 {
		return "", "", "ambiguous_candidates"
	}
	if !stable {
		if len(evidence) < 2 {
			evidence = s.discoveryEpisodeEvidence(ctx, podcast)
		}
		if len(evidence) < 2 {
			return "", "", "insufficient_evidence"
		}
	}
	reason = "insufficient_evidence"
	for _, candidate := range candidates {
		result, err := s.fetchPublicAlternative(ctx, candidate.FeedURL)
		if err != nil || result == nil || result.Feed == nil {
			reason = "probe_failed"
			continue
		}
		parsed := result.Feed
		if discoveryIdentityConflict(identity, parseITunesID(extractITunesID(parsed)), extractPodcastGUID(parsed)) {
			continue
		}
		match := feed.IdentityVerificationVerifiedEpisode
		if stable && candidateFeedMetadataEvidence(identity, parsed) {
			match = feed.IdentityVerificationVerifiedMetadata
		} else {
			if stable && evidence == nil {
				evidence = s.discoveryEpisodeEvidence(ctx, podcast)
			}
			if !hasDiscoveryEpisodeMatches(evidence, parsed.Items) {
				continue
			}
		}
		if address != "" {
			return "", "", "ambiguous_candidates"
		}
		address, verification = candidate.FeedURL, match
	}
	if reason == "probe_failed" && len(candidates) > 1 {
		return "", "", reason
	}
	if address != "" {
		return address, verification, ""
	}
	return "", "", reason
}

func (s *Service) discoveryEpisodeEvidence(ctx context.Context, podcast *models.Podcast) []*gofeed.Item {
	var rows []models.Episode
	s.db.WithContext(ctx).Select("title", "published_date").Where("podcast_id = ?", podcast.ID).
		Order("published_date DESC").Limit(25).Find(&rows)
	evidence := make([]*gofeed.Item, 0, len(rows))
	for _, row := range rows {
		evidence = append(evidence, &gofeed.Item{Title: row.Title, PublishedParsed: &row.PublishedDate})
	}
	if len(evidence) < 2 {
		if id := xiaoyuzhouSubscribedPodcastID(podcast); id != "" {
			if public, err := s.feedFetcher.FetchXiaoyuzhouPublicList(ctx, id); err == nil {
				evidence = append(evidence, public.Feed.Items...)
			}
		}
	}
	return evidence
}

func hasDiscoveryEpisodeMatches(evidence, items []*gofeed.Item) bool {
	matched := make(map[string]bool)
	for _, item := range items {
		if item == nil || item.PublishedParsed == nil {
			continue
		}
		title := publicEpisodeTitle(item.Title)
		if len([]rune(title)) < 5 || matched[title] {
			continue
		}
		if slices.ContainsFunc(evidence, func(known *gofeed.Item) bool {
			return known.PublishedParsed != nil && !known.PublishedParsed.IsZero() &&
				known.PublishedParsed.Sub(*item.PublishedParsed).Abs() < 24*time.Hour &&
				title == publicEpisodeTitle(known.Title)
		}) {
			matched[title] = true
			if len(matched) >= 2 {
				return true
			}
		}
	}
	return false
}
