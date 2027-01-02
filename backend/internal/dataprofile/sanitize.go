package dataprofile

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const SanitizerVersion = "v15"

// Persona tables contain manual identity corrections and copies of transcripts.
// Database-only snapshots remove them together with the processing artifact graph.
// Schema 31 (#376) added episode_collections / episode_collection_items: the
// reviewed classification is public source-derived discovery metadata (titles,
// recommendations, Show Notes, source URLs) with a nullable numeric episode_id
// FK; no credentials or user identity. URL-bearing text columns are registered
// in richTextColumns so snapshots keep the same URL normalization as episodes.
// Schema 32 (#377) added episode_external_refs / episode_collection_adoptions
// (public identity keys and adoption provenance only), episodes.collection_only
// and podcasts.external_episode_count (plain flags/counters), and public audio
// snapshot columns on episode_collection_items — reviewed in the same class.
// 迁移 v34（import_tasks，#398/#403）新增任务表后按当前 schema 重新计算的
// sanitizer 契约指纹。
// v37 新增的 podcast_feed_reviews 是后台任务状态。快照移除该表的行，
// 避免恢复开发数据时携带待执行的发现和补缺任务。
// v39 snapshots discard processing events with their parent runs.
// v40 adds a derived integer recency key from retained episode timestamps.
// v45–47 保留结构化收录关系、时间、来源标志与数值统计。
// 清空进程身份、生成状态、错误详情、巡检文本与来源恢复队列。
// v48 新增专家库四表（experts / expert_aliases / expert_appearances /
// expert_operations）：展示名、别名、机构说明、变更摘要与人物关联同属个人整理
// 内容，快照整表清除，与 people 系列表同类审查（#766 #768）。
// v49 新增观点/履历/整理状态三表：观点原文与履历条目同属个人整理内容，
// 快照整表清除（与 #768 四表同类审查）。
// v50 excludes all tracking, public research and private conversation records.
// v51–53 retain numeric elapsed times. Identity digests, scheduling and recovery evidence stay local.
// v54 only adds the share on ai_grants, which is removed in full.
// v55 original selection keywords are removed with the entire feed_gaps row.
// v57 frozen filters include private keywords. v58 contains complete
// unredacted report backups and fingerprints. Remove both before export.
// v59 核验请求快照和调用状态只留在当前环境。
const sanitizerSchemaFingerprint = "11e25111c0666c0e21684b6f8f138bb8ff3491a517d17bc3d5eac93a3ac0347f"

// v38 adds the reviewed partial ordering index for recent updates. It
// indexes existing episode timestamps. v39 adds the event lookup index and
// two triggers scoped to processing run creation and state transitions.
// v40 replaces the expression index and adds triggers for the integer key.
// v45/46 的去重、报告、任务和巡检状态索引仅引用已审查的列，v47 无新增索引。
// v48 的专家库索引仅引用本票四表的追踪列（配对唯一、专家、单集、别名、台账）。
// v49 三表索引仅引用本票追踪列（专家、单集、状态、配对唯一）。
// v50 indexes only expert / episode identifiers.
// v52 due-time index contains only scheduled timestamps.
// v56 change metadata contains private reading history. Remove all events.
// v60 adds a read index on reviewed episode columns (deleted_at, published_date, id).
const sanitizerSchemaObjectsFingerprint = "0794ce6bbf16174c89f66aaf56abc1ca051e02214517620512febc5889d75e0a"

var richTextURLPattern = regexp.MustCompile(`https?://[^\s<>"']+`)

