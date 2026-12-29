// Package testdb provides isolated SQLite databases for backend tests.
package testdb

import (
	"magicpodcast/internal/models"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Open gives each test its own database. SQLite scopes :memory: to a connection,
// so retain one connection until cleanup, including between concurrent queries.
func Open(t testing.TB, options ...gorm.Option) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), options...)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

// AddEpisodeChanges completes AutoMigrate-only fixtures. Production uses
// migrations 40 and 56, including the discovery index and legacy clock.
func AddEpisodeChanges(t testing.TB, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&models.EpisodeChange{}); err != nil {
		t.Fatal(err)
	}
	for _, definition := range []string{"discovery_recent_ms INTEGER", "discovery_basis TEXT NOT NULL DEFAULT 'legacy'", "source_observed_ns INTEGER NOT NULL DEFAULT 0"} {
		if err := db.Exec("ALTER TABLE episodes ADD COLUMN " + definition).Error; err != nil {
			t.Fatal(err)
		}
	}
}
