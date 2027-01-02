package personidentity

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"magicpodcast/internal/models"
	"magicpodcast/internal/utils"
)

// EpisodePeopleSummary carries episode-level confirmed/excluded participants and
// current source version without loading full transcript attributions, drafts or
// reading-speaker files.
type EpisodePeopleSummary struct {
	EpisodeID      uint
	SourceVersion  string
	People         []PersonView
	ExcludedPeople []PersonView
}

// FragmentSpeakerQuery identifies a single content-search hit fragment whose
// confirmed non-excluded speaker should be resolved.
type FragmentSpeakerQuery struct {
	EpisodeID     uint
	SourceVersion string
	FragmentOrder int
	Hit           string
}

func uniqueUintIDs(ids []uint) []uint {
	seen := make(map[uint]bool, len(ids))
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// ListEpisodesPeopleSummary returns current confirmed/excluded participant
// summaries for a batch of episodes in a fixed small number of SQL queries.
// It matches ListEpisodePeople's visibility, version, confirmation, override
// and role rules without loading full speech texts, drafts or transcript files.
func (s *Service) ListEpisodesPeopleSummary(ctx context.Context, episodeIDs []uint) (map[uint]EpisodePeopleSummary, error) {
	uniqueIDs := uniqueUintIDs(episodeIDs)
	result := make(map[uint]EpisodePeopleSummary, len(uniqueIDs))
	if len(uniqueIDs) == 0 {
		return result, nil
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		type episodeMetaRow struct {
			ID                 uint
			EpisodeTitle       string
			ShowNotes          string
			PublishedAt        time.Time
			PodcastTitle       string
			PodcastAuthor      string
			PodcastDescription string
		}
		var metaRows []episodeMetaRow
		if err := tx.Table("episodes e").
			Select("e.id, e.title AS episode_title, e.show_notes, e.published_date AS published_at, p.title AS podcast_title, p.author AS podcast_author, p.description AS podcast_description").
			Joins("JOIN podcasts p ON p.id = e.podcast_id AND p.deleted_at IS NULL").
			Where("e.deleted_at IS NULL AND e.id IN ?", uniqueIDs).
			Scan(&metaRows).Error; err != nil {
			return fmt.Errorf("load episode summary metadata: %w", err)
		}
		if len(metaRows) == 0 {
			return nil
		}
		validIDs := make([]uint, 0, len(metaRows))
		metaByEp := make(map[uint]episodeMetaRow, len(metaRows))
		for _, row := range metaRows {
			validIDs = append(validIDs, row.ID)
			metaByEp[row.ID] = row
		}

		// Resolve current transcript attribution version matching currentAttributionVersion.
		type artifactRow struct {
			ID        uint
			EpisodeID uint
			IsCurrent bool
		}
		var artifacts []artifactRow
		if err := tx.Table("episode_artifact_sets").
			Select("id, episode_id, is_current").
			Where("episode_id IN ?", validIDs).
			Scan(&artifacts).Error; err != nil {
			return fmt.Errorf("load current artifacts: %w", err)
		}
		hasArtifact := make(map[uint]bool, len(validIDs))
		versions := make(map[uint]string, len(validIDs))
		for _, art := range artifacts {
			hasArtifact[art.EpisodeID] = true
			if art.IsCurrent {
				versions[art.EpisodeID] = fmt.Sprintf("artifact-%d", art.ID)
			}
		}
		for _, epID := range validIDs {
			if hasArtifact[epID] {
				if _, ok := versions[epID]; !ok {
					versions[epID] = "unavailable"
				}
			} else {
				versions[epID] = currentAttributionVersion(tx, epID, SourceTranscript)
			}
			result[epID] = EpisodePeopleSummary{
				EpisodeID:      epID,
				SourceVersion:  versions[epID],
				People:         []PersonView{},
				ExcludedPeople: []PersonView{},
			}
		}

		var prepRows []models.PersonPreparation
		if err := tx.Where("episode_id IN ?", validIDs).Find(&prepRows).Error; err != nil {
			return fmt.Errorf("load person preparations: %w", err)
		}
		prepared := make(map[uint]bool, len(prepRows))
		for _, state := range prepRows {
			if state.AlgorithmVersion != models.CurrentIdentityAlgorithm || state.SourceVersion != versions[state.EpisodeID] {
				continue
			}
			m := metaByEp[state.EpisodeID]
			md := preparationMetadata{
				PodcastTitle:       m.PodcastTitle,
				PodcastAuthor:      m.PodcastAuthor,
				PodcastDescription: utils.HTMLToMarkdown(m.PodcastDescription),
				EpisodeTitle:       m.EpisodeTitle,
				ShowNotes:          utils.HTMLToMarkdown(m.ShowNotes),
				PublishedAt:        m.PublishedAt,
			}
			prepared[state.EpisodeID] = (state.MetadataDigest == md.digest())
		}

		var allAppearances []models.EpisodeAppearance
		if err := tx.Where("episode_id IN ?", validIDs).Order("episode_id ASC, id ASC").Find(&allAppearances).Error; err != nil {
			return fmt.Errorf("list summary appearances: %w", err)
		}
		appearancesByEp := make(map[uint][]models.EpisodeAppearance, len(validIDs))
		for _, app := range allAppearances {
			if app.SourceVersion == versions[app.EpisodeID] {
				appearancesByEp[app.EpisodeID] = append(appearancesByEp[app.EpisodeID], app)
			}
		}
		if len(appearancesByEp) == 0 {
			return nil
		}

		var nameConfs []models.PersonUserConfirmation
		if err := tx.Where("episode_id IN ? AND kind = ?", validIDs, models.PersonConfirmationKindName).Find(&nameConfs).Error; err != nil {
			return fmt.Errorf("load summary person confirmations: %w", err)
		}
		nameConfirmed := make(map[uint]map[uint]bool, len(validIDs))
		for _, conf := range nameConfs {
			if conf.PersonID == nil {
				continue
			}
			if nameConfirmed[conf.EpisodeID] == nil {
				nameConfirmed[conf.EpisodeID] = map[uint]bool{}
			}
			nameConfirmed[conf.EpisodeID][*conf.PersonID] = true
		}

		var overrideRows []models.PersonAppearanceOverride
		if err := tx.Where("episode_id IN ?", validIDs).Find(&overrideRows).Error; err != nil {
			return fmt.Errorf("load summary appearance overrides: %w", err)
		}
		overrides := make(map[uint]map[uint]models.PersonAppearanceOverride, len(validIDs))
		for _, ov := range overrideRows {
			if overrides[ov.EpisodeID] == nil {
				overrides[ov.EpisodeID] = map[uint]models.PersonAppearanceOverride{}
			}
			overrides[ov.EpisodeID][ov.PersonID] = ov
		}

		// Collect eligible appearances and needed person IDs.
		personIDs := make([]uint, 0)
		personSeen := make(map[uint]bool)
		activeEpisodes := make([]uint, 0, len(appearancesByEp))
		activeEpSeen := make(map[uint]bool, len(appearancesByEp))
		for _, epID := range validIDs {
			eligible := appearancesByEp[epID][:0]
			for _, app := range appearancesByEp[epID] {
				confirmed := nameConfirmed[epID][app.PersonID]
				ov := overrides[epID][app.PersonID]
				if !confirmed && (!prepared[epID] || app.Status != StatusPending) && !ov.Excluded {
					continue
				}
				eligible = append(eligible, app)
				if !personSeen[app.PersonID] {
					personSeen[app.PersonID] = true
					personIDs = append(personIDs, app.PersonID)
				}
				if !ov.Excluded && !activeEpSeen[epID] {
					activeEpSeen[epID] = true
					activeEpisodes = append(activeEpisodes, epID)
				}
			}
			appearancesByEp[epID] = eligible
		}
		if len(personIDs) == 0 {
			return nil
		}

		var peopleRows []models.Person
		if err := tx.Where("id IN ?", personIDs).Find(&peopleRows).Error; err != nil {
			return fmt.Errorf("load summary people: %w", err)
		}
		peopleByID := make(map[uint]models.Person, len(peopleRows))
		for _, p := range peopleRows {
			peopleByID[p.ID] = p
		}

		var aliasRows []models.PersonAlias
		if err := tx.Where("person_id IN ?", personIDs).Order("id ASC").Find(&aliasRows).Error; err != nil {
			return fmt.Errorf("load summary aliases: %w", err)
		}
		aliasesByPerson := make(map[uint][]string, len(personIDs))
		for _, row := range aliasRows {
			aliasesByPerson[row.PersonID] = append(aliasesByPerson[row.PersonID], row.Alias)
		}

		type speechCountKey struct {
			episodeID uint
			personID  uint
		}
		type speechCountRow struct {
			EpisodeID       uint
			PersonID        uint
			ConfirmedSpeech int
			PendingSpeech   int
		}
		speechCounts := make(map[speechCountKey]speechCountRow)
		if len(activeEpisodes) > 0 {
			clauses := make([]string, 0, len(activeEpisodes))
			args := make([]any, 0, len(activeEpisodes)*3)
			for _, epID := range activeEpisodes {
				ver := versions[epID]
				if ver != "" {
					clauses = append(clauses, "(a.episode_id = ? AND a.source_kind = ? AND a.source_version = ?)")
					args = append(args, epID, SourceTranscript, ver)
				} else {
					clauses = append(clauses, "(a.episode_id = ?)")
					args = append(args, epID)
				}
			}
			var countRows []speechCountRow
			querySQL := `SELECT a.episode_id, a.person_id,
				SUM(CASE WHEN a.status = 'confirmed' AND EXISTS (
					SELECT 1 FROM person_user_confirmations c
					WHERE c.episode_id = a.episode_id AND c.kind = 'fragment_attribution'
					  AND c.source_kind = a.source_kind AND c.source_version = a.source_version
					  AND c.fragment_order = a.fragment_order AND c.source_text = a.text AND c.speaker_label = a.speaker_label
				) THEN 1 ELSE 0 END) AS confirmed_speech,
				SUM(CASE WHEN a.status = 'pending' OR (a.status = 'confirmed' AND NOT EXISTS (
					SELECT 1 FROM person_user_confirmations c
					WHERE c.episode_id = a.episode_id AND c.kind = 'fragment_attribution'
					  AND c.source_kind = a.source_kind AND c.source_version = a.source_version
					  AND c.fragment_order = a.fragment_order AND c.source_text = a.text AND c.speaker_label = a.speaker_label
				)) THEN 1 ELSE 0 END) AS pending_speech
				FROM speech_attributions a
				WHERE a.person_id IS NOT NULL AND (` + strings.Join(clauses, " OR ") + `)
				GROUP BY a.episode_id, a.person_id`
			if err := tx.Raw(querySQL, args...).Scan(&countRows).Error; err != nil {
				return fmt.Errorf("aggregate summary speech counts: %w", err)
			}
			for _, row := range countRows {
				speechCounts[speechCountKey{episodeID: row.EpisodeID, personID: row.PersonID}] = row
			}
		}

		for _, epID := range validIDs {
			summary := result[epID]
			for _, app := range appearancesByEp[epID] {
				confirmed := nameConfirmed[epID][app.PersonID]
				ov := overrides[epID][app.PersonID]
				person, exists := peopleByID[app.PersonID]
				if !exists {
					return ErrPersonNotFound
				}
				aliases := aliasesByPerson[person.ID]
				if aliases == nil {
					aliases = []string{}
				}
				view := PersonView{
					ID:              person.ID,
					StableKey:       person.StableKey,
					DisplayName:     person.DisplayName,
					Aliases:         aliases,
					IdentityNote:    person.IdentityNote,
					Role:            app.Role,
					Status:          app.Status,
					StatusReason:    app.StatusReason,
					EvidenceKind:    app.EvidenceKind,
					EvidenceLocator: app.EvidenceLocator,
				}
				if !confirmed {
					view.Status = StatusPending
				}
				if !prepared[epID] {
					view.Role = RoleUnknown
				}
				if ov.Role != nil {
					view.Role = *ov.Role
					view.RoleUserConfirmed = true
				}
				if ov.Excluded {
					summary.ExcludedPeople = append(summary.ExcludedPeople, view)
					continue
				}
				counts := speechCounts[speechCountKey{episodeID: epID, personID: person.ID}]
				view.ConfirmedSpeech = counts.ConfirmedSpeech
				view.PendingSpeech = counts.PendingSpeech
				summary.People = append(summary.People, view)
			}
			result[epID] = summary
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ConfirmedHitSpeakers resolves the confirmed, non-excluded speaker for each
// content-search hit fragment without loading full episode attributions.
func (s *Service) ConfirmedHitSpeakers(ctx context.Context, hits []FragmentSpeakerQuery) (map[uint]uint, error) {
	out := make(map[uint]uint, len(hits))
	filtered := make([]FragmentSpeakerQuery, 0, len(hits))
	for _, hit := range hits {
		if hit.EpisodeID != 0 && hit.SourceVersion != "" && hit.Hit != "" && hit.FragmentOrder >= 0 {
			filtered = append(filtered, hit)
		}
	}
	if len(filtered) == 0 {
		return out, nil
	}
	clauses := make([]string, 0, len(filtered))
	args := make([]any, 0, len(filtered)*4)
	hitByKey := make(map[string]FragmentSpeakerQuery, len(filtered))
	for _, hit := range filtered {
		clauses = append(clauses, "(a.episode_id = ? AND a.source_kind = ? AND a.source_version = ? AND a.fragment_order = ?)")
		args = append(args, hit.EpisodeID, SourceTranscript, hit.SourceVersion, hit.FragmentOrder)
		hitByKey[fmt.Sprintf("%d:%s:%d", hit.EpisodeID, hit.SourceVersion, hit.FragmentOrder)] = hit
	}
	type speakerRow struct {
		EpisodeID     uint
		SourceVersion string
		FragmentOrder int
		PersonID      uint
		Text          string
	}
	var rows []speakerRow
	querySQL := `SELECT a.episode_id, a.source_version, a.fragment_order, a.person_id, a.text
		FROM speech_attributions a
		WHERE a.status = 'confirmed' AND a.person_id IS NOT NULL
		  AND (` + strings.Join(clauses, " OR ") + `)
		  AND EXISTS (
		    SELECT 1 FROM person_user_confirmations c
		    WHERE c.episode_id = a.episode_id AND c.kind = 'fragment_attribution'
		      AND c.source_kind = a.source_kind AND c.source_version = a.source_version
		      AND c.fragment_order = a.fragment_order AND c.source_text = a.text AND c.speaker_label = a.speaker_label
		  )
		  AND NOT EXISTS (
		    SELECT 1 FROM person_appearance_overrides o
		    WHERE o.episode_id = a.episode_id AND o.person_id = a.person_id AND o.excluded = 1
		  )`
	if err := s.db.WithContext(ctx).Raw(querySQL, args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("resolve confirmed hit speakers: %w", err)
	}
	for _, row := range rows {
		hit := hitByKey[fmt.Sprintf("%d:%s:%d", row.EpisodeID, row.SourceVersion, row.FragmentOrder)]
		if strings.Contains(row.Text, hit.Hit) {
			out[row.EpisodeID] = row.PersonID
		}
	}
	return out, nil
}
