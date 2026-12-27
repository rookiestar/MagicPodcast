package testdb

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMemoryDatabaseCleanup(t *testing.T) {
	var pool *sql.DB
	t.Run("owner", func(t *testing.T) {
		var err error
		pool, err = Open(t).DB()
		require.NoError(t, err)
		require.NoError(t, pool.Ping())
	})
	require.NotNil(t, pool)
	require.Error(t, pool.Ping(), "测试退出后不应再能通过旧连接池访问数据库")
	require.Zero(t, pool.Stats().OpenConnections)
}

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
