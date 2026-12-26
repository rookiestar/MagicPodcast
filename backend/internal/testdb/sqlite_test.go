package testdb

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMemoryDatabaseIsolation(t *testing.T) {
	// 两个同时存活的测试库可以独立创建同名表。
	for range 2 {
		db := Open(t)
		pool, err := db.DB()
		require.NoError(t, err)
		require.Equal(t, 1, pool.Stats().MaxOpenConnections)
		require.NoError(t, db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY)").Error)
		require.NoError(t, db.Exec("INSERT INTO items VALUES (1)").Error)
		var count int
		require.NoError(t, db.Raw("SELECT count(*) FROM items").Scan(&count).Error)
		require.Equal(t, 1, count)
	}
}
