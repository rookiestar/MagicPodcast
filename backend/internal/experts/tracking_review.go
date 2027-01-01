package experts

import (
	"fmt"
	"sort"

	"gorm.io/gorm"

	"magicpodcast/internal/models"
)

type TrackingSelection struct {
	ID       uint `json:"id"`
	Revision uint `json:"revision"`
}

type TrackingReview struct {
	Action string              `json:"action"`
	Items  []TrackingSelection `json:"items"`
}

type TrackingItem struct {
	TrackingSelection
	EpisodeID  uint           `json:"episode_id"`
	ArtifactID uint           `json:"artifact_id"`
	Title      string         `json:"title"`
	Podcast    string         `json:"podcast"`
	Name       string         `json:"name"`
	Speaker    string         `json:"speaker"`
	Status     string         `json:"status"`
	Reason     string         `json:"reason"`
	Warning    string         `json:"warning"`
	Fragments  int            `json:"fragments"`
	Samples    []SpeechSample `json:"samples"`
}

type TrackingOverview struct {
	Waiting     int            `json:"waiting"`
	Allowance   int            `json:"allowance"`
	Total       int            `json:"total"`
	Checked     int            `json:"checked"`
	Missing     int64          `json:"missing"`
	Requests    int            `json:"requests"`
	Extractions int            `json:"extractions"`
	Paused      bool           `json:"paused"`
	Items       []TrackingItem `json:"items"`
}

func (s *Service) pendingTrackingCounts(ctx Ctx, ids []uint) (map[uint]int64, error) {
	counts := map[uint]int64{}
	p, ok := s.people.(*trackedPeople)
	if !ok || len(ids) == 0 {
		return counts, nil
	}
	db := s.db.WithContext(ctx)
	var saved []models.ExpertTracking
	if err := db.Where("expert_id IN ?", ids).Find(&saved).Error; err != nil {
		return nil, err
	}
	byExpert := map[uint]map[uint]models.ExpertTracking{}
	var activeExperts []uint
	hasOpen := map[uint]bool{}
	for _, row := range saved {
		if byExpert[row.ExpertID] == nil {
			byExpert[row.ExpertID] = map[uint]models.ExpertTracking{}
		}
		byExpert[row.ExpertID][row.EpisodeID] = row
		if (row.Status == trackReview || row.Status == trackConflict || row.Status == trackDeferred) && !hasOpen[row.ExpertID] {
			hasOpen[row.ExpertID] = true
			activeExperts = append(activeExperts, row.ExpertID)
		}
	}
	if len(activeExperts) == 0 {
		return counts, nil
	}
	episodes, err := trackingEpisodes(db, 0)
	if err != nil {
		return nil, err
	}
	epByID := make(map[uint]trackingEpisode, len(episodes))
	for _, ep := range episodes {
		epByID[ep.ID] = ep
	}
	var links []models.ExpertAppearance
	if err := db.Where("expert_id IN ?", activeExperts).Find(&links).Error; err != nil {
		return nil, err
	}
	linksByExpert := map[uint][]models.ExpertAppearance{}
	for _, link := range links {
		linksByExpert[link.ExpertID] = append(linksByExpert[link.ExpertID], link)
	}
	for _, id := range activeExperts {
		profile, err := p.profile(ctx, id)
		if err != nil {
			return nil, err
		}
		profileDigest := trackingDigest(profile)
		rows := byExpert[id]
		skip := trackingBlocks(linksByExpert[id], rows)
		for epID, row := range rows {
			if row.Status != trackReview && row.Status != trackConflict && row.Status != trackDeferred {
				continue
			}
			ep, live := epByID[epID]
			if !live || skip[epID] {
				continue
			}
			stale := row.Snapshot != trackingDigest(ep) || row.Profile != profileDigest
			if stale && !awaitingManualDecision(row) {
				continue
			}
			counts[id]++
		}
	}
	return counts, nil
}

