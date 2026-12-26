package services

import (
	"context"
	"fmt"
	"sync"
	"time"

	"magicpodcast/internal/logger"

	"gorm.io/gorm"
)

// An index is trusted only after a complete pass. The two collections can
// degrade and recover independently. Checks never write to the search reader.
type searchIndexHealth struct {
	mu      sync.RWMutex
	checked time.Time
	reason  string
	running bool
}

const indexAuditLifetime = 30 * time.Minute

type indexSource struct {
	table     string
	different string
}

var indexSources = map[string]indexSource{
	episodeSearchFTSTable: {"episodes", "s.title IS NOT f.title OR s.show_notes IS NOT f.show_notes"},
	podcastSearchFTSTable: {"podcasts", "s.title IS NOT f.title OR s.author IS NOT f.author OR s.description IS NOT f.description"},
}

func indexStructure(db *gorm.DB, index string) error {
	src := indexSources[index]
	var count int
	err := db.Raw(`SELECT count(*) FROM sqlite_master
 WHERE (type='table' AND name=? AND lower(sql) LIKE '%using fts4%' AND lower(sql) NOT LIKE '%content=%')
 OR (type='trigger' AND tbl_name=? AND name IN (?,?,?))`,
		index, src.table, index+"_ai", index+"_ad", index+"_au").Row().Scan(&count)
	if err != nil {
		return err
	}
	if count != 4 {
		return fmt.Errorf("missing index or maintenance triggers")
	}
	return nil
}

func (s *SearchService) checkIndex(index string) {
	h := s.indexes[index]
	h.mu.Lock()
	if h.running || time.Since(h.checked) < 5*time.Minute {
		h.mu.Unlock()
		return
	}
	h.running = true
	h.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		err := auditIndex(s.db.WithContext(ctx), index)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.checked = time.Now()
		h.running = false
		h.reason = ""
		if err != nil {
			h.reason = err.Error()
		}
		mode := "index"
		if err != nil {
			mode = "source"
		}
		logger.Infof("search index=%s checked=%s mode=%s reason=%q", index, h.checked.UTC().Format(time.RFC3339), mode, h.reason)
	}()
}

// Compare both directions in bounded ID windows. Release the connection
// between windows so a search or a homepage read can make progress.
func auditIndex(db *gorm.DB, index string) error {
	src := indexSources[index]
	if err := indexStructure(db, index); err != nil {
		return err
	}
	queries := []string{
		"SELECT s.id AS id, (f.rowid IS NULL OR " + src.different + ") AS bad FROM " + src.table + " s LEFT JOIN " + index + " f ON f.rowid=s.id WHERE s.deleted_at IS NULL AND s.id>? ORDER BY s.id LIMIT 512",
		"SELECT f.rowid AS id, (s.id IS NULL OR s.deleted_at IS NOT NULL) AS bad FROM " + index + " f LEFT JOIN " + src.table + " s ON s.id=f.rowid WHERE f.rowid>? ORDER BY f.rowid LIMIT 512",
	}
	for _, query := range queries {
		var last int64
		for {
			var next int64
			var missing int
			if err := db.Raw("SELECT coalesce(max(id),0),coalesce(sum(bad),0) FROM ("+query+")", last).Row().Scan(&next, &missing); err != nil {
				return err
			}
			if missing > 0 {
				return fmt.Errorf("at least %d inconsistent rows in range (%d,%d]", missing, last, next)
			}
			if next == 0 {
				break
			}
			last = next
		}
	}
	return indexStructure(db, index)
}