// SanitizeSnapshot fails closed on every schema field not present in the
// current reviewed schema. A new field must therefore receive an explicit
// sanitizer review even when its name does not advertise that it is private.
func SanitizeSnapshot(db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("snapshot database is nil")
	}
	hadSearchFTS, err := normalizeReviewedProductionSchema(db)
	if err != nil {
		return err
	}
	unknown, err := unknownSensitiveColumns(db)
	if err != nil {
		return err
	}
	if len(unknown) != 0 {
		return fmt.Errorf("unknown sensitive columns require sanitizer review: %v", unknown)
	}

	transaction, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin sanitizer transaction: %w", err)
	}
	defer transaction.Rollback()
	if _, err := transaction.Exec("DELETE FROM sync_configs"); err != nil {
		return fmt.Errorf("clear sensitive sync configuration: %w", err)
	}
	for _, statement := range []string{
		`UPDATE podcasts
			 SET feed_url = 'snapshot://podcast/' || id,
			     newest_enclosure_url = '',
			     notes = '',
			     custom_cover_url = ''`,
		`UPDATE episodes
			 SET medium_url = '',
			     notes = ''`,
		`UPDATE workflows
		 SET scope_config = CASE
		       WHEN scope_type = 'specific_podcasts' THEN json_object(
		         'podcast_ids',
		         COALESCE(json_extract(scope_config, '$.podcast_ids'), json('[]'))
		       )
		       ELSE NULL
		     END,
		     rules_config = json_remove(COALESCE(rules_config, '{}'), '$.llm_user_prompt')`,
		"UPDATE reports SET llm_error = '', llm_error_kind = '', llm_attempt_started_at = NULL, llm_attempt_instance = ''",
		"DELETE FROM workflow_patrol_findings",
		"DELETE FROM episode_changes",
		"DELETE FROM feed_gaps",
		"UPDATE jobs SET selection=NULL",
		"DELETE FROM report_revisions",
		`UPDATE job_executions
		 SET error_message = '',
		     log_info = '',
		     feed_user_agent_approved_by = '',
		     podcast_feed_url = '',
		     feed_source_url = ''`,
		`UPDATE job_feed_attempts
		 SET feed_user_agent_approved_by = '',
		     source_url = ''`,
		"UPDATE feed_user_agent_gates SET approved_by = ''",
		"UPDATE feed_user_agent_gate_audits SET actor = ''",
		`UPDATE podcast_alternative_feeds
		 SET main_feed_url = '',
		     alternative_feed_url = ''`,
		// Schema 42 contains operational approvals, account identifiers and spending history.
		"DELETE FROM ai_routes", "DELETE FROM ai_attempts", "DELETE FROM ai_adjustments",
		"DELETE FROM ai_grant_snapshots", "DELETE FROM ai_pauses", "DELETE FROM ai_grants",
		"DELETE FROM podcast_feed_reviews",
		"DELETE FROM feed_snapshots",
		// Processing rows and their schedule history reference local artifact
		// paths, opaque provider identities, and private processing intent that
		// are not part of a database-only snapshot. Removing the whole graph is
		// safer and more truthful than retaining broken artifact, scheduling, or
		// external-delivery state.
		"DELETE FROM person_drafts", // Contains source text, evidence, edits and applied-request names.
		"DELETE FROM person_preparations",
		"DELETE FROM person_appearance_overrides",
		// 专家库追踪档案与人物同属个人整理内容：展示名、别名、机构说明、变更摘要、
		// 观点原文与履历都可能携带真实身份与私人关注点，整表清除（#766 #768/#769）。
		"DELETE FROM expert_seed_checks",
		"DELETE FROM expert_tracking",
		"DELETE FROM expert_public_sources",
		"DELETE FROM expert_public_checks",
		"DELETE FROM expert_chat_workspaces",
		"DELETE FROM expert_operations",
		"DELETE FROM expert_appearances",
		"DELETE FROM expert_aliases",
		"DELETE FROM experts",
		"DELETE FROM expert_statements",
		"DELETE FROM expert_career_events",
		"DELETE FROM expert_extractions",
		"DELETE FROM content_search_fragments",
		"DELETE FROM content_search_coverage",
		"DELETE FROM person_user_confirmations",
		"DELETE FROM speech_attributions",
		"DELETE FROM episode_appearances",
		"DELETE FROM person_aliases",
		"DELETE FROM people",
		"DELETE FROM episode_audio_assets",
		"DELETE FROM knowledge_deliveries",
		"DELETE FROM processing_run_events",
		"DELETE FROM processing_checkpoints",
		"DELETE FROM processing_schedule_items",
		"DELETE FROM episode_artifact_audio_recoveries",
		"DELETE FROM episode_artifact_sets",
		"DELETE FROM episode_processing_runs",
		"DELETE FROM processing_schedule_runs",
		// 历史同步任务的错误信息可能携带私有 Feed 主机与路径，与
		// job_executions.error_message 同等脱敏（#462）。
		"UPDATE podcast_history_sync_tasks SET error_message = ''",
		// 订阅同步批量任务（#603）的逐档进度与错误携带抓取错误原文（可能含
		// 私有 Feed 主机与路径），且是后台任务状态：快照移除整表行。
		"DELETE FROM sync_batch_tasks",
	} {
		if _, err := transaction.Exec(statement); err != nil {
			return fmt.Errorf("apply snapshot redaction: %w", err)
		}
	}
	if err := sanitizeEpisodeGUIDs(transaction); err != nil {
		return err
	}
	if err := sanitizeRichTextURLs(transaction); err != nil {
		return err
	}
	if hadSearchFTS {
		if err := rebuildReviewedSearchFTS(transaction); err != nil {
			return err
		}
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit sanitizer transaction: %w", err)
	}
	return VerifySanitizedSnapshot(db)
}

