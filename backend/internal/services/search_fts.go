package services

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
)

const (
	podcastSearchFTSTable = "podcast_search_fts"
	episodeSearchFTSTable = "episode_search_fts"
	minFTSSearchRunes     = 3
)

var searchFTSTokenPattern = regexp.MustCompile(`[A-Za-z0-9]+`)

func tokenQuery(keyword string) bool {
	return !hasSearchHan(keyword) && utf8.RuneCountInString(strings.TrimSpace(keyword)) >= minFTSSearchRunes && buildFTSMatchQuery(keyword) != ""
}

func canUseSearchFTS(db *gorm.DB, tableName string, keyword string) bool {
	return tokenQuery(keyword) && searchFTSTableExists(db, tableName)
}

func (s *SearchService) canUseFTS(tableName string, keyword string) bool {
	if !tokenQuery(keyword) {
		return false
	}
	h := s.indexes[tableName]
	h.mu.RLock()
	valid := h.reason == "" && time.Since(h.checked) < indexAuditLifetime
	verified := h.verified
	h.mu.RUnlock()
	if s.snapshot != nil && verified.reader != nil && verified != *s.snapshot {
		h.mu.Lock()
		if h.verified == verified && !h.running {
			h.reason = "database changed since verification"
			h.checked = time.Time{}
		}
		h.mu.Unlock()
		return false
	}
	if !valid {
		return false
	}
	if err := indexStructure(s.db, tableName); err != nil {
		if s.db.Statement.Context.Err() == nil {
			h.mu.Lock()
			h.reason = err.Error()
			h.checked = time.Time{}
			h.mu.Unlock()
		}
		return false
	}
	return true
}

func searchFTSTableExists(db *gorm.DB, tableName string) bool {
	var count int64
	err := db.Raw(
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?",
		tableName,
	).Scan(&count).Error

	return err == nil && count > 0
}

func buildFTSMatchQuery(keyword string) string {
	tokens := searchFTSTokenPattern.FindAllString(strings.ToLower(keyword), -1)
	terms := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if len(token) >= minFTSSearchRunes {
			terms = append(terms, token+"*")
		}
	}

	return strings.Join(terms, " ")
}

func buildPodcastFTSQuery(db *gorm.DB, keyword string, tagIDs []uint) *gorm.DB {
	query := db.Unscoped().
		Table("podcast_search_fts").
		Joins("CROSS JOIN podcasts ON podcasts.id = podcast_search_fts.rowid").
		Where("podcasts.deleted_at IS NULL").
		Where("podcast_search_fts MATCH ?", buildFTSMatchQuery(keyword))

	if len(tagIDs) > 0 {
		for i, tagID := range tagIDs {
			alias := fmt.Sprintf("pt%d", i)
			query = query.Joins(
				fmt.Sprintf("INNER JOIN podcasts_tags %s ON %s.podcast_id = podcasts.id", alias, alias),
			).Where(fmt.Sprintf("%s.tag_id = ?", alias), tagID)
		}
		query = query.Group("podcasts.id")
	}

	return query
}

func buildEpisodeFTSQuery(db *gorm.DB, keyword string, tagIDs []uint) *gorm.DB {
	query := db.Unscoped().
		Table("episode_search_fts").
		Joins("CROSS JOIN episodes ON episodes.id = episode_search_fts.rowid").
		Joins("CROSS JOIN podcasts ON podcasts.id = episodes.podcast_id").
		Where("episodes.deleted_at IS NULL").
		Where("podcasts.deleted_at IS NULL").
		Where("episode_search_fts MATCH ?", buildFTSMatchQuery(keyword))

	if len(tagIDs) > 0 {
		for i, tagID := range tagIDs {
			alias := fmt.Sprintf("pt%d", i)
			query = query.Joins(
				fmt.Sprintf("INNER JOIN podcasts_tags %s ON %s.podcast_id = podcasts.id", alias, alias),
			).Where(fmt.Sprintf("%s.tag_id = ?", alias), tagID)
		}
		query = query.Group("episodes.id")
	}

	return query
}
