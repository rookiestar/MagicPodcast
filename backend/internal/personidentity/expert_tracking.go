package personidentity

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"magicpodcast/internal/airouting"
)

// TrackingSources reads the published transcript even before someone has opened
// the speaker editor. Unlike PrepareCurrent, it never reserves or writes a draft.
func (s *Service) TrackingSources(ctx context.Context, episodeID uint) (EpisodeSources, error) {
	src, err := s.currentSources(ctx, episodeID)
	if err != nil {
		return EpisodeSources{}, err
	}
	m, err := readPreparationMetadata(s.db.WithContext(ctx), episodeID)
	if err != nil {
		return EpisodeSources{}, err
	}
	src.PodcastTitle, src.PodcastDescription, src.PodcastAuthor = m.PodcastTitle, m.PodcastDescription, m.PodcastAuthor
	src.ShowNotes, src.EpisodeTitle = m.ShowNotes, m.EpisodeTitle
	if !m.PublishedAt.IsZero() {
		src.EpisodePublishedDate = m.PublishedAt.Format(time.RFC3339)
	}
	return src, nil
}

func (s *Service) TrackingSuggest(ctx context.Context, src EpisodeSources) ([]ReviewMatch, error) {
	if s.suggester == nil {
		return nil, ErrIdentityUnavailable
	}
	result, err := s.suggester.Suggest(airouting.SubscriptionOnly(ctx), src)
	return result.Matches, err
}

// TrackingAnchor accepts only the two source-backed identities that are
// eligible for cross-episode reuse by matchingIdentityAnchor.
func TrackingAnchor(name, locator string) string {
	key, _ := trackingAnchorEvidence(name, locator)
	return key
}

// SpeechAnchor 只在身份线索与本次已核对的本人原话逐字相符时返回跨集依据。
func SpeechAnchor(name, locator string, speech []AttributionFact) string {
	key, proof := trackingAnchorEvidence(name, locator)
	if key == "" || proof.Source != SourceTranscript {
		return ""
	}
	for _, fact := range speech {
		if fact.Current && fact.Status == StatusConfirmed && fact.SourceKind == SourceTranscript &&
			fact.FragmentOrder == proof.Fragment && strings.Contains(fact.Text, proof.Quote) {
			return key
		}
	}
	return ""
}

func trackingAnchorEvidence(name, locator string) (string, identityEvidence) {
	var p identityProposal
	if json.Unmarshal([]byte(locator), &p) != nil || p.Name != name || p.NameType != "canonical" || p.Status != StatusConfirmed {
		return "", identityEvidence{}
	}
	a := p.IdentityAnchor
	if (a.Kind != "distinctive_affiliation" && a.Kind != "public_profile") ||
		strings.TrimSpace(a.Key) == "" || a.Key == name ||
		!strings.Contains(a.Evidence.Quote, a.Key) || !strings.Contains(a.Evidence.Quote, name) {
		return "", identityEvidence{}
	}
	return a.Kind + ":" + a.Key, a.Evidence
}
