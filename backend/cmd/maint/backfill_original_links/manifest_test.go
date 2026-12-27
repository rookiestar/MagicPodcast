package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	ol "magicpodcast/internal/originallink"
)

func TestFrozenManifestRestartAndUndo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.db")
	require.NoError(t, os.WriteFile(path, nil, 0600))
	db, err := openDB(path, false)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE podcasts(id INTEGER PRIMARY KEY,title,feed_url,deleted_at,is_subscribed);
 CREATE TABLE episodes(id INTEGER PRIMARY KEY,podcast_id,guid,title,published_date datetime,duration,medium_url,link,content,show_notes,collection_only,deleted_at);
 INSERT INTO podcasts VALUES(1,'sample','https://example.org/rss',NULL,1);
 INSERT INTO episodes VALUES(1,1,'a','a',NULL,50,'',NULL,'','',0,NULL),(2,1,'b','b',NULL,40,'','','','',0,NULL),(3,1,'c','c',NULL,0,'','https://example.org/c','','',0,NULL),(4,1,'d','d',NULL,0,'','','','',1,NULL),(5,1,'e','e',NULL,0,'','','','',0,1);`)
	require.NoError(t, err)
	plan := filepath.Join(t.TempDir(), "plan.json")
	c := config{dbPath: path, planPath: plan, operation: "preview"}
	require.NoError(t, run(c, io.Discard))
	data, err := os.ReadFile(plan)
	require.NoError(t, err)
	require.NoError(t, run(c, io.Discard))
	resumed, err := os.ReadFile(plan)
	require.NoError(t, err)
	require.Equal(t, data, resumed)
	b, err := ol.ReadBatch(db, 1, nil)
	require.NoError(t, err)
	list := b.Plan(context.Background(), func(_ context.Context, s ol.Source, targets []ol.Target) ol.Candidates {
		m := map[uint]ol.Decision{}
		for _, t := range targets {
			m[t.ID] = ol.Decision{URL: "https://example.org/" + t.Title, Source: ol.SourceOfficial, Reason: "固定样例"}
		}
		return ol.Candidates{ByID: m}
	})
	require.Len(t, list, 2)
	require.NoError(t, savePlan(plan, manifest{Scope: map[uint][]uint{1: {1, 2}}, Rows: list}))
	c.operation = "write"
	c.apply = true
	c.confirm = applyConfirmation
	require.Error(t, run(c, io.Discard))
	data, err = os.ReadFile(plan)
	require.NoError(t, err)
	c.reviewed = fmt.Sprintf("%x", sha256.Sum256(data))
	call := func(op string) string {
		c.operation = op
		c.apply = op != "audit"
		c.backupPath = filepath.Join(t.TempDir(), "backup.db")
		var out bytes.Buffer
		require.NoError(t, run(c, &out))
		return out.String()
	}
	_, err = db.Exec("CREATE TRIGGER fail_write BEFORE UPDATE OF link ON episodes WHEN NEW.id=2 BEGIN SELECT RAISE(ABORT,'injected'); END;")
	require.NoError(t, err)
	c.backupPath = filepath.Join(t.TempDir(), "interrupted.db")
	require.Error(t, run(c, io.Discard))
	var count int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM episodes WHERE link IS NULL").Scan(&count))
	require.Equal(t, 1, count)
	_, err = db.Exec("DROP TRIGGER fail_write")
	require.NoError(t, err)
	require.Contains(t, call("write"), "write:2")
	require.Contains(t, call("write"), "跳过:2")
	require.Contains(t, call("audit"), "本批补齐:2")
	// A rehearsal journal cannot authorize an undo on a different database.
	copyPath := filepath.Join(t.TempDir(), "copy.db")
	require.NoError(t, backupDatabase(db, copyPath))
	other := c
	other.dbPath = copyPath
	require.ErrorContains(t, run(other, io.Discard), "变更记录与数据库")

	_, err = db.Exec("UPDATE episodes SET link='https://example.org/manual' WHERE id=2")
	require.NoError(t, err)
	require.Contains(t, call("undo"), "undo:1")
	require.NoError(t, db.QueryRow("SELECT count(*) FROM episodes WHERE link IS NULL").Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, db.QueryRow("SELECT count(*) FROM episodes WHERE link='https://example.org/manual'").Scan(&count))
	require.Equal(t, 1, count)
}

func TestPublisherCheckpoint(t *testing.T) {
	ep := ol.Target{ID: 1, Title: "公开标题", Input: ol.Input{GUID: "https://hosting.wavpub.cn/example/?p=45"}}
	b := ol.Batch{PodcastID: 1, Feed: "https://example.org/rss", Targets: []ol.Target{ep}}
	proof := pageProof{ep.Fingerprint(), ol.Decision{Source: ol.SourceOfficial, URL: ep.Input.GUID, Reason: "已核实"}}
	plan := manifest{Pages: map[uint]pageProof{1: proof}}
	dir := ol.NewDirectory(nil)
	rows, err := previewBatch(b, &plan, filepath.Join(t.TempDir(), "draft.json"), dir)
	require.NoError(t, err)
	require.Equal(t, ep.Input.GUID, rows[0].URL)
	b.Targets[0].Title = "修订标题"
	rows, err = previewBatch(b, &plan, filepath.Join(t.TempDir(), "draft.json"), dir)
	require.NoError(t, err)
	require.Empty(t, rows[0].URL)
}

func TestReferenceRecheckedAndWhitespacePreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.db")
	require.NoError(t, os.WriteFile(path, nil, 0600))
	db, err := openDB(path, false)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE podcasts(id INTEGER PRIMARY KEY,title,feed_url,deleted_at,is_subscribed);
 CREATE TABLE episodes(id INTEGER PRIMARY KEY,podcast_id,guid,title,published_date datetime,duration,medium_url,link,content,show_notes,collection_only,deleted_at);
 CREATE TABLE episode_external_refs(episode_id,podcast_id,external_podcast_id,external_episode_id,source_platform,deleted_at);
 INSERT INTO podcasts VALUES(1,'sample','https://example.org/rss',NULL,1);
 INSERT INTO episodes VALUES(1,1,'a','a',NULL,50,'',char(9,10,12288),'','',0,NULL),(2,1,'b','b',NULL,40,'','javascript:stop','','',0,NULL);
 INSERT INTO episode_external_refs VALUES(1,1,'6252b281d32de5100e54352d','6b256f11f0445a2001b3ff8d','xiaoyuzhoufm',NULL);`)
	require.NoError(t, err)
	plan := filepath.Join(t.TempDir(), "plan.json")
	c := config{dbPath: path, planPath: plan, operation: "preview"}
	var draft manifest
	require.NoError(t, freeze(db, &draft))
	require.NoError(t, savePlan(plan, draft))
	_, err = db.Exec("UPDATE episodes SET guid='new' WHERE id=1")
	require.NoError(t, err)
	require.ErrorContains(t, run(c, io.Discard), "快照或匹配依据已变化")
	_, err = db.Exec("UPDATE episodes SET guid='a' WHERE id=1")
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, run(c, &out))
	require.Contains(t, out.String(), "xiaoyuzhou:1")
	b, err := ol.ReadBatch(db, 1, nil)
	require.NoError(t, err)
	rows := b.Plan(t.Context(), func(_ context.Context, s ol.Source, _ []ol.Target) ol.Candidates {
		require.Equal(t, ol.SourceOfficial, s)
		return ol.Candidates{}
	})
	require.Len(t, rows, 1)
	r := rows[0]
	require.Equal(t, "\t\n　", r.Before)
	for _, change := range []string{"deleted_at=1", "external_podcast_id='changed'", "external_episode_id='changed'"} {
		tx, err := db.Begin()
		require.NoError(t, err)
		_, err = tx.Exec("UPDATE episode_external_refs SET " + change)
		require.NoError(t, err)
		changed, err := ol.SetLink(tx, r, false)
		require.NoError(t, err)
		require.False(t, changed, change)
		require.NoError(t, tx.Rollback())
	}
	tx, err := db.Begin()
	require.NoError(t, err)
	for _, undo := range []bool{false, true} {
		changed, err := ol.SetLink(tx, r, undo)
		require.NoError(t, err)
		require.True(t, changed)
	}
	var after string
	require.NoError(t, tx.QueryRow("SELECT link FROM episodes WHERE id=1").Scan(&after))
	require.Equal(t, r.Before, after)
	require.NoError(t, tx.Commit())
}
