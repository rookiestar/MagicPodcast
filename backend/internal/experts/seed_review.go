package experts

import (
	"fmt"

	"gorm.io/gorm"
	"magicpodcast/internal/models"
	pi "magicpodcast/internal/personidentity"
)

func splitForReview(input []AppearanceSeed, requireDirect bool) ([]AppearanceSeed, []AppearanceSeed, error) {
	var direct, waiting []AppearanceSeed
	byEpisode := map[uint]AppearanceSeed{}
	for _, seed := range input {
		if seed.EpisodeID == 0 || seed.PersonID == 0 {
			return nil, nil, ErrInvalidExpertRequest
		}
		if prev, found := byEpisode[seed.EpisodeID]; found && prev != seed {
			return nil, nil, fmt.Errorf("%w: 同一集有多位发言人或核对状态冲突", ErrExpertConflict)
		}
		byEpisode[seed.EpisodeID] = seed
		if seed.Pending {
			waiting = append(waiting, seed)
		} else {
			direct = append(direct, seed)
		}
	}
	if requireDirect && len(direct) == 0 && len(waiting) > 0 {
		return nil, nil, fmt.Errorf("%w: 至少保留一个已核对出场", ErrInvalidExpertRequest)
	}
	return normalizeSeeds(direct), normalizeSeeds(waiting), nil
}

func recheckSelected(tx *gorm.DB, rows []SeedPreview, expertID uint) error {
	for _, row := range rows {
		if row.snapshot != "" {
			if _, err := currentTrackingEpisode(tx, row.EpisodeID, row.snapshot); err != nil {
				return err
			}
		}
		var count int64
		query := tx.Model(&models.ExpertAppearance{}).Where("episode_id=? AND status=?", row.EpisodeID, models.ExpertAppearanceActive)
		if expertID != 0 {
			query = query.Where("expert_id=? OR person_id=?", expertID, row.PersonID)
		} else {
			query = query.Where("person_id=?", row.PersonID)
		}
		if err := query.Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrSourcesChanged
		}
	}
	return nil
}

type reviewQueue struct {
	rows      []SeedPreview
	decisions map[uint]trackingDecision
	people    map[uint]pi.EpisodePeople
}

type reviewPeople struct {
	PeopleSource
	views map[uint]pi.EpisodePeople
}

func (p reviewPeople) ListEpisodePeople(_ Ctx, id uint) (pi.EpisodePeople, error) {
	v, ok := p.views[id]
	if !ok {
		return v, ErrSourcesChanged
	}
	return v, nil
}

func (s *Service) prepareReview(ctx Ctx, waiting []AppearanceSeed, id uint, accepted []AppearanceSeed) (reviewQueue, error) {
	var queue reviewQueue
	if len(waiting) == 0 {
		return queue, nil
	}
	p, ok := s.people.(*trackedPeople)
	if !ok {
		return queue, ErrInvalidExpertRequest
	}
	rows, err := s.validateSeeds(ctx, waiting)
	if err != nil {
		return queue, err
	}
	queue = reviewQueue{rows: rows, decisions: map[uint]trackingDecision{}, people: map[uint]pi.EpisodePeople{}}
	for _, item := range accepted {
		v, err := p.base.ListEpisodePeople(ctx, item.EpisodeID)
		if err != nil {
			return queue, err
		}
		queue.people[item.EpisodeID] = v
	}
	if id != 0 {
		var links []models.ExpertAppearance
		if err := s.db.Where("expert_id=? AND status=?", id, models.ExpertAppearanceActive).Find(&links).Error; err != nil {
			return queue, err
		}
		for _, a := range links {
			if _, ok := queue.people[a.EpisodeID]; ok {
				continue
			}
			if v, err := p.base.ListEpisodePeople(ctx, a.EpisodeID); err == nil {
				queue.people[a.EpisodeID] = v
			}
		}
	}
	for i, row := range rows {
		if row.Holder != nil || row.snapshot == "" || waiting[i].Reviewed == "" {
			return queue, ErrSourcesChanged
		}
		view, err := p.base.ListEpisodePeople(ctx, row.EpisodeID)
		if err != nil {
			return queue, err
		}
		if view.SourceVersion != row.source {
			return queue, ErrSourcesChanged
		}
		d := trackingDecision{Name: row.PersonName, PersonID: row.PersonID, Version: row.source, Existing: true, SelectedForReview: true, Reason: "建档时暂留，请比对本人身份和发言。"}
		if _, err := p.sources(ctx, &view); err != nil {
			d.Warning = "逐字稿暂不可用，需回单集核对。"
			queue.decisions[row.EpisodeID] = d
			continue
		}
		for _, a := range view.Attributions {
			if a.SourceKind == pi.SourceTranscript && a.SourceVersion == view.SourceVersion && a.PersonID != nil && *a.PersonID == row.PersonID && a.UserConfirmed && a.Status == pi.StatusConfirmed {
				if view.SplitSpeakers[a.SpeakerLabel] || view.SpeakerExceptions[a.FragmentOrder] || hasTrackingConflict(a.Text) {
					d.Orders = nil
					d.Warning = "发言有混声、代班或转述线索，需回单集逐段核对。"
					break
				}
				d.Orders = append(d.Orders, a.FragmentOrder)
			}
		}
		if facts := d.resolve(view); len(facts) > 0 {
			d.SpeechDigest = trackingDigest(facts)
		} else if d.Warning == "" {
			d.Warning = "本人发言不足，需返回单集核对。"
		}
		queue.decisions[row.EpisodeID] = d
	}
	return queue, nil
}

func (s *Service) queueReview(ctx Ctx, tx *gorm.DB, id uint, queue reviewQueue) error {
	if len(queue.rows) == 0 {
		return nil
	}
	if err := recheckSelected(tx, queue.rows, id); err != nil {
		return err
	}
	p := trackedPeople{db: tx, base: reviewPeople{s.people, queue.people}}
	profile, err := p.profile(ctx, id)
	if err != nil {
		return err
	}
	for _, preview := range queue.rows {
		var row models.ExpertTracking
		if err := tx.Where("expert_id=? AND episode_id=?", id, preview.EpisodeID).Find(&row).Error; err != nil {
			return err
		}
		if row.Status == trackRejected || row.Status == trackRunning || row.AppearanceID != 0 || ((row.Status == trackDeferred || awaitingManualDecision(row)) && (decisionOf(row).PersonID != preview.PersonID || row.Snapshot != preview.snapshot)) {
			return ErrSourcesChanged
		}
		if row.ID != 0 && (row.Status == trackDeferred || row.Status == trackReview || row.Status == trackConflict) && row.Snapshot == preview.snapshot && (row.Profile == trackingDigest(profile) || awaitingManualDecision(row)) && decisionOf(row).PersonID == preview.PersonID {
			continue
		}
		row.ExpertID, row.EpisodeID, row.Profile, row.Snapshot = id, preview.EpisodeID, trackingDigest(profile), preview.snapshot
		decision := queue.decisions[row.EpisodeID]
		status := trackReview
		if decision.SpeechDigest == "" {
			status = trackConflict
		}
		if err := s.writeTracking(tx, &row, status, decision, true); err != nil {
			return err
		}
	}
	return nil
}
