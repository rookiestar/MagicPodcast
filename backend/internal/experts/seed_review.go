package experts

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"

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
	if expertID != 0 {
		if err := checkExclusions(tx, expertID, rows); err != nil {
			return err
		}
		for _, row := range rows {
			if row.Reason == "rejected" {
				return fmt.Errorf("%w: 已人工排除，请在原档案中恢复待核对", ErrExpertConflict)
			}
		}
	}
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
	keys      map[uint]string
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
	input := waiting
	if id == 0 {
		input = append([]AppearanceSeed{accepted[0]}, waiting...)
	}
	rows, err := s.validateSeeds(ctx, input, id)
	if id == 0 && len(rows) > 0 {
		rows = rows[1:]
	}
	if err != nil {
		return queue, err
	}
	queue = reviewQueue{rows: rows, keys: map[uint]string{}, decisions: map[uint]trackingDecision{}, people: map[uint]pi.EpisodePeople{}}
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
		src, sourceErr := p.sources(ctx, &view)
		if sourceErr != nil {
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
		queue.people[row.EpisodeID] = view
		queue.keys[row.EpisodeID] = seedSnapshot(view, row, seedCheckSources(src, view, row.PersonID))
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
		if row.AppearanceID != 0 {
			// 仅本人主动重选自己移出的同一出场时，允许建立新的待核对记录。
			var link models.ExpertAppearance
			if err := tx.Where("id=? AND expert_id=? AND episode_id=? AND person_id=? AND status=?", row.AppearanceID, id, preview.EpisodeID, preview.PersonID, models.ExpertAppearanceWithdrawn).Find(&link).Error; err != nil {
				return err
			}
			if link.ID == 0 {
				return ErrSourcesChanged
			}
			row.AppearanceID = 0
		}
		if row.Status == trackRejected || row.Status == trackRunning || ((row.Status == trackDeferred || awaitingManualDecision(row)) && decisionOf(row).PersonID != preview.PersonID) {
			return ErrSourcesChanged
		}
		if awaitingManualDecision(row) && (row.Status != trackConflict || decisionOf(row).SpeechDigest != "") && row.Snapshot == preview.snapshot && row.Profile == trackingDigest(profile) {
			continue
		}
		row.ExpertID, row.EpisodeID, row.Profile, row.Snapshot = id, preview.EpisodeID, trackingDigest(profile), preview.snapshot
		decision := queue.decisions[row.EpisodeID]
		var removed int64
		if err := tx.Model(&models.ExpertAppearance{}).Where("expert_id=? AND episode_id=? AND status=? AND withdrawn_reason<>?", id, preview.EpisodeID, models.ExpertAppearanceWithdrawn, "tracking:invalidated").Count(&removed).Error; err != nil {
			return err
		}
		decision.Reopened = removed > 0
		status := trackReview
		if decision.SpeechDigest != "" {
			status, err = checkPendingIdentity(tx, queue.keys[row.EpisodeID], profile, queue.people[row.EpisodeID], preview, &decision)
			if err != nil {
				return err
			}
		} else {
			status = trackConflict
		}
		if err := s.writeTracking(tx, &row, status, decision, true); err != nil {
			return err
		}
	}
	return nil
}

// 暂留仅表示稍后处理。重读当前人工归属与已有核验，避免把冲突降成可批量确认。
func checkPendingIdentity(db *gorm.DB, key string, profile trackingProfile, view pi.EpisodePeople, row SeedPreview, d *trackingDecision) (string, error) {
	profile.Names = maps.Clone(profile.Names)
	profile.Names[strings.ToLower(strings.TrimSpace(row.PersonName))] = true
	status, known := decideTracking(profile, view, nil)
	if status == trackConflict || (known.PersonID != 0 && known.PersonID != row.PersonID) {
		d.Warning = known.Warning
		if d.Warning == "" {
			d.Warning = "本人身份有冲突，请回单集逐一核对。"
		}
		return trackConflict, nil
	}
	if status == trackConfirmed {
		return trackReview, nil
	}
	var matches []pi.ReviewMatch
	if view.Draft != nil && !view.Draft.Outdated && view.Draft.SourceVersion == view.SourceVersion {
		matches = view.Draft.Matches
	} else {
		var cached models.ExpertSeedCheck
		if err := db.Where("snapshot=? AND status=?", key, "finished").Find(&cached).Error; err != nil {
			return "", err
		}
		if cached.Snapshot != "" && json.Unmarshal([]byte(cached.Matches), &matches) != nil {
			return "", ErrSourcesChanged
		}
	}
	result := compareSelection(profile, view, row, matches, IdentityResult{})
	if result.Status == trackConflict {
		d.Warning = result.Reason
		return trackConflict, nil
	}
	return trackReview, nil
}
