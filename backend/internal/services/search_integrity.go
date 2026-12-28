package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/logger"
	"magicpodcast/scripts/migrations"

	"gorm.io/gorm"
)

// An index is trusted only after a complete pass. The two collections can
// degrade and recover independently. Checks never write to the search reader.
type searchIndexHealth struct {
	mu       sync.RWMutex
	checked  time.Time
	reason   string
	running  bool
	verified searchSnapshot
}

// After an idle period, use the source until the next audit completes.
const indexAuditLifetime = 5 * time.Minute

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
	// FTS4 keeps its searchable term directory separate from row content.
	// With no segments, only an empty or entirely tokenless library is healthy.
	// SQLite short-circuits the size check once it sees the first segment.
	var lost bool
	query := "SELECT CASE WHEN EXISTS(SELECT 1 FROM " + index + "_segdir) THEN 0 " +
		"ELSE EXISTS(SELECT 1 FROM " + index + "_docsize WHERE size <> zeroblob(length(size))) END"
	if err := db.Raw(query).Row().Scan(&lost); err != nil {
		return err
	}
	if lost {
		return fmt.Errorf("no searchable segments for indexed documents")
	}
	return nil
}

func (s *SearchService) checkIndex(index string) {
	h := s.indexes[index]
	h.mu.Lock()
	// Coalesce writes during a continuous import. An unstable audit never
	// authorizes the index, even during the retry delay.
	lifetime := indexAuditLifetime
	if h.reason == errSnapshotMoved.Error() {
		lifetime = 5 * time.Second
	}
	if h.running || time.Since(h.checked) < lifetime {
		h.mu.Unlock()
		return
	}
	h.running = true
	h.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		db := s.db.WithContext(ctx)
		before, err := verifySearchSnapshot(db, index)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.checked = time.Now()
		h.running = false
		h.verified = before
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

// FTS4 content can agree byte for byte with the source while MATCH silently
// skips documents. SQLite's table-scoped integrity check verifies the full
// inverted index without issuing the write-only FTS integrity-check command.
func checkSearchPostings(db *gorm.DB, index string) error {
	if _, ok := indexSources[index]; !ok {
		return fmt.Errorf("unknown search index")
	}
	// An on-disk check can take seconds. Keep the single interactive reader
	// available. An in-memory database is only visible on its original handle.
	var path string
	if err := db.Raw("SELECT file FROM pragma_database_list WHERE name='main'").Row().Scan(&path); err != nil {
		return err
	}
	if path != "" {
		reader, err := database.OpenSearchReader(path)
		if err != nil {
			return err
		}
		pool, err := reader.DB()
		if err != nil {
			return err
		}
		defer pool.Close()
		db = reader.WithContext(db.Statement.Context)
	}
	var status string
	if err := db.Raw("PRAGMA integrity_check('" + index + "')").Row().Scan(&status); err != nil {
		return err
	}
	if status != "ok" {
		return fmt.Errorf("posting integrity check failed for %s", index)
	}
	return nil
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
	if err := checkSearchPostings(db, index); err != nil {
		return err
	}
	return indexStructure(db, index)
}

var errSnapshotMoved = errors.New("database changed during verification")

// The audit is deliberately chunked. A commit between chunks may invalidate
// rows we have already visited. Retry once, then use source data until idle.
func verifySearchSnapshot(db *gorm.DB, index string) (searchSnapshot, error) {
	for range 2 {
		before, err := searchVersion(db)
		if err != nil {
			return searchSnapshot{}, err
		}
		if err := auditIndex(db, index); err != nil {
			return before, err
		}
		after, err := searchVersion(db)
		if err != nil {
			return searchSnapshot{}, err
		}
		if before == after {
			return after, nil
		}
	}
	return searchSnapshot{}, errSnapshotMoved
}
