package services

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"magicpodcast/internal/config"
	"magicpodcast/internal/logger"

	"github.com/mattn/go-sqlite3"
	"gorm.io/gorm"
)

func (s *SearchService) Search(req SearchRequest) (*SearchResponse, error) {
	return s.SearchContext(context.Background(), req)
}

// SearchContext keeps request cancellation in the pool, SQLite reads and ranking.
func (s *SearchService) SearchContext(ctx context.Context, req SearchRequest) (*SearchResponse, error) {
	started := time.Now()
	var result *SearchResponse
	var phases searchTimings
	err := s.db.WithContext(ctx).Connection(func(db *gorm.DB) error {
		phases.connectionWait = time.Since(started)
		if err := registerSearchNormalization(ctx, db); err != nil {
			return err
		}

		reader, err := searchHandle(db)
		if err != nil {
			return err
		}
		return db.Transaction(func(tx *gorm.DB) error {
			// Make the proof and both result lists refer to the same read transaction.
			version, err := searchSnapshotFor(tx, reader)
			if err != nil {
				return err
			}
			scoped := *s
			scoped.snapshot = &version
			scoped.timings = &phases
			scoped.db = tx.Set("search.config", s.config).Session(&gorm.Session{NewDB: true})
			result, err = scoped.search(req)
			return err
		}, &sql.TxOptions{ReadOnly: true})
	})
	// The source query can be canceled after it invalidates an old proof.
	// Start verification after releasing the reader even when that query failed.
	for index := range s.indexes {
		s.checkIndex(index)
	}
	if phases.connectionWait == 0 {
		phases.connectionWait = time.Since(started)
	}
	outcome := "complete"
	if ctx.Err() != nil {
		outcome = "cancelled"
	} else if err != nil {
		outcome = "failed"
	}
	logger.Infof("search timing outcome=%s connection_wait=%s elapsed=%s podcasts=%+v episodes=%+v",
		outcome, phases.connectionWait, time.Since(started), phases.podcasts, phases.episodes)
	return result, err
}

type searchBranchTimings struct {
	count, candidateRead, scoring, sort, hydration, summaries time.Duration
}

type searchTimings struct {
	connectionWait     time.Duration
	podcasts, episodes searchBranchTimings
}

func registerSearchNormalization(ctx context.Context, db *gorm.DB) error {
	conn, ok := db.Statement.ConnPool.(*sql.Conn)
	if !ok {
		return fmt.Errorf("search requires a SQLite connection")
	}
	var registered int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_function_list WHERE name = 'search_score'").Scan(&registered); err != nil {
		return err
	}
	if registered == 0 {
		// The pool can replace its reader. Configure each fresh connection once,
		// keeping SQLite's normal read path if mapping is unavailable.
		var queryOnly int
		if err := conn.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
			return err
		}
		if queryOnly == 1 {
			if _, err := conn.ExecContext(ctx, "PRAGMA main.mmap_size = 536870912"); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				logger.Warnf("search reader mapping unavailable: %v", err)
			}
		}
		if err := conn.Raw(func(raw interface{}) error {
			sqlite, ok := raw.(*sqlite3.SQLiteConn)
			if !ok {
				return fmt.Errorf("search requires the SQLite driver")
			}
			if err := sqlite.RegisterFunc("search_prefix", searchPrefix, true); err != nil {
				return err
			}
			return sqlite.RegisterFunc("search_score", func(title, author, body, keyword string, episode bool, titleWeight, authorWeight, bodyWeight, exact, prefix, contains, occurrence float64) float64 {
				cfg := config.SearchConfig{}
				cfg.Weights.PodcastTitle = titleWeight
				cfg.Weights.EpisodeTitle = titleWeight
				cfg.Weights.Author = authorWeight
				cfg.Weights.PodcastDesc = bodyWeight
				cfg.Weights.EpisodeContent = bodyWeight
				cfg.MatchMultipliers.Exact = exact
				cfg.MatchMultipliers.Prefix = prefix
				cfg.MatchMultipliers.Contains = contains
				cfg.MatchMultipliers.Occurrence = occurrence
				if episode {
					return calculateEpisodeRelevance(title, body, keyword, cfg)
				}
				return calculatePodcastRelevance(title, author, body, keyword, cfg)
			}, true)
		}); err != nil {
			return err
		}
	}

	return nil
}

// data_version is relative to a physical SQLite connection. Keep its
// identity in the proof, including across pool replacement. total_changes
// covers writes made by the same connection in writable test or embedded DBs.
type searchSnapshot struct {
	reader  *sqlite3.SQLiteConn
	version int64
	changes int64
}

func searchHandle(db *gorm.DB) (*sqlite3.SQLiteConn, error) {
	conn, ok := db.Statement.ConnPool.(*sql.Conn)
	if !ok {
		return nil, fmt.Errorf("search version requires a pinned connection")
	}
	var reader *sqlite3.SQLiteConn
	err := conn.Raw(func(raw any) error {
		var ok bool
		reader, ok = raw.(*sqlite3.SQLiteConn)
		if !ok {
			return fmt.Errorf("search version requires SQLite")
		}
		return nil
	})
	return reader, err
}

func searchSnapshotFor(db *gorm.DB, reader *sqlite3.SQLiteConn) (searchSnapshot, error) {
	v := searchSnapshot{reader: reader}
	err := db.Raw("SELECT data_version, total_changes() FROM pragma_data_version").Row().Scan(&v.version, &v.changes)
	return v, err
}

func searchVersion(db *gorm.DB) (searchSnapshot, error) {
	var v searchSnapshot
	err := db.Connection(func(pinned *gorm.DB) error {
		reader, err := searchHandle(pinned)
		if err != nil {
			return err
		}
		v, err = searchSnapshotFor(pinned, reader)
		return err
	})
	return v, err
}
