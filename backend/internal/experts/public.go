package experts

import (
	"errors"
	"fmt"
	"gorm.io/gorm"

	"magicpodcast/internal/models"
)

type PublicDetail struct {
	Check      models.ExpertPublicCheck    `json:"check"`
	Sources    []models.ExpertPublicSource `json:"sources"`
	CanRefresh bool                        `json:"can_refresh"`
}

// PublicEvidence 是两个问答入口共用的有效性判断。查询不联网，核对出场
// 与时间有效性；待核对的冲突、媒体报道及过期页面永不进入回答。
func (s *Service) PublicEvidence(ctx Ctx, id uint) ([]models.ExpertPublicSource, error) {
	if !s.db.Migrator().HasTable(&models.ExpertPublicSource{}) {
		return nil, nil
	}
	detail, err := s.Public(ctx, id)
	if err != nil {
		return nil, err
	}
	var result []models.ExpertPublicSource
	for _, source := range detail.Sources {
		if source.Status == "active" && (source.Kind == "authored" || source.Kind == "interview" || source.Kind == "institution") {
			result = append(result, source)
		}
	}
	return result, nil
}

func (s *Service) Public(ctx Ctx, id uint) (PublicDetail, error) {
	out := PublicDetail{Sources: []models.ExpertPublicSource{}}
	db := s.db.WithContext(ctx)
	var expert models.Expert
	if err := db.First(&expert, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return out, ErrExpertNotFound
		}
		return out, err
	}
	if err := db.Where("expert_id = ?", id).Limit(1).Find(&out.Check).Error; err != nil {
		return out, err
	}
	if err := db.Where("expert_id = ? AND status <> 'retired'", id).
		Order("published_at DESC, id DESC").Find(&out.Sources).Error; err != nil {
		return out, err
	}
	if len(out.Sources) > 0 {
		ids, err := s.publicIdentities(ctx, expert)
		if err != nil {
			return out, err
		}
		for i, source := range out.Sources {
			if source.Status == "excluded" {
				continue
			}
			if !source.CheckedAt.Add(publicExpiry).After(s.now()) || !validPublicAnchor(ids, source.Anchor) {
				out.Sources[i].Status = "expired"
			}
		}
	}
	switch {
	case expert.Status != models.ExpertStatusActive:
		out.Check.Status = "paused"
	case s.public == nil || publicLimit() == 0:
		out.Check.Status = "disabled"
	case out.Check.Status == "":
		out.Check.Status = "pending"
	default:
		out.CanRefresh = out.Check.Status != "limited" && out.Check.Status != "running" && out.Check.Status != "pending" &&
			(out.Check.StartedAt == nil || !s.now().Before(out.Check.StartedAt.Add(publicCooldown)))
	}
	return out, nil
}

func (s *Service) RefreshPublic(ctx Ctx, id uint) (PublicDetail, error) {
	out, err := s.Public(ctx, id)
	if err != nil {
		return out, err
	}
	if !out.CanRefresh {
		return out, fmt.Errorf("%w: 核查已暂停、正在进行或距离上次不足十分钟", ErrExpertConflict)
	}
	now := s.now().UTC()
	if err := s.db.WithContext(ctx).Model(&models.ExpertPublicCheck{}).
		Where("expert_id = ? AND status <> 'running'", id).
		Updates(map[string]any{"status": "pending", "next_at": now}).Error; err != nil {
		return out, err
	}
	return s.Public(ctx, id)
}

func (s *Service) ExcludePublic(ctx Ctx, id, sourceID uint) (PublicDetail, error) {
	if err := s.ensureExpert(id); err != nil {
		return PublicDetail{}, err
	}
	db := s.db.WithContext(ctx)
	var source models.ExpertPublicSource
	if err := db.Where("expert_id = ? AND id = ?", id, sourceID).First(&source).Error; err != nil {
		return PublicDetail{}, ErrExpertNotFound
	}
	// 如页面恰好换版，同时排除该 URL 的新证据。
	if err := db.Model(&models.ExpertPublicSource{}).Where("expert_id = ? AND url = ?", id, source.URL).
		Update("status", gorm.Expr("CASE WHEN id = ? THEN 'excluded' ELSE 'retired' END", source.ID)).Error; err != nil {
		return PublicDetail{}, err
	}
	return s.Public(ctx, id)
}
