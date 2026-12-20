package collection

import (
	"context"

	"magicpodcast/internal/models"
)

// CoverSources returns the same ordered selection as the list, including
// empty selections for existing collections. Deleted collections are absent.
func (s *Service) CoverSources(ctx context.Context, ids []uint) (map[uint][]string, error) {
	db := s.db.WithContext(ctx)
	var existing []uint
	if err := db.Model(&models.EpisodeCollection{}).Where("id IN ?", ids).
		Pluck("id", &existing).Error; err != nil {
		return nil, err
	}
	result := make(map[uint][]string, len(existing))
	if len(existing) == 0 {
		return result, nil
	}
	itemsByPosition := db.Model(&models.EpisodeCollectionItem{}).
		Select("id, collection_id, position, image_url, podcast_cover_url, ROW_NUMBER() OVER (PARTITION BY collection_id ORDER BY position, id) AS item_rank").
		Where("collection_id IN ?", existing)
	var items []models.EpisodeCollectionItem
	if err := db.Table("(?) AS ranked", itemsByPosition).Where("item_rank <= 4").
		Order("collection_id, position, id").Scan(&items).Error; err != nil {
		return nil, err
	}
	groups := make(map[uint][]models.EpisodeCollectionItem, len(existing))
	for _, item := range items {
		groups[item.CollectionID] = append(groups[item.CollectionID], item)
	}
	for _, id := range existing {
		result[id], _ = summaryCovers(groups[id])
	}
	return result, nil
}