func VerifySanitizedSnapshot(db *sql.DB) error {
	unknown, err := unknownSensitiveColumns(db)
	if err != nil {
		return err
	}
	if len(unknown) != 0 {
		return fmt.Errorf("unknown sensitive columns require sanitizer review: %v", unknown)
	}
	var count int64
	if err := db.QueryRow("SELECT COUNT(*) FROM sync_configs").Scan(&count); err != nil {
		return fmt.Errorf("verify sync configuration redaction: %w", err)
	}
	if count != 0 {
		return fmt.Errorf("sensitive sync configuration remains after sanitization")
	}
	if err := verifyRichTextURLs(db); err != nil {
		return err
	}
	if err := verifyEpisodeGUIDs(db); err != nil {
		return err
	}
	if err := verifyReviewedSearchFTS(db); err != nil {
		return err
	}
	for _, check := range []struct {
		query string
		label string
	}{
		{"SELECT COUNT(*) FROM podcasts WHERE notes <> '' OR custom_cover_url <> ''", "podcast private fields"},
		{`SELECT COUNT(*) FROM podcasts
			  WHERE feed_url <> 'snapshot://podcast/' || id
			     OR newest_enclosure_url <> ''`, "podcast source URLs"},
		{"SELECT COUNT(*) FROM episodes WHERE medium_url <> '' OR notes <> ''", "episode private fields"},
		{`SELECT COUNT(*) FROM workflows
		  WHERE json_extract(COALESCE(scope_config, '{}'), '$.custom_urls') IS NOT NULL
		     OR json_extract(COALESCE(rules_config, '{}'), '$.llm_user_prompt') IS NOT NULL`, "workflow private configuration"},
		{"SELECT COUNT(*) FROM reports WHERE llm_error <> '' OR llm_error_kind <> '' OR llm_attempt_started_at IS NOT NULL OR llm_attempt_instance <> ''", "report LLM errors"},
		{"SELECT COUNT(*) FROM workflow_patrol_findings", "workflow patrol diagnostics"},
		{"SELECT COUNT(*) FROM episode_changes", "episode change history"},
		{"SELECT COUNT(*) FROM jobs WHERE selection IS NOT NULL", "original selection"},
		{"SELECT COUNT(*) FROM report_revisions", "report recovery snapshots"},
		{"SELECT COUNT(*) FROM feed_gaps", "workflow recovery evidence"},
		{"SELECT COUNT(*) FROM podcast_feed_reviews", "feed recovery queue"},
		{`SELECT COUNT(*) FROM job_executions
		  WHERE error_message <> ''
		     OR log_info <> ''
		     OR feed_user_agent_approved_by <> ''
		     OR podcast_feed_url <> ''
		     OR feed_source_url <> ''`, "job execution private fields"},
		{`SELECT COUNT(*) FROM job_feed_attempts
		  WHERE feed_user_agent_approved_by <> ''
		     OR source_url <> ''`, "job attempt private fields"},
		{"SELECT COUNT(*) FROM feed_user_agent_gates WHERE approved_by <> ''", "feed gate operator identities"},
		{"SELECT COUNT(*) FROM feed_user_agent_gate_audits WHERE actor <> ''", "feed gate audit identities"},
		{`SELECT COUNT(*) FROM podcast_alternative_feeds
		  WHERE main_feed_url <> '' OR alternative_feed_url <> ''`, "alternative Feed URLs"},
		{"SELECT COUNT(*) FROM feed_snapshots", "durable feed bodies"},
		{"SELECT COUNT(*) FROM episode_audio_assets", "managed episode audio paths and sources"},
		{"SELECT COUNT(*) FROM knowledge_deliveries", "knowledge delivery identities"},
		{"SELECT COUNT(*) FROM processing_run_events", "processing run events"},
		{"SELECT COUNT(*) FROM processing_checkpoints", "processing provider checkpoints"},
		{"SELECT COUNT(*) FROM processing_schedule_items", "processing schedule candidate history"},
		{"SELECT COUNT(*) FROM episode_artifact_audio_recoveries", "audio recovery state"},
		{"SELECT COUNT(*) FROM person_drafts", "person review drafts and applied requests"},
		{"SELECT COUNT(*) FROM person_preparations", "persona preparation decisions"},
		{"SELECT COUNT(*) FROM person_appearance_overrides", "persona appearance corrections"},
		{"SELECT COUNT(*) FROM content_search_fragments", "persona content_search_fragments"},
		{"SELECT COUNT(*) FROM content_search_coverage", "persona content_search_coverage"},
		{"SELECT COUNT(*) FROM person_user_confirmations", "persona person_user_confirmations"},
		{"SELECT COUNT(*) FROM speech_attributions", "persona speech_attributions"},
		{"SELECT COUNT(*) FROM episode_appearances", "persona episode_appearances"},
		{"SELECT COUNT(*) FROM person_aliases", "persona person_aliases"},
		{"SELECT COUNT(*) FROM people", "persona people"},
		{"SELECT COUNT(*) FROM experts", "expert profiles"},
		{"SELECT COUNT(*) FROM expert_aliases", "expert aliases"},
		{"SELECT COUNT(*) FROM expert_appearances", "expert appearances"},
		{"SELECT COUNT(*) FROM expert_seed_checks", "expert_seed_checks"},
		{"SELECT COUNT(*) FROM expert_tracking", "expert_tracking"},
		{"SELECT COUNT(*) FROM expert_public_sources", "expert_public_sources"},
		{"SELECT COUNT(*) FROM expert_public_checks", "expert_public_checks"},
		{"SELECT COUNT(*) FROM expert_chat_workspaces", "expert_chat_workspaces"},
		{"SELECT COUNT(*) FROM expert_operations", "expert change journal"},
		{"SELECT COUNT(*) FROM expert_statements", "expert statements"},
		{"SELECT COUNT(*) FROM expert_career_events", "expert career events"},
		{"SELECT COUNT(*) FROM expert_extractions", "expert extraction ledger"},
		{"SELECT COUNT(*) FROM episode_artifact_sets", "local processing artifact paths"},
		{"SELECT COUNT(*) FROM episode_processing_runs", "processing run metadata"},
		{"SELECT COUNT(*) FROM processing_schedule_runs", "processing schedule trigger history"},
		{"SELECT COUNT(*) FROM podcast_history_sync_tasks WHERE error_message <> ''", "history sync task errors"},
		{"SELECT COUNT(*) FROM sync_batch_tasks", "subscription sync batch tasks"},
	} {
		if err := db.QueryRow(check.query).Scan(&count); err != nil {
			return fmt.Errorf("verify %s redaction: %w", check.label, err)
		}
		if count != 0 {
			return fmt.Errorf("%s remain after sanitization", check.label)
		}
	}
	return nil
}

