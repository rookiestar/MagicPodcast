package experts

import (
	"fmt"

	"gorm.io/gorm"
	"magicpodcast/internal/models"
)

// 参照依据变更后，其他出场即使原文未改，也要重新判断是否同一人。
func reviewTarget(db *gorm.DB, id uint) (string, error) {
	var expert models.Expert
	if err := db.Where("id=?", id).Find(&expert).Error; err != nil {
		return "", err
	}
	if expert.ID == 0 {
		return "", ErrExpertNotFound
	}
	var aliases []string
	if err := db.Model(&models.ExpertAlias{}).Where("expert_id=?", id).Order("id").Pluck("alias", &aliases).Error; err != nil {
		return "", err
	}
	var links []models.ExpertAppearance
	if err := db.Where("expert_id=? AND status=?", id, models.ExpertAppearanceActive).Order("id").Find(&links).Error; err != nil {
		return "", err
	}
	var sources []trackingEpisode
	if len(links) > 0 && db.Migrator().HasTable("episode_artifact_sets") {
		ids := make([]uint, 0, len(links))
		for _, link := range links {
			ids = append(ids, link.EpisodeID)
		}
		var err error
		sources, err = trackingEpisodes(db.Where("a.episode_id IN ?", ids), 0)
		if err != nil {
			return "", err
		}
	}
	return trackingDigest([]any{id, expert.DisplayName, expert.Affiliation, expert.DisambiguationNote, aliases, links, sources}), nil
}

func bindReview(db *gorm.DB, id uint, rows []SeedPreview) error {
	scope := ""
	if id != 0 {
		var err error
		scope, err = reviewTarget(db, id)
		if err != nil {
			return err
		}
	}
	for i, row := range rows {
		if !row.OK {
			continue
		}
		if id == 0 && scope == "" {
			scope = row.Revision
			continue
		}
		rows[i].targetRevision = scope
		rows[i].Revision = trackingDigest([]string{scope, row.Revision})
	}
	return nil
}

func checkExclusions(db *gorm.DB, id uint, rows []SeedPreview) error {
	if len(rows) == 0 {
		return nil
	}
	episodes := make([]uint, 0, len(rows))
	for _, row := range rows {
		episodes = append(episodes, row.EpisodeID)
	}
	var excluded []uint
	if err := db.Model(&models.ExpertTracking{}).Where("expert_id=? AND episode_id IN ? AND status=?", id, episodes, trackRejected).Pluck("episode_id", &excluded).Error; err != nil {
		return err
	}
	blocked := make(map[uint]bool, len(excluded))
	for _, episode := range excluded {
		blocked[episode] = true
	}
	for i := range rows {
		if blocked[rows[i].EpisodeID] {
			rows[i].OK = false
			rows[i].Reason = "rejected"
		}
	}
	return nil
}

// 只有已存在的同档待办才能视作重试成功，不能自动替其他窗口追加。
func (s *Service) verifyPendingRetry(ctx Ctx, id uint, waiting []AppearanceSeed) error {
	for _, seed := range waiting {
		var row models.ExpertTracking
		if err := s.db.WithContext(ctx).Where("expert_id=? AND episode_id=?", id, seed.EpisodeID).Find(&row).Error; err != nil {
			return err
		}
		if !awaitingManualDecision(row) || decisionOf(row).PersonID != seed.PersonID || row.AppearanceID != 0 {
			return fmt.Errorf("%w: 已有出场归属档案「%d」，未保存本次待办，请打开原档案核对后补充", ErrExpertConflict, id)
		}
		ep, err := currentTrackingEpisode(s.db.WithContext(ctx), seed.EpisodeID, row.Snapshot)
		if err != nil {
			return err
		}
		if ep.version() != decisionOf(row).Version {
			return ErrSourcesChanged
		}
	}
	return nil
}
