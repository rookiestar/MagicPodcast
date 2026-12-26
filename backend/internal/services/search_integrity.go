package services

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/logger"
	"magicpodcast/scripts/migrations"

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

// An empty trigger with the right name leaves existing rows intact but
// immediately makes subsequent writes invisible. Compare the actual SQL with
// the same definitions used for repair, without rereading source content.
func indexStructure(db *gorm.DB, index string) error {
	src := indexSources[index]
	var definitions []struct {
		Name string
		SQL  string
	}
	err := db.Raw(`SELECT name,sql FROM sqlite_master
 WHERE (type='table' AND name=?)
 OR (type='trigger' AND tbl_name=? AND name IN (?,?,?))`,
		index, src.table, index+"_ai", index+"_ad", index+"_au").Scan(&definitions).Error
	if err != nil {
		return err
	}
	if len(definitions) != 4 {
		return fmt.Errorf("missing index or maintenance triggers")
	}
	actual := make(map[string]string, len(definitions))
	for _, entry := range definitions {
		actual[entry.Name] = migrations.CanonicalFTS(entry.SQL)
	}
	table, rules := migrations.EpisodeSearchDefinitions()
	if index == podcastSearchFTSTable {
		table, rules = migrations.PodcastSearchDefinitions()
	}
	if len(rules) != 3 || actual[index] != migrations.CanonicalFTS(table) {
		return fmt.Errorf("unexpected layout for %s", index)
	}
	for _, rule := range rules {
		name := strings.Fields(rule)[5]
		if actual[name] != migrations.CanonicalFTS(rule) {
			return fmt.Errorf("unexpected maintenance rule %s", name)
		}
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
