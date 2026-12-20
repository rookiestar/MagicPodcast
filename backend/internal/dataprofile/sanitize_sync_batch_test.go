package dataprofile

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
)

// 订阅同步批量任务（#603）的进度与错误携带抓取错误原文（可能含私有 Feed
// 地址）：快照必须移除整表行，校验也必须拒绝残留行（#598 复核 P1）。
func TestSanitizeSnapshotRemovesSyncBatchTasks(t *testing.T) {
	home := t.TempDir()
	fixture, err := EnsureFixture(home)
	require.NoError(t, err)
	// 先得到一份已脱敏的快照，再写入批量任务行：校验只受新表影响。
	sourcePath := prepareSanitizedTestDatabase(t, fixture.DatabasePath)

	db, err := sql.Open("sqlite3", "file:"+sourcePath+"?_foreign_keys=on&_busy_timeout=5000")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`INSERT INTO sync_batch_tasks (kind, status, podcast_progress, error_message)
		VALUES ('subscriptions', 'partial',
		        '[{"id":1,"title":"t","status":"failed","detail":"GET https://private.example/feed?token=TOP-SECRET"}]',
		        'fetch https://private.example/feed?token=TOP-SECRET failed')`)
	require.NoError(t, err)

	require.ErrorContains(t, VerifySanitizedSnapshot(db), "subscription sync batch tasks")
	require.NoError(t, SanitizeSnapshot(db))

	var remaining int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM sync_batch_tasks").Scan(&remaining))
	require.Zero(t, remaining)
	require.NoError(t, VerifySanitizedSnapshot(db))
}

func TestSanitizePatrolState(t *testing.T) {
	fixture, e := EnsureFixture(t.TempDir())
	require.NoError(t, e)
	db, e := sql.Open("sqlite3", "file:"+prepareSanitizedTestDatabase(t, fixture.DatabasePath))
	require.NoError(t, e)
	defer db.Close()
	_, e = db.Exec("INSERT INTO workflow_patrol_findings(workflow_id,cycle_key,kind,impact,reason,first_seen_at,last_seen_at) VALUES(0,'a','patrol_failed','failure','private',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)")
	require.NoError(t, e)
	require.ErrorContains(t, VerifySanitizedSnapshot(db), "workflow patrol diagnostics")
	require.NoError(t, SanitizeSnapshot(db))
	require.NoError(t, VerifySanitizedSnapshot(db))
}