type richTextColumn struct {
	table  string
	column string
}

var richTextColumns = []richTextColumn{
	{table: "podcasts", column: "description"},
	{table: "podcasts", column: "cover_url"},
	{table: "podcasts", column: "link"},
	{table: "podcasts", column: "podcast_guid"},
	{table: "episodes", column: "show_notes"},
	{table: "episodes", column: "content"},
	{table: "episodes", column: "link"},
	{table: "episodes", column: "image_url"},
	{table: "reports", column: "content"},
	{table: "reports", column: "summary"},
	{table: "reports", column: "llm_summary"},
	{table: "reports", column: "structured_episodes"},
	// 清单快照列：公开来源的富文本与链接，按既有 URL 规范化处理。
	{table: "episode_collections", column: "description"},
	{table: "episode_collections", column: "source_url"},
	{table: "episode_collection_items", column: "recommendation"},
	{table: "episode_collection_items", column: "shownotes"},
	{table: "episode_collection_items", column: "episode_url"},
	{table: "episode_collection_items", column: "audio_url"},
	{table: "episode_collection_adoptions", column: "collection_url"},
	{table: "episode_collection_items", column: "image_url"},
	{table: "episode_collection_items", column: "podcast_cover_url"},
}

func sanitizeEpisodeGUIDs(transaction *sql.Tx) error {
	rows, err := transaction.Query("SELECT id, COALESCE(guid, '') FROM episodes ORDER BY id")
	if err != nil {
		return fmt.Errorf("read episode GUIDs for URL redaction: %w", err)
	}
	type update struct {
		id int64
	}
	var updates []update
	for rows.Next() {
		var id int64
		var value string
		if err := rows.Scan(&id, &value); err != nil {
			rows.Close()
			return fmt.Errorf("scan episode GUIDs for URL redaction: %w", err)
		}
		if sanitizeURLs(value) != value {
			updates = append(updates, update{id: id})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("read episode GUIDs for URL redaction: %w", err)
	}
	rows.Close()
	for _, item := range updates {
		if _, err := transaction.Exec(
			"UPDATE episodes SET guid = 'snapshot://episode-guid/' || id WHERE id = ?",
			item.id,
		); err != nil {
			return fmt.Errorf("redact episode GUID URL: %w", err)
		}
	}
	return nil
}

func verifyEpisodeGUIDs(db *sql.DB) error {
	rows, err := db.Query("SELECT id, COALESCE(guid, '') FROM episodes ORDER BY id")
	if err != nil {
		return fmt.Errorf("read episode GUIDs for URL verification: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var value string
		if err := rows.Scan(&id, &value); err != nil {
			return fmt.Errorf("scan episode GUIDs for URL verification: %w", err)
		}
		if sanitizeURLs(value) != value {
			return fmt.Errorf("episodes.guid row %d retains URL credentials, query, or fragment", id)
		}
	}
	return rows.Err()
}

func sanitizeRichTextURLs(transaction *sql.Tx) error {
	for _, field := range richTextColumns {
		query := fmt.Sprintf(
			"SELECT rowid, COALESCE(%s, '') FROM %s",
			quoteIdentifier(field.column),
			quoteIdentifier(field.table),
		)
		rows, err := transaction.Query(query)
		if err != nil {
			return fmt.Errorf("read %s.%s for URL redaction: %w", field.table, field.column, err)
		}
		type update struct {
			rowID int64
			value string
		}
		var updates []update
		for rows.Next() {
			var rowID int64
			var value string
			if err := rows.Scan(&rowID, &value); err != nil {
				rows.Close()
				return fmt.Errorf("scan %s.%s for URL redaction: %w", field.table, field.column, err)
			}
			sanitized := sanitizeURLs(value)
			if sanitized != value {
				updates = append(updates, update{rowID: rowID, value: sanitized})
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("read %s.%s for URL redaction: %w", field.table, field.column, err)
		}
		rows.Close()
		for _, item := range updates {
			statement := fmt.Sprintf(
				"UPDATE %s SET %s = ? WHERE rowid = ?",
				quoteIdentifier(field.table),
				quoteIdentifier(field.column),
			)
			if _, err := transaction.Exec(statement, item.value, item.rowID); err != nil {
				return fmt.Errorf("redact %s.%s URLs: %w", field.table, field.column, err)
			}
		}
	}
	return nil
}

func verifyRichTextURLs(db *sql.DB) error {
	for _, field := range richTextColumns {
		query := fmt.Sprintf(
			"SELECT rowid, COALESCE(%s, '') FROM %s",
			quoteIdentifier(field.column),
			quoteIdentifier(field.table),
		)
		rows, err := db.Query(query)
		if err != nil {
			return fmt.Errorf("read %s.%s for URL verification: %w", field.table, field.column, err)
		}
		for rows.Next() {
			var rowID int64
			var value string
			if err := rows.Scan(&rowID, &value); err != nil {
				rows.Close()
				return fmt.Errorf("scan %s.%s for URL verification: %w", field.table, field.column, err)
			}
			if sanitizeURLs(value) != value {
				rows.Close()
				return fmt.Errorf("%s.%s row %d retains URL credentials, query, or fragment", field.table, field.column, rowID)
			}
			if field.column == "structured_episodes" && value != "" {
				var structured any
				if err := json.Unmarshal([]byte(value), &structured); err != nil {
					rows.Close()
					return fmt.Errorf("verify %s.%s JSON: %w", field.table, field.column, err)
				}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("read %s.%s for URL verification: %w", field.table, field.column, err)
		}
		rows.Close()
	}
	return nil
}

func sanitizeURLs(value string) string {
	return richTextURLPattern.ReplaceAllStringFunc(value, func(candidate string) string {
		trailing := ""
		for len(candidate) > 0 {
			last := candidate[len(candidate)-1]
			if !strings.ContainsRune(")]}.,;", rune(last)) {
				break
			}
			trailing = string(last) + trailing
			candidate = candidate[:len(candidate)-1]
		}
		parsed, err := url.Parse(candidate)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return candidate + trailing
		}
		parsed.User = nil
		parsed.RawQuery = ""
		parsed.ForceQuery = false
		parsed.Fragment = ""
		return parsed.String() + trailing
	})
}

func unknownSensitiveColumns(db *sql.DB) ([]string, error) {
	expected, err := currentSanitizerSchema()
	if err != nil {
		return nil, err
	}
	actual, err := schemaColumns(db)
	if err != nil {
		return nil, err
	}
	_, ignoredSearchFTSTables, err := reviewedSearchFTSSchema(db)
	if err != nil {
		return nil, err
	}
	for table := range ignoredSearchFTSTables {
		delete(actual, table)
	}
	var unknown []string
	for table, columns := range actual {
		expectedColumns, tableKnown := expected[table]
		if !tableKnown {
			unknown = append(unknown, "unexpected:"+table+".*")
			continue
		}
		for column := range columns {
			if _, known := expectedColumns[column]; !known {
				unknown = append(unknown, "unexpected:"+table+"."+column)
			}
		}
	}
	for table, columns := range expected {
		actualColumns, tableFound := actual[table]
		if !tableFound {
			unknown = append(unknown, "missing:"+table+".*")
			continue
		}
		for column := range columns {
			if _, found := actualColumns[column]; !found {
				unknown = append(unknown, "missing:"+table+"."+column)
			}
		}
	}
	sort.Strings(unknown)
	return unknown, nil
}

func currentSanitizerSchema() (map[string]map[string]struct{}, error) {
	directory, err := os.MkdirTemp("", "magicpodcast-sanitizer-schema-*")
	if err != nil {
		return nil, fmt.Errorf("create sanitizer schema workspace: %w", err)
	}
	defer os.RemoveAll(directory)
	path := filepath.Join(directory, "reference.db")
	if err := buildFixtureDatabase(path); err != nil {
		return nil, fmt.Errorf("build sanitizer schema reference: %w", err)
	}
	reference, err := openSQLDatabase(path, true)
	if err != nil {
		return nil, fmt.Errorf("open sanitizer schema reference: %w", err)
	}
	defer reference.Close()
	schema, err := schemaColumns(reference)
	if err != nil {
		return nil, err
	}
	actualFingerprint := schemaFingerprint(schema)
	if actualFingerprint != sanitizerSchemaFingerprint {
		return nil, fmt.Errorf(
			"sanitizer schema contract requires review: got %s",
			actualFingerprint,
		)
	}
	return schema, nil
}

func schemaFingerprint(schema map[string]map[string]struct{}) string {
	var fields []string
	for table, columns := range schema {
		for column := range columns {
			fields = append(fields, table+"."+column)
		}
	}
	sort.Strings(fields)
	sum := sha256.Sum256([]byte(strings.Join(fields, "\n")))
	return fmt.Sprintf("%x", sum)
}

func schemaColumns(db *sql.DB) (map[string]map[string]struct{}, error) {
	rows, err := db.Query(`
		SELECT name
		FROM sqlite_master
		WHERE type = 'table'
		  AND name NOT LIKE 'sqlite_%'
		ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list snapshot tables: %w", err)
	}
	defer rows.Close()
	result := make(map[string]map[string]struct{})
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return nil, err
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, table := range tables {
		query := fmt.Sprintf("PRAGMA table_xinfo(%s)", quoteIdentifier(table))
		columns, err := db.Query(query)
		if err != nil {
			return nil, fmt.Errorf("inspect table %s: %w", table, err)
		}
		for columns.Next() {
			var (
				cid          int
				name         string
				columnType   string
				notNull      int
				defaultValue any
				primaryKey   int
				hidden       int
			)
			if err := columns.Scan(
				&cid,
				&name,
				&columnType,
				&notNull,
				&defaultValue,
				&primaryKey,
				&hidden,
			); err != nil {
				columns.Close()
				return nil, err
			}
			if result[table] == nil {
				result[table] = make(map[string]struct{})
			}
			result[table][name] = struct{}{}
		}
		if err := columns.Err(); err != nil {
			columns.Close()
			return nil, err
		}
		columns.Close()
	}
	return result, nil
}

func quoteIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}
