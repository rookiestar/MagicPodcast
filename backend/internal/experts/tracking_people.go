package experts

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"magicpodcast/internal/models"
	pi "magicpodcast/internal/personidentity"
)

type trackedPeople struct {
	db   *gorm.DB
	base PeopleSource
}

type trackingReader interface {
	TrackingSources(context.Context, uint) (pi.EpisodeSources, error)
	TrackingSuggest(context.Context, pi.EpisodeSources) ([]pi.ReviewMatch, error)
}

// TrackingPeople extends expert and expert-mention reads only. It never writes
// speaker drafts, human confirmations or global search attribution.
func TrackingPeople(db *gorm.DB, base PeopleSource) PeopleSource {
	return &trackedPeople{db: db, base: base}
}

type trackingEpisode struct {
	ID, PodcastID, ArtifactID, Revision, DraftID, DraftRevision       uint
	Title, ShowNotes, PodcastTitle, PodcastAuthor, PodcastDescription string
	Overrides, Confirmations, DraftUpdated, Published                 string
}

func (ep trackingEpisode) version() string { return fmt.Sprintf("artifact-%d", ep.ArtifactID) }

// Fingerprint uses the actual current publication, speaker generation,
// corrections and identity-relevant metadata. A stale lease or review must
// never commit over a newer generation, even while the expert is paused.
func trackingEpisodes(db *gorm.DB, id uint) ([]trackingEpisode, error) {
	q := trackingEpisodesQuery(db)
	if id != 0 {
		q = q.Where("e.id=?", id)
	}
	var episodes []trackingEpisode
	err := q.Order("a.id DESC").Scan(&episodes).Error
	return episodes, err
}

func trackingEpisodesQuery(db *gorm.DB) *gorm.DB {
	return db.Table("episode_artifact_sets a").
		Joins("JOIN episodes e ON e.id=a.episode_id AND e.deleted_at IS NULL").
		Joins("JOIN podcasts p ON p.id=e.podcast_id AND p.deleted_at IS NULL").
		Joins("LEFT JOIN person_preparations pp ON pp.episode_id=e.id").
		Joins("LEFT JOIN person_drafts d ON d.id=(SELECT max(id) FROM person_drafts WHERE episode_id=e.id)").
		Where("a.is_current=1 AND length(a.transcript_sha256)=64").
		Select(`e.id,e.podcast_id,a.id AS artifact_id,e.title,e.show_notes,cast(e.published_date as text) AS published,
			p.title AS podcast_title,p.author AS podcast_author,p.description AS podcast_description,
			pp.revision,d.id AS draft_id,d.revision AS draft_revision,cast(d.updated_at as text) AS draft_updated,
			(SELECT max(updated_at) FROM person_appearance_overrides WHERE episode_id=e.id) AS overrides,
			(SELECT max(updated_at) FROM person_user_confirmations WHERE episode_id=e.id) AS confirmations`)
}