func (s *Service) Tracking(ctx Ctx, id uint) (TrackingOverview, error) {
	result := TrackingOverview{Items: []TrackingItem{}}
	p, ok := s.people.(*trackedPeople)
	if !ok {
		return result, ErrInvalidExpertRequest
	}
	expert, err := s.expertRefByID(id)
	if err != nil {
		return result, err
	}
	result.Paused = expert.Status == models.ExpertStatusPaused
	db := s.db.WithContext(ctx)
	episodes, err := trackingEpisodes(db, 0)
	if err != nil {
		return result, err
	}
	result.Total = len(episodes)
	result.Allowance, err = s.trackingAllowance(ctx)
	if err != nil {
		return result, err
	}
	var count int64
	if err := db.Table("episodes e").Joins("JOIN podcasts p ON p.id=e.podcast_id AND p.deleted_at IS NULL").Where("e.deleted_at IS NULL").Count(&count).Error; err != nil {
		return result, err
	}
	result.Missing = max(0, count-int64(result.Total))
	if err := db.Model(&models.ExpertExtraction{}).Select("coalesce(sum(attempts),0)").Where("expert_id=?", id).Scan(&result.Extractions).Error; err != nil {
		return result, err
	}
	var saved []models.ExpertTracking
	if err := db.Where("expert_id=?", id).Find(&saved).Error; err != nil {
		return result, err
	}
	rows := map[uint]models.ExpertTracking{}
	for _, r := range saved {
		rows[r.EpisodeID] = r
		result.Requests += r.Requests
	}
	var links []models.ExpertAppearance
	if err := db.Where("expert_id=?", id).Find(&links).Error; err != nil {
		return result, err
	}
	skip := trackingBlocks(links, rows)
	profile, err := p.profile(ctx, id)
	if err != nil {
		return result, err
	}
	for _, ep := range episodes {
		if skip[ep.ID] {
			result.Checked++
			continue
		}
		row, ok := rows[ep.ID]
		if !ok || row.Status == trackRunning || row.Status == "" {
			continue
		}
		stale := row.Snapshot != trackingDigest(ep) || row.Profile != trackingDigest(profile)
		if row.Status != trackRejected && stale {
			if !awaitingManualDecision(row) {
				continue
			}
			// 只保留用户的待核对意图。来源或参照变化后不展示旧原话，也不接受旧勾选。
			result.Checked++
			result.Items = append(result.Items, TrackingItem{
				TrackingSelection: TrackingSelection{row.ID, row.Revision}, EpisodeID: ep.ID, Title: ep.Title,
				Podcast: ep.PodcastTitle, ArtifactID: ep.ArtifactID, Status: trackConflict,
				Reason: "逐字稿或档案已变化，请回单集核对后重新选择。", Samples: []SpeechSample{},
			})
			continue
		}
		if row.Status == trackWaiting {
			result.Waiting++
			continue
		}
		result.Checked++
		if row.Status == trackScanned {
			continue
		}
		d := decisionOf(row)
		item := TrackingItem{TrackingSelection: TrackingSelection{row.ID, row.Revision}, EpisodeID: ep.ID, Title: ep.Title,
			Podcast: ep.PodcastTitle, ArtifactID: ep.ArtifactID, Status: row.Status, Name: d.Name, Speaker: d.Speaker,
			Reason: d.Reason, Warning: d.Warning, Fragments: len(d.Orders), Samples: []SpeechSample{}}
		if row.Status != trackRejected && len(d.Orders) > 0 {
			view, err := p.base.ListEpisodePeople(ctx, ep.ID)
			if err != nil {
				return result, err
			}
			if len(view.Attributions) == 0 {
				_, _ = p.sources(ctx, &view)
			}
			facts := d.resolve(view)
			for _, f := range facts {
				item.Samples = append(item.Samples, SpeechSample{FragmentOrder: f.FragmentOrder, SourceVersion: f.SourceVersion, StartMS: f.StartMS, Text: f.Text})
				if len(item.Samples) >= maxSampleCount {
					break
				}
			}
		}
		result.Items = append(result.Items, item)
	}
	priority := map[string]int{trackReview: 0, trackConflict: 1, trackFailed: 2, trackDeferred: 3, trackVerified: 4, trackConfirmed: 5, trackRejected: 6}
	sort.SliceStable(result.Items, func(i, j int) bool { return priority[result.Items[i].Status] < priority[result.Items[j].Status] })
	return result, nil
}

