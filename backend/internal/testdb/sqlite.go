// Package testdb provides isolated SQLite databases for backend tests.
package testdb

import (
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
