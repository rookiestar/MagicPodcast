package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"magicpodcast/internal/feed"
	ol "magicpodcast/internal/originallink"
)

type manifest struct {
	FrozenAt time.Time
	Pending  map[uint][]ol.Record `json:",omitempty"`
	Scope    map[uint][]uint
	Archive  *ol.ArchiveProgress `json:",omitempty"`
	Pages    map[uint]pageProof  `json:",omitempty"`
	Rows     []ol.Record
}

type pageProof struct {
	Fingerprint string
	Decision    ol.Decision
}

func savePlan(path string, m manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "links-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

// Freeze in one short read transaction. No DB transaction spans HTTP calls.
func freeze(db *sql.DB, plan *manifest) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	plan.FrozenAt = time.Now().UTC()
	plan.Scope = map[uint][]uint{}
	rows, err := tx.Query(ol.GapQuery + " ORDER BY e.id")
	if err != nil {
		return err
	}
	for rows.Next() {
		var pid, id uint
		if e := rows.Scan(&pid, &id); e != nil {
			rows.Close()
			return e
		}
		plan.Scope[pid] = append(plan.Scope[pid], id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	plan.Pending = map[uint][]ol.Record{}
	for pid, ids := range plan.Scope {
		b, err := ol.ReadBatch(tx, pid, nil)
		if err != nil {
			return err
		}
		plan.Pending[pid] = b.Snapshot()
		if len(plan.Pending[pid]) != len(ids) {
			return fmt.Errorf("播客 %d 冻结数量不符", pid)
		}
	}
	return tx.Commit()
}

func preview(db *sql.DB, path string, dir *ol.Directory, out io.Writer) error {
	var plan manifest
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if err := freeze(db, &plan); err != nil {
			return err
		}
		if err := savePlan(path, plan); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if err = json.Unmarshal(raw, &plan); err != nil {
		return err
	}
	done := map[uint]bool{}
	for _, row := range plan.Rows {
		done[row.PodcastID] = true
	}
	shows := slices.Sorted(maps.Keys(plan.Scope))
	slices.SortStableFunc(shows, func(a, b uint) int { return len(plan.Scope[b]) - len(plan.Scope[a]) })
	for _, pid := range shows {
		if done[pid] {
			continue
		}
		ids := map[uint]bool{}
		for _, id := range plan.Scope[pid] {
			ids[id] = true
		}
		b, err := ol.ReadBatch(db, pid, ids)
		if err != nil {
			return err
		}
		if !slices.Equal(b.Snapshot(), plan.Pending[pid]) {
			return fmt.Errorf("播客 %d 的快照或匹配依据已变化", pid)
		}
		entries, err := previewBatch(b, &plan, path, dir)
		if err != nil {
			return err
		}
		if len(entries) != len(ids) {
			return fmt.Errorf("播客 %d 预览范围发生变化，请核实快照", pid)
		}
		plan.Rows = append(plan.Rows, entries...)
		delete(plan.Pending, pid)
		if len(plan.Pending) == 0 {
			ol.RejectSharedRecords(plan.Rows)
		}
		plan.Pages = nil
		plan.Archive = nil
		if err := savePlan(path, plan); err != nil {
			return err
		}
		fmt.Fprintf(out, "已预览 %d 共 %d 期\n", pid, len(entries))
	}
	return nil
}

// Retain only the in-progress publisher pages. Platform lists stay batched.
func previewBatch(b ol.Batch, plan *manifest, path string, dir *ol.Directory) ([]ol.Record, error) {
	if plan.Pages == nil {
		plan.Pages = map[uint]pageProof{}
	}
	var saveErr error
	dir.SavePage = func(t ol.Target, d ol.Decision) error {
		if saveErr != nil {
			return saveErr
		}
		plan.Pages[t.ID] = pageProof{t.Fingerprint(), d}
		saveErr = savePlan(path, *plan)
		return saveErr
	}
	if plan.Archive == nil {
		plan.Archive = &ol.ArchiveProgress{}
	}
	dir.Archive = plan.Archive
	dir.SaveArchive = func() error {
		saveErr = savePlan(path, *plan)
		return saveErr
	}
	defer func() { dir.SavePage = nil; dir.Archive = nil; dir.SaveArchive = nil }()
	fetch := dir.Lookup(ol.ShowFor(b.Feed))
	saved := map[uint]ol.Decision{}
	for _, t := range b.Targets {
		if hit, ok := plan.Pages[t.ID]; ok && hit.Fingerprint == t.Fingerprint() {
			saved[t.ID] = hit.Decision
		}
	}
	rows := b.Plan(context.Background(), ol.WithVerified(fetch, ol.SourceOfficial, saved))
	return rows, saveErr
}

func runManifest(c config, out io.Writer) error {
	writing := c.operation == "write" || c.operation == "undo"
	if c.apply != writing || writing && c.confirm != applyConfirmation || !writing && c.operation != "preview" && c.operation != "audit" {
		return fmt.Errorf("写入和撤销需要 --apply 及确认串，预览和审计须只读")
	}
	db, err := openDB(c.dbPath, !writing)
	if err != nil {
		return err
	}
	defer db.Close()
	if c.operation == "preview" {
		if filepath.Clean(c.planPath) == filepath.Clean(c.dbPath) {
			return fmt.Errorf("清单与数据库路径重合")
		}
		if err := preview(db, c.planPath, ol.NewDirectory(feed.NewFetcher(15*time.Second)), out); err != nil {
			return err
		}
	}
	data, err := os.ReadFile(c.planPath)
	if err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	var plan manifest
	if err := json.Unmarshal(data, &plan); err != nil {
		return err
	}
	pending := map[uint]uint{}
	for pid, ids := range plan.Scope {
		for _, id := range ids {
			if id == 0 || pending[id] != 0 {
				return fmt.Errorf("重复编号 %d", id)
			}
			pending[id] = pid
		}
	}
	groups := map[uint][]ol.Record{}
	for _, r := range plan.Rows {
		if pending[r.EpisodeID] != r.PodcastID || r.PodcastID == 0 {
			return fmt.Errorf("单集范围不符 %d", r.EpisodeID)
		}
		delete(pending, r.EpisodeID)
		groups[r.PodcastID] = append(groups[r.PodcastID], r)
	}
	if len(pending) != 0 {
		return fmt.Errorf("预览未完成，剩余 %d", len(pending))
	}
	fmt.Fprintf(out, "目标 %s，%d 期，SHA256 %s\n", c.dbPath, len(plan.Rows), digest)
	for _, pid := range slices.Sorted(maps.Keys(groups)) {
		count := map[ol.Source]int{}
		for _, r := range groups[pid] {
			count[r.Source]++
		}
		fmt.Fprintf(out, "%d %s %d %v\n", pid, groups[pid][0].Podcast, len(groups[pid]), count)
	}
	if !writing && c.operation == "preview" {
		return nil
	}
	if digest != c.reviewed {
		return fmt.Errorf("清单与审阅摘要不符")
	}
	if c.onlyShow > 0 && len(groups[c.onlyShow]) == 0 {
		return fmt.Errorf("节目超出范围")
	}
	if writing {
		backup := prepareBackup(c)
		if err := backupDatabase(db, backup); err != nil {
			return err
		}
		fmt.Fprintln(out, "已校验备份", backup)
	}
	return executePlan(db, c, groups, digest, out)
}

func executePlan(db *sql.DB, c config, groups map[uint][]ol.Record, digest string, out io.Writer) error {
	journal := c.planPath + ".changes.db"
	if c.operation == "audit" || c.operation == "undo" {
		if _, err := os.Stat(journal); err != nil {
			return fmt.Errorf("需要与清单配对的变更记录: %w", err)
		}
	}
	if c.operation == "audit" {
		absolute, err := filepath.Abs(journal)
		if err != nil {
			return err
		}
		journal = (&url.URL{Scheme: "file", Path: absolute, RawQuery: "mode=ro"}).String()
	}
	if c.apply {
		f, err := os.OpenFile(journal, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	if _, err := db.Exec("ATTACH DATABASE ? AS auditlog", journal); err != nil {
		return err
	}
	target, err := filepath.Abs(c.dbPath)
	if err != nil {
		return err
	}
	target, err = filepath.EvalSymlinks(target)
	if err != nil {
		return err
	}
	if c.operation == "write" {
		if _, err := db.Exec("CREATE TABLE IF NOT EXISTS auditlog.target(id integer primary key, path text, digest text)"); err != nil {
			return err
		}
		if _, err := db.Exec("INSERT OR IGNORE INTO auditlog.target VALUES(1,?,?)", target, digest); err != nil {
			return err
		}
		if _, err := db.Exec("CREATE TABLE IF NOT EXISTS auditlog.changes(plan text,id integer,url text,primary key(plan,id))"); err != nil {
			return err
		}
	}
	var paired int
	if err := db.QueryRow("SELECT count(*) FROM auditlog.target WHERE id=1 AND path=? AND digest=?", target, digest).Scan(&paired); err != nil {
		return err
	}
	if paired != 1 {
		return fmt.Errorf("变更记录与数据库或已审阅清单不匹配")
	}
	totals := map[string]int{}
	newGaps := 0
	pendingIDs := map[uint]bool{}
	if c.operation == "audit" {
		for _, list := range groups {
			for _, r := range list {
				pendingIDs[r.EpisodeID] = true
			}
		}
	}
	for _, pid := range slices.Sorted(maps.Keys(groups)) {
		if c.onlyShow != 0 && pid != c.onlyShow {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		var receipt bytes.Buffer
		err = processShow(tx, c.operation, digest, groups[pid], &receipt, totals)
		if err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if _, err := receipt.WriteTo(out); err != nil {
			return err
		}
	}
	if c.operation == "audit" && c.onlyShow == 0 {
		current, err := db.Query(ol.GapQuery)
		if err != nil {
			return err
		}
		defer current.Close()
		for current.Next() {
			var pid, id uint
			if err := current.Scan(&pid, &id); err != nil {
				return err
			}
			if _, inPlan := pendingIDs[id]; !inPlan {
				fmt.Fprintln(out, "范围外新增缺口", id)
				newGaps++
			}
		}
		if err := current.Err(); err != nil {
			return err
		}
		fmt.Fprintln(out, "新增缺口数", newGaps)
	}
	fmt.Fprintln(out, totals)
	return nil
}

func processShow(tx *sql.Tx, op, digest string, rows []ol.Record, out io.Writer, totals map[string]int) error {
	for _, r := range rows {
		var prior string
		err := tx.QueryRow("SELECT url FROM auditlog.changes WHERE plan=? AND id=?", digest, r.EpisodeID).Scan(&prior)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		state := "跳过"
		if op == "audit" {
			var now string
			err := tx.QueryRow("SELECT coalesce(e.link,'') FROM episodes e JOIN podcasts p ON p.id=e.podcast_id WHERE e.id=? AND e.podcast_id=? AND "+ol.Eligible, r.EpisodeID, r.PodcastID).Scan(&now)
			switch {
			case err == sql.ErrNoRows:
				state = "移出"
			case err != nil:
				return err
			case strings.TrimSpace(now) == "":
				state = "仍缺"
			case prior != "" && now == prior:
				state = "本批补齐"
			default:
				state = "另行补齐"
			}
		} else if r.URL != "" && (op == "write" && prior == "" || op == "undo" && prior == r.URL) {
			changed, err := ol.SetLink(tx, r, op == "undo")
			if err != nil {
				return err
			}
			if changed {
				state = op
				if op == "write" {
					_, err = tx.Exec("INSERT INTO auditlog.changes VALUES(?,?,?)", digest, r.EpisodeID, r.URL)
				} else {
					_, err = tx.Exec("DELETE FROM auditlog.changes WHERE plan=? AND id=?", digest, r.EpisodeID)
				}
				if err != nil {
					return err
				}
			} else {
				state = "已变化或冲突"
			}
		}
		totals[state]++
		if _, err := fmt.Fprintln(out, r.PodcastID, r.EpisodeID, r.Source, state); err != nil {
			return err
		}
	}
	return nil
}