func (s *Service) ReviewTracking(ctx Ctx, id uint, req TrackingReview) (TrackingOverview, error) {
	empty := TrackingOverview{}
	p, ok := s.people.(*trackedPeople)
	if !ok || len(req.Items) < 1 || len(req.Items) > 100 {
		return empty, ErrInvalidExpertRequest
	}
	if err := s.ensureExpert(id); err != nil {
		return empty, err
	}
	db := s.db.WithContext(ctx)
	profile, err := p.profile(ctx, id)
	if err != nil {
		return empty, err
	}
	type change struct {
		row    models.ExpertTracking
		status string
		d      trackingDecision
	}
	changes := make([]change, 0, len(req.Items))
	for _, item := range req.Items {
		var row models.ExpertTracking
		if err := db.Where("id=? AND expert_id=? AND revision=?", item.ID, id, item.Revision).First(&row).Error; err != nil {
			return empty, ErrSourcesChanged
		}
		d, status := decisionOf(row), ""
		// Only unambiguous candidates can be accepted in bulk. A conflict is
		// solved through the existing per-episode editor, not by a bulk click.
		switch {
		case req.Action == "confirm" && row.Status == trackReview:
			if row.Profile != trackingDigest(profile) || d.SpeechDigest == "" {
				return empty, ErrSourcesChanged
			}
			view, err := p.base.ListEpisodePeople(ctx, row.EpisodeID)
			if err != nil {
				return empty, err
			}
			if d.SelectedForReview {
				src, err := p.sources(ctx, &view)
				if err != nil {
					return empty, ErrSourcesChanged
				}
				seed := SeedPreview{EpisodeID: row.EpisodeID, PersonID: d.PersonID, PersonName: d.Name, snapshot: row.Snapshot}
				key := seedSnapshot(view, seed, seedCheckSources(src, view, d.PersonID))
				state, err := checkPendingIdentity(db, key, profile, view, seed, &d)
				if err != nil {
					return empty, err
				}
				if state == trackConflict {
					return empty, ErrSourcesChanged
				}
			} else if len(view.Attributions) == 0 {
				if _, err := p.sources(ctx, &view); err != nil {
					return empty, err
				}
			}
			if len(d.resolve(view)) == 0 {
				return empty, ErrSourcesChanged
			}
			status = trackConfirmed
		case req.Action == "defer" && row.Status == trackReview:
			status = trackDeferred
		case req.Action == "reject" && (row.Status == trackReview || row.Status == trackDeferred || row.Status == trackConflict || trackingAccepted(row.Status)):
			if awaitingManualDecision(row) {
				episodes, err := trackingEpisodes(db, row.EpisodeID)
				if err != nil || len(episodes) != 1 {
					return empty, ErrSourcesChanged
				}
				currentSnapshot := trackingDigest(episodes[0])
				if currentSnapshot != row.Snapshot || row.Profile != trackingDigest(profile) {
					row.Snapshot = currentSnapshot
					d = trackingDecision{Version: episodes[0].version(), Reopened: d.Reopened, SelectedForReview: d.SelectedForReview, PersonID: d.PersonID}
				}
			}
			status = trackRejected
		case req.Action == "undo" && (row.Status == trackDeferred || row.Status == trackRejected):
			status = trackReview
			if row.Profile != trackingDigest(profile) || d.SpeechDigest == "" {
				status = trackConflict
			}
			// An undo never reinstates an auto-approval. Even after a new
			// publication, explicit rejection remains in force until this action.
			if row.Status == trackRejected {
				eps, err := trackingEpisodes(db, row.EpisodeID)
				if err != nil || len(eps) != 1 {
					return empty, ErrSourcesChanged
				}
				if trackingDigest(eps[0]) != row.Snapshot || row.Profile != trackingDigest(profile) {
					row.Snapshot, row.Profile = trackingDigest(eps[0]), trackingDigest(profile)
					status, d = conflictDecision(trackingDecision{Version: eps[0].version(), Reopened: d.Reopened, SelectedForReview: d.SelectedForReview, PersonID: d.PersonID}, "逐字稿或档案已变化，请在单集内重新核对。")
				}
			}
		case req.Action == "retry" && row.Status == trackFailed:
			status = ""
		default:
			return empty, fmt.Errorf("%w: 当前状态不允许该操作", ErrInvalidExpertRequest)
		}
		changes = append(changes, change{row, status, d})
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		for _, c := range changes {
			if err := s.writeTracking(tx, &c.row, c.status, c.d, true); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return empty, err
	}
	return s.Tracking(ctx, id)
}