func trackingEpisodesByIDs(db *gorm.DB, ids []uint) (map[uint]trackingEpisode, error) {
	result := make(map[uint]trackingEpisode, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var episodes []trackingEpisode
	if err := trackingEpisodesQuery(db).Where("e.id IN ?", ids).Order("a.id DESC").Scan(&episodes).Error; err != nil {
		return nil, err
	}
	for _, ep := range episodes {
		if _, exists := result[ep.ID]; exists {
			return nil, ErrSourcesChanged
		}
		result[ep.ID] = ep
	}
	return result, nil
}

func currentTrackingEpisode(db *gorm.DB, id uint, snapshot string) (trackingEpisode, error) {
	eps, err := trackingEpisodes(db, id)
	if err != nil {
		return trackingEpisode{}, err
	}
	if len(eps) != 1 || trackingDigest(eps[0]) != snapshot {
		return trackingEpisode{}, ErrSourcesChanged
	}
	return eps[0], nil
}

func (p *trackedPeople) profile(ctx Ctx, id uint) (trackingProfile, error) {
	db := p.db.WithContext(ctx)
	var expert models.Expert
	if err := db.First(&expert, id).Error; err != nil {
		return trackingProfile{}, err
	}
	var aliases []string
	if err := db.Model(&models.ExpertAlias{}).Where("expert_id=?", id).Pluck("alias", &aliases).Error; err != nil {
		return trackingProfile{}, err
	}
	profile := trackingProfile{ExpertID: id, Names: map[string]bool{}}
	addNames := func(names ...string) {
		for _, name := range names {
			if n := strings.ToLower(strings.TrimSpace(name)); n != "" {
				profile.Names[n] = true
			}
		}
	}
	addNames(expert.DisplayName)
	addNames(aliases...)
	var rows []models.ExpertAppearance
	if err := db.Where("expert_id=? AND status=? AND basis=? AND added_via<>?", id, models.ExpertAppearanceActive, models.ExpertBasisUserConfirmed, "tracking").Order("id").Find(&rows).Error; err != nil {
		return trackingProfile{}, err
	}
	for _, row := range rows {
		view, err := p.base.ListEpisodePeople(ctx, row.EpisodeID)
		if err != nil {
			continue
		}
		for _, person := range view.People {
			if person.ID != row.PersonID || person.Status != pi.StatusConfirmed || person.ConfirmedSpeech == 0 {
				continue
			}
			var ep models.Episode
			if err := db.Select("id", "podcast_id").First(&ep, row.EpisodeID).Error; err != nil {
				continue
			}
			addNames(person.DisplayName)
			addNames(person.Aliases...)
			anchor := ""
			if view.PreparationState == "ready" {
				anchor = pi.TrackingAnchor(person.DisplayName, person.EvidenceLocator)
			}
			profile.Seeds = append(profile.Seeds, trackingSeed{row.ID, row.EpisodeID, row.PersonID, ep.PodcastID, person.DisplayName, anchor})
		}
	}
	return profile, nil
}

func (p *trackedPeople) sources(ctx Ctx, view *pi.EpisodePeople) (pi.EpisodeSources, error) {
	reader, ok := p.base.(trackingReader)
	if !ok {
		return pi.EpisodeSources{}, nil
	}
	src, err := reader.TrackingSources(ctx, view.EpisodeID)
	if err != nil {
		return src, err
	}
	if src.SourceVersion != view.SourceVersion {
		return src, ErrSourcesChanged
	}
	if len(view.Attributions) == 0 {
		for _, seg := range src.Segments {
			view.Attributions = append(view.Attributions, pi.AttributionView{SourceKind: pi.SourceTranscript, SourceVersion: src.SourceVersion,
				FragmentOrder: seg.Order, SpeakerLabel: seg.SpeakerLabel, StartMS: seg.StartMS, Text: seg.Text, Status: pi.StatusPending})
		}
	}
	for _, seg := range src.Segments {
		if seg.NeedsReview || seg.OverlapSpeaker != "" {
			if view.SpeakerExceptions == nil {
				view.SpeakerExceptions = map[int]bool{}
			}
			view.SpeakerExceptions[seg.Order] = true
		}
	}
	return src, nil
}

type trackingOverlay struct {
	person pi.PersonView
	facts  []pi.AttributionFact
}

func (p *trackedPeople) overlays(ctx Ctx, view pi.EpisodePeople, id uint) ([]trackingOverlay, error) {
	db := p.db.WithContext(ctx)
	var rows []models.ExpertTracking
	q := db.Table("expert_tracking t").Select("t.*").
		Joins("JOIN expert_appearances a ON a.id=t.appearance_id AND a.episode_id=t.episode_id AND a.expert_id=t.expert_id AND a.status='active' AND a.deleted_at IS NULL").
		Joins("JOIN experts e ON e.id=t.expert_id AND e.deleted_at IS NULL").
		Where("t.episode_id=? AND t.status IN ?", view.EpisodeID, []string{trackVerified, trackConfirmed})
	if id != 0 {
		q = q.Where("a.person_id=?", id)
	}
	if err := q.Scan(&rows).Error; err != nil {
		return nil, err
	}
	var out []trackingOverlay
	for _, row := range rows {
		d := decisionOf(row)
		if d.Existing || d.SpeechDigest == "" || id != 0 && d.PersonID != id {
			continue
		}
		if _, err := currentTrackingEpisode(db, row.EpisodeID, row.Snapshot); err != nil {
			continue
		}
		profile, err := p.profile(ctx, row.ExpertID)
		if err != nil || trackingDigest(profile) != row.Profile {
			continue
		}
		if len(view.Attributions) == 0 {
			if _, err := p.sources(ctx, &view); err != nil {
				continue
			}
		}
		facts := d.resolve(view)
		if len(facts) == 0 {
			continue
		}
		kind := models.ExpertBasisSystemVerified
		if row.Status == trackConfirmed {
			kind = models.ExpertBasisUserConfirmed
		}
		out = append(out, trackingOverlay{pi.PersonView{ID: d.PersonID, DisplayName: d.Name, Role: d.Role,
			Status: pi.StatusConfirmed, StatusReason: d.Reason, EvidenceKind: kind, ConfirmedSpeech: len(facts)}, facts})
	}
	return out, nil
}

func (p *trackedPeople) ListEpisodesPeopleSummary(ctx Ctx, episodeIDs []uint) (map[uint]pi.EpisodePeopleSummary, error) {
	result := make(map[uint]pi.EpisodePeopleSummary, len(episodeIDs))
	if len(episodeIDs) == 0 {
		return result, nil
	}
	if summarizer, ok := p.base.(peopleSummarySource); ok {
		var err error
		result, err = summarizer.ListEpisodesPeopleSummary(ctx, episodeIDs)
		if err != nil {
			return nil, err
		}
	} else {
		for _, episodeID := range episodeIDs {
			view, err := p.base.ListEpisodePeople(ctx, episodeID)
			if err != nil {
				return nil, err
			}
			result[episodeID] = pi.EpisodePeopleSummary{
				EpisodeID:      view.EpisodeID,
				SourceVersion:  view.SourceVersion,
				People:         view.People,
				ExcludedPeople: view.ExcludedPeople,
			}
		}
	}
	var overlayEpisodes []uint
	if err := p.db.WithContext(ctx).Table("expert_tracking t").
		Distinct("t.episode_id").
		Joins("JOIN expert_appearances a ON a.id=t.appearance_id AND a.episode_id=t.episode_id AND a.expert_id=t.expert_id AND a.status='active' AND a.deleted_at IS NULL").
		Joins("JOIN experts e ON e.id=t.expert_id AND e.deleted_at IS NULL").
		Where("t.episode_id IN ? AND t.status IN ?", episodeIDs, []string{trackVerified, trackConfirmed}).
		Pluck("t.episode_id", &overlayEpisodes).Error; err != nil {
		return nil, err
	}
	for _, episodeID := range overlayEpisodes {
		view, err := p.ListEpisodePeople(ctx, episodeID)
		if err != nil {
			return nil, err
		}
		result[episodeID] = pi.EpisodePeopleSummary{
			EpisodeID:      view.EpisodeID,
			SourceVersion:  view.SourceVersion,
			People:         view.People,
			ExcludedPeople: view.ExcludedPeople,
		}
	}
	return result, nil
}

func (p *trackedPeople) ConfirmedHitSpeakers(ctx Ctx, hits []pi.FragmentSpeakerQuery) (map[uint]uint, error) {
	if resolver, ok := p.base.(hitSpeakerResolver); ok {
		return resolver.ConfirmedHitSpeakers(ctx, hits)
	}
	return nil, nil
}

func (p *trackedPeople) ListEpisodePeople(ctx Ctx, episodeID uint) (pi.EpisodePeople, error) {
	view, err := p.base.ListEpisodePeople(ctx, episodeID)
	if err != nil {
		return view, err
	}
	overlays, err := p.overlays(ctx, view, 0)
	if err != nil {
		return view, err
	}
	for _, overlay := range overlays {
		found := false
		for i, person := range view.People {
			if person.ID == overlay.person.ID {
				if person.Status != pi.StatusConfirmed {
					view.People[i] = overlay.person
				}
				found = true
				break
			}
		}
		if !found {
			view.People = append(view.People, overlay.person)
		}
	}
	return view, nil
}

func (p *trackedPeople) ReliableSpeech(ctx Ctx, episodeID, personID uint) ([]pi.AttributionFact, error) {
	facts, err := p.base.ReliableSpeech(ctx, episodeID, personID)
	if err != nil || len(facts) > 0 {
		return facts, err
	}
	view, err := p.base.ListEpisodePeople(ctx, episodeID)
	if err != nil {
		return nil, err
	}
	overlays, err := p.overlays(ctx, view, personID)
	if err != nil || len(overlays) != 1 {
		return nil, err
	}
	return overlays[0].facts, nil
}

// EvidencePeople is a read-only presentation for Wiki citations. It never
// changes the identity editor's attribution or sets UserConfirmed on an overlay.
func (s *Service) EvidencePeople(ctx Ctx, expertID, episodeID uint) (pi.EpisodePeople, error) {
	view, err := s.people.ListEpisodePeople(ctx, episodeID)
	if err != nil {
		return pi.EpisodePeople{}, err
	}
	if len(view.Attributions) == 0 {
		if p, ok := s.people.(*trackedPeople); ok {
			if _, err := p.sources(ctx, &view); err != nil {
				return pi.EpisodePeople{}, err
			}
		}
	}
	e, err := s.chatEvidence(ctx, expertID, episodeID)
	if err != nil {
		return pi.EpisodePeople{}, err
	}
	view.Draft = nil
	view.Attributions = append([]pi.AttributionView{}, view.Attributions...)
	valid := map[int]ChatSource{}
	for _, source := range e.sources {
		if source.Kind == "podcast" && source.EpisodeID == episodeID && source.SourceVersion == view.SourceVersion {
			valid[source.FragmentOrder] = source
		}
	}
	for i := range view.Attributions {
		a := &view.Attributions[i]
		a.EvidenceKind = ""
		src, ok := valid[a.FragmentOrder]
		if !ok || a.SourceKind != pi.SourceTranscript || a.SourceVersion != src.SourceVersion || strings.TrimSpace(a.Text) != src.Quote || a.PersonID != nil && *a.PersonID != src.PersonID {
			continue
		}
		a.PersonID = &src.PersonID
		a.Status = pi.StatusConfirmed
		a.Text = src.Quote
		a.EvidenceKind = "expert_verified"
	}
	return view, nil
}
