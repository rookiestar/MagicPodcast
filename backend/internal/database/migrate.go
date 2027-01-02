package database

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const CurrentSchemaVersion = 60

var ErrSchemaNotReady = errors.New("database schema is not ready")

// SchemaMigration is the durable record of an explicitly applied schema
// change. It deliberately contains metadata only; the recovery source is the
// verified backup recorded by the migration command.
type SchemaMigration struct {
	Version   int       `gorm:"primaryKey"`
	Name      string    `gorm:"size:200;not null"`
	AppliedAt time.Time `gorm:"not null"`
}

func (SchemaMigration) TableName() string { return "schema_migrations" }

type Migration struct {
	Version                     int
	Name                        string
	Description                 string
	Apply                       func(*gorm.DB) error
	RequiresForeignKeysDisabled bool
	Contract                    MigrationContract
}

type SchemaStatus struct {
	MigrationTablePresent bool
	CurrentVersion        int
	RequiredTablesMissing []string
	Pending               []Migration
}

func migrationRegistry() []Migration {
	return []Migration{
		{
			Version:     1,
			Name:        "baseline-current-model",
			Description: "Create the current model tables and indexes, or record an existing complete schema as the baseline.",
			Apply:       applyBaselineMigration,
		},
		{
			Version:     2,
			Name:        "feed-access-observability",
			Description: "Persist bounded Feed access status, timing, source, freshness, and whitelisted response metadata.",
			Apply:       applyFeedAccessObservabilityMigration,
		},
		{
			Version:     3,
			Name:        "feed-snapshot-retrieved-at",
			Description: "Persist the retrieval time of the content used by a Feed execution, including last-good snapshots.",
			Apply:       applyFeedSnapshotRetrievedAtMigration,
		},
		{
			Version:     4,
			Name:        "feed-circuit-state",
			Description: "Persist whether a Feed execution was opened, skipped by, or probing a domain circuit.",
			Apply:       applyFeedCircuitStateMigration,
		},
		{
			Version:     5,
			Name:        "feed-source-verification",
			Description: "Persist the selected Feed source URL and PodcastIndex identity verification result.",
			Apply:       applyFeedSourceVerificationMigration,
		},
		{
			Version:     6,
			Name:        "scheduler-run-history",
			Description: "Create the scheduler run history table used for consecutive-failure observation.",
			Apply:       applySchedulerRunHistoryMigration,
		},
		{
			Version:     7,
			Name:        "feed-snapshots-last-good",
			Description: "Create the bounded feed_snapshots table used to persist last-good Feed snapshots for restart recovery.",
			Apply:       applyFeedSnapshotsMigration,
		},
		{
			Version:     8,
			Name:        "podcast-alternative-feeds",
			Description: "Cache pre-verified alternative Feed URLs keyed by podcast, main feed, and stable identity (#37).",
			Apply:       applyPodcastAlternativeFeedsMigration,
		},
		{
			Version:     9,
			Name:        "job-feed-attempts",
			Description: "Append-only safe Feed attempt metadata per Job for causal history (#39).",
			Apply:       applyJobFeedAttemptsMigration,
		},
		{
			Version:     10,
			Name:        "job-compensation-links",
			Description: "Bidirectional links between partial Jobs and compensation retry Jobs (#40).",
			Apply:       applyJobCompensationLinksMigration,
		},
		{
			Version:     11,
			Name:        "job-execution-failure-phase",
			Description: "Persist Feed failure_phase on JobExecution final projection for attempt history (#39).",
			Apply:       applyJobExecutionFailurePhaseMigration,
		},
		{
			Version:     12,
			Name:        "single-active-workflow-job",
			Description: "Enforce one pending/running/finalizing Job per workflow with a partial unique index (#38).",
			Apply:       applySingleActiveWorkflowJobMigration,
		},
		{
			Version:     13,
			Name:        "feed-user-agent-gates",
			Description: "Persist domain and User-Agent fingerprint blocks across Jobs and restarts (#48).",
			Apply:       applyFeedUserAgentGatesMigration,
		},
		{
			Version:     14,
			Name:        "feed-user-agent-recovery",
			Description: "Add audited human probe approval and distinct-Feed gradual User-Agent recovery state (#49).",
			Apply:       applyFeedUserAgentRecoveryMigration,
		},
		{
			Version:     15,
			Name:        "episode-triage-decisions",
			Description: "Persist one idempotent pending, shortlisted, or discarded decision per library episode (#55).",
			Apply:       applyEpisodeTriageDecisionsMigration,
		},
		{
			Version:     16,
			Name:        "homepage-workflow-reports",
			Description: "Add workflow homepage publish config and structured report episodes for discovery (#89/#90).",
			Apply:       applyHomepageWorkflowReportsMigration,
		},
		{
			Version:     17,
			Name:        "episode-consumption-state",
			Description: "Expand episode triage into one cross-day consumption state for Inbox, queues, reading, and in-progress intent (#101/#102).",
			Apply:       applyEpisodeConsumptionStateMigration,
		},
		{
			Version:     18,
			Name:        "consumption-queue-order",
			Description: "Persist independent queue positions and revisions for precise Inbox ordering (#157).",
			Apply:       applyConsumptionQueueOrderMigration,
		},
		{
			Version:     19,
			Name:        "episode-completion-facts",
			Description: "Persist one durable completion fact per episode and backfill only provable current Done state (#168/#169).",
			Apply:       applyEpisodeCompletionFactsMigration,
		},
		{
			Version:     20,
			Name:        "episode-processing-foundation",
			Description: "Persist episode processing runs, checkpoints, immutable artifact sets, and independent knowledge deliveries (#179).",
			Apply:       applyEpisodeProcessingFoundationMigration,
		},
		{
			Version:     21,
			Name:        "managed-episode-audio-assets",
			Description: "Persist managed episode-audio preparation state without retaining source URLs or exposing local paths (#181).",
			Apply:       applyEpisodeAudioAssetMigration,
		},
		{
			Version:     22,
			Name:        "focus-processing-schedule-history",
			Description: "Persist idempotent Focus schedule triggers and candidate outcomes without reusing Feed workflow scheduling (#182).",
			Apply:       applyFocusProcessingScheduleMigration,
		},
		{
			Version:     23,
			Name:        "episode-video-availability",
			Description: "Persist Xiaoyuzhou episode video tri-state on episodes without storing signed HLS (#199).",
			Apply:       applyEpisodeVideoAvailabilityMigration,
		},
		{
			Version:                     24,
			Name:                        "episode-video-availability-check",
			Description:                 "Constrain persisted Xiaoyuzhou episode video tri-state values (#199).",
			Apply:                       applyEpisodeVideoAvailabilityConstraintMigration,
			RequiresForeignKeysDisabled: true,
		},
		{
			Version:     25,
			Name:        "native-minutes-artifact-integrity",
			Description: "Add forward-compatible audio, Minutes summary, and transcript timeline integrity fields to immutable artifact sets (#206).",
			Apply:       applyNativeMinutesArtifactIntegrityMigration,
			Contract: MigrationContract{
				SchemaChanges: []SchemaChangeRule{
					{Operation: SchemaChangeAddColumn, Table: "episode_artifact_sets", Object: "audio_sha256"},
					{Operation: SchemaChangeAddColumn, Table: "episode_artifact_sets", Object: "minutes_summary_sha256"},
					{Operation: SchemaChangeAddColumn, Table: "episode_artifact_sets", Object: "transcript_timeline_sha256"},
				},
			},
		},
		{
			Version:     26,
			Name:        "episode-artifact-audio-recovery",
			Description: "Persist explicit, restart-safe recovery state for immutable artifact-set audio without changing processing or delivery state (#234).",
			Apply:       applyEpisodeArtifactAudioRecoveryMigration,
			Contract: MigrationContract{
				SchemaChanges: []SchemaChangeRule{
					{Operation: SchemaChangeCreateTable, Table: models.EpisodeArtifactAudioRecovery{}.TableName()},
					{Operation: SchemaChangeCreateIndex, Table: models.EpisodeArtifactAudioRecovery{}.TableName(), Object: "idx_episode_artifact_audio_recoveries_artifact_set_id"},
					{Operation: SchemaChangeCreateIndex, Table: models.EpisodeArtifactAudioRecovery{}.TableName(), Object: "idx_episode_artifact_audio_recoveries_claim"},
					{Operation: SchemaChangeCreateIndex, Table: models.EpisodeArtifactAudioRecovery{}.TableName(), Object: "idx_episode_artifact_audio_recoveries_next_attempt"},
				},
			},
		},
		{
			Version:     27,
			Name:        "person-identity-and-speech-attribution",
			Description: "Persist people, aliases, per-episode appearances, correctable speech attribution, and user confirmations without rewriting original transcripts (#326).",
			Apply:       applyPersonIdentityMigration,
			Contract: MigrationContract{
				SchemaChanges: []SchemaChangeRule{
					{Operation: SchemaChangeCreateTable, Table: models.Person{}.TableName()},
					{Operation: SchemaChangeCreateIndex, Table: models.Person{}.TableName(), Object: "idx_people_stable_key"},
					{Operation: SchemaChangeCreateTable, Table: models.PersonAlias{}.TableName()},
					{Operation: SchemaChangeCreateIndex, Table: models.PersonAlias{}.TableName(), Object: "idx_person_aliases_person_alias"},
					{Operation: SchemaChangeCreateIndex, Table: models.PersonAlias{}.TableName(), Object: "idx_person_aliases_alias"},
					{Operation: SchemaChangeCreateTable, Table: models.EpisodeAppearance{}.TableName()},
					{Operation: SchemaChangeCreateIndex, Table: models.EpisodeAppearance{}.TableName(), Object: "idx_episode_appearances_episode_person"},
					{Operation: SchemaChangeCreateIndex, Table: models.EpisodeAppearance{}.TableName(), Object: "idx_episode_appearances_episode"},
					{Operation: SchemaChangeCreateTable, Table: models.SpeechAttribution{}.TableName()},
					{Operation: SchemaChangeCreateIndex, Table: models.SpeechAttribution{}.TableName(), Object: "idx_speech_attributions_source_fragment"},
					{Operation: SchemaChangeCreateIndex, Table: models.SpeechAttribution{}.TableName(), Object: "idx_speech_attributions_person_status"},
					{Operation: SchemaChangeCreateTable, Table: models.PersonUserConfirmation{}.TableName()},
					{Operation: SchemaChangeCreateIndex, Table: models.PersonUserConfirmation{}.TableName(), Object: "idx_person_user_confirmations_subject"},
				},
			},
		},
		{
			Version:     28,
			Name:        "content-search-fragments",
			Description: "Persist a Copilot-independent in-library fragment index over transcripts and Show Notes, with current-version coverage (#327).",
			Apply:       applyContentSearchMigration,
			Contract: MigrationContract{
				SchemaChanges: []SchemaChangeRule{
					{Operation: SchemaChangeCreateTable, Table: models.ContentSearchFragment{}.TableName()},
					{Operation: SchemaChangeCreateIndex, Table: models.ContentSearchFragment{}.TableName(), Object: "idx_content_search_fragments_identity"},
					{Operation: SchemaChangeCreateIndex, Table: models.ContentSearchFragment{}.TableName(), Object: "idx_content_search_fragments_query"},
					{Operation: SchemaChangeCreateTable, Table: models.ContentSearchCoverage{}.TableName()},
					{Operation: SchemaChangeCreateIndex, Table: models.ContentSearchCoverage{}.TableName(), Object: "idx_content_search_coverage_source"},
					{Operation: SchemaChangeCreateTrigger, Table: "episodes", Object: "invalidate_persona_on_show_notes"},
				},
			},
		},
		{
			Version:     29,
			Name:        "person-preparation-evidence-version",
			Description: "Track current identity evidence separately from source versions; legacy automatic identities require preparation.",
			Apply:       applyPersonPreparationMigration,
			Contract: MigrationContract{
				SchemaChanges: []SchemaChangeRule{
					{Operation: SchemaChangeCreateTable, Table: models.PersonPreparation{}.TableName()},
					{Operation: SchemaChangeCreateTable, Table: models.PersonAppearanceOverride{}.TableName()},
					{Operation: SchemaChangeDropTrigger, Table: "episodes", Object: "invalidate_persona_on_show_notes"},
					{Operation: SchemaChangeCreateTrigger, Table: "episodes", Object: "invalidate_person_preparation_on_episode_metadata"},
					{Operation: SchemaChangeCreateTrigger, Table: "podcasts", Object: "invalidate_person_preparation_on_podcast_metadata"},
				},
			},
		},
		{
			Version:     30,
			Name:        "person-review-drafts",
			Description: "Persist user review drafts separately from applied speech attribution (#346).",
			Apply: func(db *gorm.DB) error {
				for _, sql := range []string{models.PersonDraftCreateSQL, models.PersonDraftIndexSQL} {
					if err := db.Exec(sql).Error; err != nil {
						return err
					}
				}
				return nil
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: "person_drafts"},
				{Operation: SchemaChangeCreateIndex, Table: "person_drafts", Object: "idx_person_drafts_episode"},
			}},
		},
		{
			Version:     31,
			Name:        "episode-collections",
			Description: "Persist imported external episode collections and ordered item snapshots, separate from the personal library (#376).",
			Apply:       applyEpisodeCollectionsMigration,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: models.EpisodeCollection{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeCollection{}.TableName(), Object: "idx_episode_collections_source_external"},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeCollection{}.TableName(), Object: "idx_episode_collections_deleted_at"},
				{Operation: SchemaChangeCreateTable, Table: models.EpisodeCollectionItem{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeCollectionItem{}.TableName(), Object: "idx_episode_collection_items_collection_eid"},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeCollectionItem{}.TableName(), Object: "idx_episode_collection_items_episode"},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeCollectionItem{}.TableName(), Object: "idx_episode_collection_items_external_podcast_id"},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeCollectionItem{}.TableName(), Object: "idx_episode_collection_items_deleted_at"},
			}},
		},
		{
			Version:     32,
			Name:        "episode-collection-adoption-identity",
			Description: "Persist atomic episode adoption facts: external identity mapping, adoption source summaries, and the collection-only workflow flag (#377).",
			Apply:       applyEpisodeCollectionAdoptionIdentityMigration,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeAddColumn, Table: "episodes", Object: "collection_only"},
				{Operation: SchemaChangeAddColumn, Table: "podcasts", Object: "external_episode_count"},
				{Operation: SchemaChangeCreateTable, Table: models.EpisodeExternalRef{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeExternalRef{}.TableName(), Object: "idx_episode_external_refs_identity"},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeExternalRef{}.TableName(), Object: "idx_episode_external_refs_episode"},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeExternalRef{}.TableName(), Object: "idx_episode_external_refs_deleted_at"},
				{Operation: SchemaChangeCreateTable, Table: models.EpisodeCollectionAdoption{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeCollectionAdoption{}.TableName(), Object: "idx_episode_collection_adoptions_episode_collection"},
				{Operation: SchemaChangeCreateIndex, Table: models.EpisodeCollectionAdoption{}.TableName(), Object: "idx_episode_collection_adoptions_deleted_at"},
			}},
		},
		{
			Version:     33,
			Name:        "podcast-episode-sync-cursor",
			Description: "Separate the episode sync cursor from the metadata check time so OPML imports never advance episode progress (#398/#399).",
			Apply:       applyPodcastEpisodeSyncCursorMigration,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeAddColumn, Table: "podcasts", Object: "last_episode_sync_at"},
			}},
		},
		{
			Version:     34,
			Name:        "import-task-state",
			Description: "Persist recoverable OPML import task metadata and per-entry results (#398/#403).",
			Apply: func(db *gorm.DB) error {
				if err := db.AutoMigrate(&importTaskSchemaV34{}); err != nil {
					return fmt.Errorf("create import_tasks: %w", err)
				}
				return nil
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: models.ImportTask{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.ImportTask{}.TableName(), Object: "idx_import_tasks_deleted_at"},
			}},
		},
		{
			Version:     35,
			Name:        "import-task-retry-parent",
			Description: "Persist the retry parent link of OPML import tasks so refreshed sessions can recover the same batch of newly created podcasts (#417/#418).",
			Apply:       applyImportTaskRetryParentMigration,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeAddColumn, Table: models.ImportTask{}.TableName(), Object: "parent_task_id"},
				{Operation: SchemaChangeCreateIndex, Table: models.ImportTask{}.TableName(), Object: "idx_import_tasks_parent_task_id"},
			}},
		},
		{
			Version:     36,
			Name:        "podcast-history-sync-task",
			Description: "Persist per-podcast recoverable history sync tasks so entering an enabled workflow coverage enqueues a bounded, resumable full-range episode sync (#462).",
			Apply:       applyPodcastHistorySyncTaskMigration,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: models.PodcastHistorySyncTask{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.PodcastHistorySyncTask{}.TableName(), Object: "idx_podcast_history_sync_tasks_deleted_at"},
				{Operation: SchemaChangeCreateIndex, Table: models.PodcastHistorySyncTask{}.TableName(), Object: "idx_history_sync_tasks_podcast"},
				{Operation: SchemaChangeCreateIndex, Table: models.PodcastHistorySyncTask{}.TableName(), Object: "idx_history_sync_tasks_one_active_per_podcast"},
				{Operation: SchemaChangeCreateIndex, Table: models.PodcastHistorySyncTask{}.TableName(), Object: "idx_history_sync_tasks_retry"},
			}},
		},
		{
			Version:     37,
			Name:        "podcast-feed-review",
			Description: "Persist restart-safe fallback discovery and source review.",
			Apply: func(db *gorm.DB) error {
				// 固定第 37 版结构，避免新模型提前创建后续迁移声明的列。
				return db.Exec(`CREATE TABLE IF NOT EXISTS podcast_feed_reviews (
 podcast_id integer PRIMARY KEY, check_after datetime, catalog_revision text, outcome text,
 alternative_key text, alternative_cycle integer, alternative_failures integer, last_alternative_success datetime,
 primary_cycle integer, primary_denials integer, primary_probe_after datetime,
 recovery_from datetime, recovery_until datetime, recovery_next datetime, recovery_covered_from datetime, recovery_outcome text)`).Error
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: models.PodcastFeedReview{}.TableName()},
			}},
		},
		{
			Version:     38,
			Name:        "discovery-recent-episode-order",
			Description: "Index the normalized recent-update order for eligible episodes.",
			Apply: func(db *gorm.DB) error {
				return db.Exec(models.EpisodeDiscoveryRecentLegacyIndexSQL).Error
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateIndex, Table: "episodes", Object: models.EpisodeDiscoveryRecentLegacyIndexName},
			}},
		},
		{
			Version: 39, Name: "processing-run-events",
			Description: "Record durable transcript step transitions and their occurrence times.",
			Apply:       applyProcessingRunEvents,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: "processing_run_events"},
				{Operation: SchemaChangeCreateIndex, Table: "processing_run_events", Object: "idx_processing_events_run"},
				{Operation: SchemaChangeCreateTrigger, Table: "episode_processing_runs", Object: "record_processing_run_created"},
				{Operation: SchemaChangeCreateTrigger, Table: "episode_processing_runs", Object: "record_processing_run_transition"},
			}},
		},
		{
			Version:     40,
			Name:        "discovery-recent-integer-index",
			Description: "Use a stored UTC millisecond key for the discovery order across SQLite versions.",
			Apply:       applyDiscoveryRecentIntegerIndex,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeAddColumn, Table: "episodes", Object: "discovery_recent_ms"},
				{Operation: SchemaChangeDropIndex, Table: "episodes", Object: models.EpisodeDiscoveryRecentLegacyIndexName},
				{Operation: SchemaChangeCreateIndex, Table: "episodes", Object: models.EpisodeDiscoveryRecentIndexName},
				{Operation: SchemaChangeCreateTrigger, Table: "episodes", Object: discoveryRecentInsertTrigger},
				{Operation: SchemaChangeCreateTrigger, Table: "episodes", Object: discoveryRecentUpdateTrigger},
			}},
		},
		{
			Version:     41,
			Name:        "active-episode-links",
			Description: "Index links of active episodes for collection adoption lookup (#533).",
			Apply: func(db *gorm.DB) error {
				return db.Exec("CREATE INDEX IF NOT EXISTS `" + models.EpisodeActiveLinkIndexName + "` ON `episodes`(`link`) WHERE deleted_at IS NULL").Error
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateIndex, Table: "episodes", Object: models.EpisodeActiveLinkIndexName},
			}},
		},
		{
			Version:     42,
			Name:        "openai-usage-ledger",
			Description: "Keep grant periods, reservations and reconciliation separate from subscription usage (#634).",
			Apply:       applyAIUsageLedger,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: "ai_grants"},
				{Operation: SchemaChangeCreateTable, Table: "ai_grant_snapshots"},
				{Operation: SchemaChangeCreateTable, Table: "ai_attempts"},
				{Operation: SchemaChangeCreateTable, Table: "ai_adjustments"},
				{Operation: SchemaChangeCreateTable, Table: "ai_routes"},
				{Operation: SchemaChangeCreateTable, Table: "ai_pauses"},
			}},
		},
		{
			Version:     44,
			Name:        "audio-asset-recovery-hints",
			Description: "Respect server wait hints and record decode-failure history on managed audio (#669).",
			Apply: func(db *gorm.DB) error {
				// 音频下载 429/503 的 Retry-After 提示（秒）；0 表示无提示，
				// 退避仍走既定 2s/8s。测试夹具经 AutoMigrate 可能已建列，
				// 沿用 HasColumn 守卫保证重放安全（与 job_executions 同法）。
				if !db.Migrator().HasColumn(&models.EpisodeAudioAsset{}, "RetryAfterSeconds") {
					if err := db.Exec(`ALTER TABLE episode_audio_assets ADD COLUMN retry_after_seconds integer NOT NULL DEFAULT 0`).Error; err != nil {
						return err
					}
				}
				// 解码失败历史标记：Claim 会清 error_code，该列独立承载
				// 「这份内容曾解码失败」事实，供同内容停止判定（不清除）。
				if !db.Migrator().HasColumn(&models.EpisodeAudioAsset{}, "DecodeFailedAt") {
					if err := db.Exec(`ALTER TABLE episode_audio_assets ADD COLUMN decode_failed_at datetime`).Error; err != nil {
						return err
					}
				}
				// 时长可疑历史标记（#670）：两次均可疑即终止，复核流程依赖。
				if !db.Migrator().HasColumn(&models.EpisodeAudioAsset{}, "DurationFlaggedAt") {
					if err := db.Exec(`ALTER TABLE episode_audio_assets ADD COLUMN duration_flagged_at datetime`).Error; err != nil {
						return err
					}
				}
				return nil
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeAddColumn, Table: "episode_audio_assets", Object: "retry_after_seconds"},
				{Operation: SchemaChangeAddColumn, Table: "episode_audio_assets", Object: "decode_failed_at"},
				{Operation: SchemaChangeAddColumn, Table: "episode_audio_assets", Object: "duration_flagged_at"},
			}},
		},
		{
			Version:     43,
			Name:        "sync-batch-tasks",
			Description: "Persistent subscription-sync batch tasks for resumable/cancellable background sync (#603).",
			Apply: func(db *gorm.DB) error {
				// 新表无历史数据：旧库升级不回填（#603 AC2）。
				// 显式 DDL 保证迁移重放与契约完全匹配（#605 T9）。
				if err := db.Exec(`CREATE TABLE IF NOT EXISTS "sync_batch_tasks" (
	"id" integer PRIMARY KEY AUTOINCREMENT,
	"kind" text,
	"status" text,
	"trigger" text,
	"total_podcasts" integer,
	"success_podcasts" integer,
	"failed_podcasts" integer,
	"skipped_podcasts" integer,
	"no_update_podcasts" integer,
	"pending_podcasts" integer,
	"created_episodes" integer,
	"updated_episodes" integer,
	"unchanged_episodes" integer,
	"conflict_episodes" integer,
	"skipped_episodes" integer,
	"episode_errors" integer,
	"podcast_progress" text,
	"instance_id" text,
	"cancel_requested" numeric,
	"business_status" text,
	"error_message" text,
	"created_at" datetime,
	"updated_at" datetime,
	"started_at" datetime,
	"finished_at" datetime
)`).Error; err != nil {
					return err
				}
				if err := db.Exec(`CREATE INDEX IF NOT EXISTS "idx_sync_batch_kind_status" ON "sync_batch_tasks"("kind","status")`).Error; err != nil {
					return err
				}
				return db.Exec(`CREATE INDEX IF NOT EXISTS "idx_sync_batch_tasks_instance_id" ON "sync_batch_tasks"("instance_id")`).Error
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: "sync_batch_tasks"},
				{Operation: SchemaChangeCreateIndex, Table: "sync_batch_tasks", Object: "idx_sync_batch_kind_status"},
				{Operation: SchemaChangeCreateIndex, Table: "sync_batch_tasks", Object: "idx_sync_batch_tasks_instance_id"},
			}},
		},
		{
			Version:     45,
			Name:        "workflow-report-episode-inclusions",
			Description: "Persist per-workflow official episode inclusions for cross-cycle report dedup, record report selection time and summary recovery facts, and reconcile existing official reports before late-arrival selection goes live (#756).",
			Apply:       applyReportEpisodeInclusionMigration,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: models.ReportEpisodeInclusion{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.ReportEpisodeInclusion{}.TableName(), Object: "idx_report_episode_inclusions_workflow_episode"},
				{Operation: SchemaChangeCreateIndex, Table: models.ReportEpisodeInclusion{}.TableName(), Object: "idx_report_episode_inclusions_report_id"},
				{Operation: SchemaChangeCreateIndex, Table: models.ReportEpisodeInclusion{}.TableName(), Object: "idx_report_episode_inclusions_job_id"},
				{Operation: SchemaChangeCreateIndex, Table: models.ReportEpisodeInclusion{}.TableName(), Object: "idx_report_episode_inclusions_deleted_at"},
				{Operation: SchemaChangeAddColumn, Table: "reports", Object: "selected_at"},
				{Operation: SchemaChangeAddColumn, Table: "reports", Object: "llm_error_kind"},
				{Operation: SchemaChangeAddColumn, Table: "reports", Object: "llm_summary_total"},
				{Operation: SchemaChangeAddColumn, Table: "reports", Object: "llm_summary_covered"},
				{Operation: SchemaChangeAddColumn, Table: "reports", Object: "llm_coverage_limited"},
				{Operation: SchemaChangeAddColumn, Table: "reports", Object: "llm_attempts"},
				{Operation: SchemaChangeAddColumn, Table: "reports", Object: "llm_attempt_started_at"},
				{Operation: SchemaChangeAddColumn, Table: "reports", Object: "llm_attempt_instance"},
			}, DataChanges: []DataChangeRule{{
				Operation: DataChangeInsert,
				Table:     models.ReportEpisodeInclusion{}.TableName(),
				Columns:   []string{"trigger_kind"},
				MaxRows:   100_000,
				Condition: DataChangeCondition{
					Type: DataConditionAllowedValues, Values: []string{"cron", "cron-catchup", "compensation"},
				},
			}}},
		},
		{
			Version:     46,
			Name:        "workflow-patrol-findings",
			Description: "Persist merged daily patrol findings per workflow/cycle/kind/object with auto-archive state (#756 §04).",
			Apply:       applyWorkflowPatrolFindingsMigration,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: models.WorkflowPatrolFinding{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.WorkflowPatrolFinding{}.TableName(), Object: "idx_patrol_finding_identity"},
				{Operation: SchemaChangeCreateIndex, Table: models.WorkflowPatrolFinding{}.TableName(), Object: "idx_workflow_patrol_findings_status"},
			}},
		},
		{Version: 47, Name: "workflow-recovery-state", Description: "Persist scheduled slots, history provenance and bounded recovery observations (#756).",
			Apply: func(db *gorm.DB) error {
				if db.Migrator().HasTable(&models.Workflow{}) {
					if err := addColumnIfMissing(db, &models.Workflow{}, "schedule_since", "DATETIME"); err != nil {
						return err
					}
				}
				if db.Migrator().HasTable(&models.Job{}) {
					if err := addColumnIfMissing(db, &models.Job{}, "planned_at", "DATETIME"); err != nil {
						return err
					}
				}
				if db.Migrator().HasTable(&models.Episode{}) {
					if err := addColumnIfMissing(db, &models.Episode{}, "history_import", "INTEGER NOT NULL DEFAULT 0"); err != nil {
						return err
					}
				}
				if err := addColumnIfMissing(db, &models.PodcastFeedReview{}, "recovery_attempts", "INTEGER NOT NULL DEFAULT 0"); err != nil {
					return err
				}
				if err := addColumnIfMissing(db, &models.PodcastFeedReview{}, "public_success_at", "DATETIME"); err != nil {
					return err
				}
				if db.Migrator().HasTable(&models.Report{}) {
					if err := addColumnIfMissing(db, &models.Report{}, "llm_attempt_tokens", "INTEGER NOT NULL DEFAULT 0"); err != nil {
						return err
					}
				}
				return nil
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeAddColumn, Table: "workflows", Object: "schedule_since"},
				{Operation: SchemaChangeAddColumn, Table: "jobs", Object: "planned_at"},
				{Operation: SchemaChangeAddColumn, Table: "episodes", Object: "history_import"},
				{Operation: SchemaChangeAddColumn, Table: "podcast_feed_reviews", Object: "recovery_attempts"},
				{Operation: SchemaChangeAddColumn, Table: "podcast_feed_reviews", Object: "public_success_at"},
				{Operation: SchemaChangeAddColumn, Table: "reports", Object: "llm_attempt_tokens"},
			}}},
		{
			Version:     48,
			Name:        "expert-library-foundation",
			Description: "Create expert profiles, aliases, per-episode appearance links and the expert change journal for the expert library entry (#766 #768).",
			Apply:       applyExpertLibraryMigration,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: models.Expert{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.Expert{}.TableName(), Object: "idx_experts_deleted_at"},
				{Operation: SchemaChangeCreateIndex, Table: models.Expert{}.TableName(), Object: "idx_experts_status"},
				{Operation: SchemaChangeCreateTable, Table: models.ExpertAlias{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertAlias{}.TableName(), Object: "uniq_expert_aliases_expert_alias"},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertAlias{}.TableName(), Object: "idx_expert_aliases_alias"},
				{Operation: SchemaChangeCreateTable, Table: models.ExpertAppearance{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertAppearance{}.TableName(), Object: "uniq_expert_appearances_pair"},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertAppearance{}.TableName(), Object: "idx_expert_appearances_expert"},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertAppearance{}.TableName(), Object: "idx_expert_appearances_episode"},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertAppearance{}.TableName(), Object: "idx_expert_appearances_episode_person"},
				{Operation: SchemaChangeCreateTable, Table: models.ExpertOperation{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertOperation{}.TableName(), Object: "idx_expert_operations_expert"},
			}}},
		{
			Version:     49,
			Name:        "expert-statements-timeline",
			Description: "Persist per-episode expert statements with verbatim quotes, career events, and the resumable extraction ledger for incremental recompute (#766 #769).",
			Apply:       applyExpertStatementsMigration,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: models.ExpertStatement{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertStatement{}.TableName(), Object: "idx_expert_statements_expert"},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertStatement{}.TableName(), Object: "idx_expert_statements_episode"},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertStatement{}.TableName(), Object: "idx_expert_statements_status"},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertStatement{}.TableName(), Object: "idx_expert_statements_expert_episode_version"},
				{Operation: SchemaChangeCreateTable, Table: models.ExpertCareerEvent{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertCareerEvent{}.TableName(), Object: "idx_expert_career_expert"},
				{Operation: SchemaChangeCreateTable, Table: models.ExpertExtraction{}.TableName()},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertExtraction{}.TableName(), Object: "uniq_expert_extraction"},
			}}},
		{
			Version:     50,
			Name:        "expert-tracking-research-workspaces",
			Description: "Track episode decisions and public evidence separately from private expert conversations (#766).",
			Apply:       applyExpertWorkspaceMigration,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeAddColumn, Table: "expert_career_events", Object: "person_id"},
				{Operation: SchemaChangeAddColumn, Table: "expert_career_events", Object: "source_version"},
				{Operation: SchemaChangeAddColumn, Table: "expert_career_events", Object: "fragment_order"},
				{Operation: SchemaChangeCreateTable, Table: models.ExpertTracking{}.TableName()},
				{Operation: SchemaChangeCreateTable, Table: models.ExpertPublicSource{}.TableName()},
				{Operation: SchemaChangeCreateTable, Table: models.ExpertPublicCheck{}.TableName()},
				{Operation: SchemaChangeCreateTable, Table: models.ExpertChatWorkspace{}.TableName()},

				{Operation: SchemaChangeCreateIndex, Table: models.ExpertTracking{}.TableName(), Object: "uniq_expert_tracking_episode"},
				{Operation: SchemaChangeCreateIndex, Table: models.ExpertTracking{}.TableName(), Object: "idx_expert_tracking_episode"},
			}}},
		{
			Version:     51,
			Name:        "feed-admission-timing",
			Description: "Distinguish local admission delays and actual fetch time (#786).",
			Apply: func(db *gorm.DB) error {
				for _, col := range []string{"queue_ms", "spacing_ms", "request_ms", "retry_wait_ms", "connect_ms", "first_byte_ms"} {
					if err := addColumnIfMissing(db, &models.JobFeedAttempt{}, col, "INTEGER"); err != nil {
						return err
					}
				}
				return nil
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeAddColumn, Table: "job_feed_attempts", Object: "connect_ms"},
				{Operation: SchemaChangeAddColumn, Table: "job_feed_attempts", Object: "first_byte_ms"},
				{Operation: SchemaChangeAddColumn, Table: "job_feed_attempts", Object: "queue_ms"},
				{Operation: SchemaChangeAddColumn, Table: "job_feed_attempts", Object: "spacing_ms"},
				{Operation: SchemaChangeAddColumn, Table: "job_feed_attempts", Object: "request_ms"},
				{Operation: SchemaChangeAddColumn, Table: "job_feed_attempts", Object: "retry_wait_ms"},
			}}},
		{
			Version:     52,
			Name:        "workflow-feed-gaps",
			Description: "Track successful coverage and outstanding episodes per workflow job and podcast (#788).",
			Apply:       func(db *gorm.DB) error { return db.AutoMigrate(&feedGapV52{}) },
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateTable, Table: "feed_gaps"},
				{Operation: SchemaChangeCreateIndex, Table: "feed_gaps", Object: "idx_feed_gaps_due"},
			}}},
		{
			Version: 53, Name: "workflow-job-timing",
			Description: "Persist elapsed report and feed stages (#790).",
			Apply: func(db *gorm.DB) error {
				if !db.Migrator().HasTable(&models.Job{}) {
					return nil
				}
				return addColumnIfMissing(db, &models.Job{}, "timing", "TEXT")
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{{Operation: SchemaChangeAddColumn, Table: "jobs", Object: "timing"}}}},
		{
			Version: 54, Name: "grant-budget-percent",
			Description: "Bind API spending to a configurable share of the initial grant.",
			Apply: func(db *gorm.DB) error {
				if !db.Migrator().HasTable("ai_grants") {
					return nil
				}
				if err := db.Exec("ALTER TABLE ai_grants ADD COLUMN budget_percent INTEGER NOT NULL DEFAULT 99 CHECK(budget_percent BETWEEN 0 AND 100)").Error; err != nil {
					return err
				}
				// An existing approval covered the old trial limits. Require fresh consent.
				return db.Exec("UPDATE ai_grants SET ceiling=remaining*99/100, trial_key='' WHERE verified=0").Error
			},
			Contract: MigrationContract{
				SchemaChanges: []SchemaChangeRule{{Operation: SchemaChangeAddColumn, Table: "ai_grants", Object: "budget_percent"}},
				DataChanges: []DataChangeRule{{Operation: DataChangeNormalize, Table: "ai_grants", Columns: []string{"ceiling", "trial_key"}, MaxRows: 100000,
					Condition: DataChangeCondition{Type: DataConditionAny}}},
			}},
		{
			Version: 55, Name: "feed-gap-selection",
			Description: "Keep original episode filters for scheduled gap reconciliation (#812, #816).",
			Apply: func(db *gorm.DB) error {
				if !db.Migrator().HasTable(&models.FeedGap{}) {
					return nil
				}
				return addColumnIfMissing(db, &models.FeedGap{}, "selection", "TEXT")
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{{Operation: SchemaChangeAddColumn, Table: "feed_gaps", Object: "selection"}}},
		},
		{
			Version: 56, Name: "episode-source-changes",
			Description: "Separate source observations from discovery order and record field changes (#915).",
			Apply:       applyEpisodeChanges,
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeAddColumn, Table: "episodes", Object: "discovery_basis"},
				{Operation: SchemaChangeAddColumn, Table: "episodes", Object: "source_observed_ns"},
				{Operation: SchemaChangeDropTrigger, Table: "episodes", Object: discoveryRecentUpdateTrigger},
				{Operation: SchemaChangeCreateTable, Table: "episode_changes"},
				{Operation: SchemaChangeCreateIndex, Table: "episode_changes", Object: "idx_episode_changes_episode_id"},
				{Operation: SchemaChangeCreateIndex, Table: "episode_changes", Object: "idx_episode_changes_batch"},
				{Operation: SchemaChangeCreateIndex, Table: "episode_changes", Object: "idx_episode_changes_changed_ms"},
			}},
		},
		{
			Version: 57, Name: "job-selection",
			Description: "Freeze scheduled episode selection and per-show lower bounds before fetching (#925).",
			Apply: func(db *gorm.DB) error {
				if !db.Migrator().HasTable(&models.Job{}) {
					return nil
				}
				return addColumnIfMissing(db, &models.Job{}, "selection", "TEXT")
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{{Operation: SchemaChangeAddColumn, Table: "jobs", Object: "selection"}}},
		},
		{
			Version: 58, Name: "report-revisions",
			Description: "Seal official reports and retain each pre-repair publication for rollback (#927).",
			Apply:       func(db *gorm.DB) error { return db.AutoMigrate(&models.ReportRevision{}) },
			Contract:    MigrationContract{SchemaChanges: []SchemaChangeRule{{Operation: SchemaChangeCreateTable, Table: "report_revisions"}}},
		},
		{
			Version: 59, Name: "expert-seed-checks",
			Description: "Record outstanding identity checks before an expert exists (#936).",
			Apply:       func(db *gorm.DB) error { return db.AutoMigrate(&models.ExpertSeedCheck{}) },
			Contract:    MigrationContract{SchemaChanges: []SchemaChangeRule{{Operation: SchemaChangeCreateTable, Table: "expert_seed_checks"}}},
		},
		{
			Version: 60, Name: "episodes-published-order-index",
			Description: "Index active episodes by published date and id descending for expert discovery pagination (#971).",
			Apply: func(db *gorm.DB) error {
				return db.Exec(models.EpisodePublishedOrderIndexSQL).Error
			},
			Contract: MigrationContract{SchemaChanges: []SchemaChangeRule{
				{Operation: SchemaChangeCreateIndex, Table: "episodes", Object: models.EpisodePublishedOrderIndexName},
			}},
		},
	}
}

// Keep v52 independent of later FeedGap fields. Upgrades from older
// releases must add selection through the same v55 contract as v54.
type feedGapV52 struct {
	JobID            uint `gorm:"primaryKey;autoIncrement:false"`
	PodcastID        uint `gorm:"primaryKey;autoIncrement:false"`
	WorkflowID       uint `gorm:"not null"`
	ReportID         uint
	From, Until      time.Time
	Identity         string
	State            string
	Evidence         string
	ScheduledAt      time.Time
	DueAt            *time.Time `gorm:"index:idx_feed_gaps_due"`
	Attempts         int
	LeaseUntil       *time.Time
	RecoveredAt      *time.Time
	CheckedAt        *time.Time
	IncludedReportID uint
	Pending          int
}

func (feedGapV52) TableName() string { return "feed_gaps" }

var baselineRequiredTables = []string{
	"tags",
	"workflows",
	"sync_configs",
	"podcasts",
	"episodes",
	"jobs",
	"job_executions",
	"reports",
	"podcasts_tags",
	"episodes_tags",
}

var requiredTables = append(append([]string(nil), baselineRequiredTables...), feed.FeedSnapshotsTableName, "podcast_alternative_feeds", "job_feed_attempts", feed.FeedUserAgentGatesTableName, feed.FeedUserAgentGateAuditsTableName, feed.FeedUserAgentGateRecoveryFeedsTableName, "episode_triage_decisions", "consumption_queue_orders", "episode_completions", "episode_processing_runs", "processing_checkpoints", "episode_artifact_sets", "knowledge_deliveries", "episode_audio_assets", "processing_schedule_runs", "processing_schedule_items", models.EpisodeArtifactAudioRecovery{}.TableName(), models.Person{}.TableName(), models.PersonAlias{}.TableName(), models.EpisodeAppearance{}.TableName(), models.SpeechAttribution{}.TableName(), models.PersonUserConfirmation{}.TableName(), models.ContentSearchFragment{}.TableName(), models.ContentSearchCoverage{}.TableName(), models.PersonPreparation{}.TableName(), models.PersonAppearanceOverride{}.TableName(), models.PersonDraft{}.TableName(), models.EpisodeCollection{}.TableName(), models.EpisodeCollectionItem{}.TableName(), models.EpisodeExternalRef{}.TableName(), models.EpisodeCollectionAdoption{}.TableName(), models.PodcastHistorySyncTask{}.TableName(), models.ReportEpisodeInclusion{}.TableName(), models.WorkflowPatrolFinding{}.TableName(), models.Expert{}.TableName(), models.ExpertAlias{}.TableName(), models.ExpertAppearance{}.TableName(), models.ExpertOperation{}.TableName(), models.ExpertStatement{}.TableName(), models.ExpertCareerEvent{}.TableName(), models.ExpertExtraction{}.TableName(), models.ExpertTracking{}.TableName(), models.ExpertPublicSource{}.TableName(), models.ExpertPublicCheck{}.TableName(), models.ExpertChatWorkspace{}.TableName(), models.ExpertSeedCheck{}.TableName())

func InspectSchema(db *gorm.DB) (SchemaStatus, error) {
	if db == nil {
		return SchemaStatus{}, fmt.Errorf("%w: database is nil", ErrSchemaNotReady)
	}

	status := SchemaStatus{
		MigrationTablePresent: db.Migrator().HasTable(&SchemaMigration{}),
	}
	if status.MigrationTablePresent {
		if err := db.Model(&SchemaMigration{}).Select("COALESCE(MAX(version), 0)").Scan(&status.CurrentVersion).Error; err != nil {
			return SchemaStatus{}, fmt.Errorf("read schema version: %w", err)
		}
	}
	for _, table := range requiredTables {
		if !db.Migrator().HasTable(table) {
			status.RequiredTablesMissing = append(status.RequiredTablesMissing, table)
		}
	}
	for _, migration := range migrationRegistry() {
		if migration.Version > status.CurrentVersion {
			status.Pending = append(status.Pending, migration)
		}
	}
	sort.Slice(status.Pending, func(i, j int) bool { return status.Pending[i].Version < status.Pending[j].Version })
	return status, nil
}

// RequireSchemaReady is called by the normal API startup path. It is read-only
// and fails closed when an explicit migration has not been applied.
func RequireSchemaReady(db *gorm.DB) error {
	status, err := InspectSchema(db)
	if err != nil {
		return err
	}
	if !status.MigrationTablePresent {
		return fmt.Errorf("%w: schema_migrations is missing; run scripts/migrate-db.sh --dry-run then --apply", ErrSchemaNotReady)
	}
	if len(status.RequiredTablesMissing) > 0 {
		return fmt.Errorf("%w: missing required tables: %v", ErrSchemaNotReady, status.RequiredTablesMissing)
	}
	if status.CurrentVersion != CurrentSchemaVersion || len(status.Pending) > 0 {
		return fmt.Errorf("%w: current=%d expected=%d pending=%v", ErrSchemaNotReady, status.CurrentVersion, CurrentSchemaVersion, migrationNames(status.Pending))
	}
	if err := VerifySQLiteSettings(db); err != nil {
		return fmt.Errorf("%w: %v", ErrSchemaNotReady, err)
	}
	return nil
}

func migrationNames(migrations []Migration) []string {
	names := make([]string, 0, len(migrations))
	for _, migration := range migrations {
		names = append(names, fmt.Sprintf("%d:%s", migration.Version, migration.Name))
	}
	return names
}

// ApplyMigrations is the low-level registry executor used by isolated test and
// bootstrap paths. The production command must use
// ApplyProductionMigrationReport, which requires a bound preflight plan and
// adds the business-data safety contract around this transaction.
func ApplyMigrations(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database is nil")
	}
	return applyMigrationSet(db, migrationRegistry())
}

func applyMigrationSet(db *gorm.DB, migrations []Migration) error {
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].Version < migrations[j].Version })
	apply := func(rawTx *gorm.DB) error {
		tx := rawTx.Session(&gorm.Session{NewDB: true})
		if err := tx.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
            version INTEGER PRIMARY KEY,
            name TEXT NOT NULL,
            applied_at DATETIME NOT NULL
        )`).Error; err != nil {
			return fmt.Errorf("create schema_migrations: %w", err)
		}

		current, err := currentSchemaVersion(tx)
		if err != nil {
			return err
		}
		for _, migration := range migrations {
			if migration.Version <= current {
				continue
			}
			logger.Infof("🔄 Applying database migration %d: %s", migration.Version, migration.Name)
			if err := migration.Apply(tx); err != nil {
				return fmt.Errorf("migration %d (%s) failed: %w", migration.Version, migration.Name, err)
			}
			if err := tx.Create(&SchemaMigration{
				Version:   migration.Version,
				Name:      migration.Name,
				AppliedAt: time.Now().UTC(),
			}).Error; err != nil {
				return fmt.Errorf("record migration %d (%s): %w", migration.Version, migration.Name, err)
			}
			current = migration.Version
		}
		return nil
	}

	needsForeignKeysDisabled, err := migrationSetNeedsForeignKeysDisabled(db, migrations)
	if err != nil {
		return err
	}
	if !needsForeignKeysDisabled {
		return db.Transaction(apply)
	}

	// SQLite cannot toggle foreign_keys inside an active transaction. Pin one
	// connection, disable enforcement before BEGIN, and restore it after the
	// atomic migration transaction. This is required by migrations that rebuild
	// a referenced table; otherwise DROP TABLE would cascade into child rows.
	return db.Connection(func(conn *gorm.DB) error {
		var foreignKeys int
		if err := conn.Raw("PRAGMA foreign_keys").Row().Scan(&foreignKeys); err != nil {
			return fmt.Errorf("read sqlite foreign_keys pragma: %w", err)
		}
		if foreignKeys != 0 && foreignKeys != 1 {
			return fmt.Errorf("sqlite foreign_keys pragma is %d, want 0 or 1 before migration", foreignKeys)
		}
		if foreignKeys == 1 {
			if err := conn.Exec("PRAGMA foreign_keys = OFF").Error; err != nil {
				return fmt.Errorf("disable sqlite foreign_keys for migration: %w", err)
			}
		}
		migrationErr := conn.Transaction(apply)
		var restoreErr error
		if foreignKeys == 1 {
			restoreErr = conn.Exec("PRAGMA foreign_keys = ON").Error
		}
		if migrationErr != nil {
			return migrationErr
		}
		if restoreErr != nil {
			return fmt.Errorf("restore sqlite foreign_keys after migration: %w", restoreErr)
		}
		return nil
	})
}

func migrationSetNeedsForeignKeysDisabled(db *gorm.DB, migrations []Migration) (bool, error) {
	needs := false
	for _, migration := range migrations {
		if migration.RequiresForeignKeysDisabled {
			needs = true
			break
		}
	}
	if !needs || !db.Migrator().HasTable(&SchemaMigration{}) {
		return needs, nil
	}
	current, err := currentSchemaVersion(db)
	if err != nil {
		return false, err
	}
	for _, migration := range migrations {
		if migration.RequiresForeignKeysDisabled && migration.Version > current {
			return true, nil
		}
	}
	return false, nil
}

func currentSchemaVersion(db *gorm.DB) (int, error) {
	var current int
	if err := db.Session(&gorm.Session{NewDB: true}).Model(&SchemaMigration{}).
		Select("COALESCE(MAX(version), 0)").Scan(&current).Error; err != nil {
		return 0, fmt.Errorf("read current schema version: %w", err)
	}
	return current, nil
}

func applyBaselineMigration(db *gorm.DB) error {
	if len(requiredTablesMissingFrom(db, baselineRequiredTables)) == len(baselineRequiredTables) {
		if err := autoMigrateModels(db); err != nil {
			return err
		}
	}
	missing := requiredTablesMissingFrom(db, baselineRequiredTables)
	if len(missing) > 0 {
		return fmt.Errorf("existing schema is incomplete; missing tables: %v", missing)
	}
	return CreateIndexes(db)
}

func applyFeedAccessObservabilityMigration(db *gorm.DB) error {
	columns := []struct {
		name string
		ddl  string
	}{
		{name: "feed_http_status", ddl: "INTEGER"},
		{name: "feed_error_category", ddl: "TEXT NOT NULL DEFAULT 'not_observed'"},
		{name: "feed_target_domain", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "feed_response_time_ms", ddl: "INTEGER NOT NULL DEFAULT 0"},
		{name: "feed_retry_after", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "feed_etag", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "feed_last_modified", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "feed_cache_control", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "feed_expires", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "feed_age", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "feed_response_bytes", ddl: "INTEGER NOT NULL DEFAULT 0"},
		{name: "feed_source_type", ddl: "TEXT NOT NULL DEFAULT 'unknown'"},
		{name: "feed_cache_status", ddl: "TEXT NOT NULL DEFAULT 'not_used'"},
		{name: "feed_freshness", ddl: "TEXT NOT NULL DEFAULT 'unknown'"},
		{name: "feed_egress_id", ddl: "TEXT NOT NULL DEFAULT 'unknown'"},
	}
	for _, column := range columns {
		if db.Migrator().HasColumn(&models.JobExecution{}, column.name) {
			continue
		}
		if err := db.Exec("ALTER TABLE job_executions ADD COLUMN " + column.name + " " + column.ddl).Error; err != nil {
			return fmt.Errorf("add job_executions.%s: %w", column.name, err)
		}
	}
	return nil
}

func applyFeedSnapshotRetrievedAtMigration(db *gorm.DB) error {
	if db.Migrator().HasColumn(&models.JobExecution{}, "feed_snapshot_retrieved_at") {
		return nil
	}
	if err := db.Exec("ALTER TABLE job_executions ADD COLUMN feed_snapshot_retrieved_at DATETIME").Error; err != nil {
		return fmt.Errorf("add job_executions.feed_snapshot_retrieved_at: %w", err)
	}
	return nil
}

func applyFeedCircuitStateMigration(db *gorm.DB) error {
	if db.Migrator().HasColumn(&models.JobExecution{}, "feed_circuit_state") {
		return nil
	}
	if err := db.Exec("ALTER TABLE job_executions ADD COLUMN feed_circuit_state TEXT NOT NULL DEFAULT 'not_used'").Error; err != nil {
		return fmt.Errorf("add job_executions.feed_circuit_state: %w", err)
	}
	return nil
}

func applyFeedSourceVerificationMigration(db *gorm.DB) error {
	columns := []struct {
		name string
		ddl  string
	}{
		{name: "feed_source_url", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "feed_identity_verification", ddl: "TEXT NOT NULL DEFAULT 'not_checked'"},
	}
	for _, column := range columns {
		if db.Migrator().HasColumn(&models.JobExecution{}, column.name) {
			continue
		}
		if err := db.Exec("ALTER TABLE job_executions ADD COLUMN " + column.name + " " + column.ddl).Error; err != nil {
			return fmt.Errorf("add job_executions.%s: %w", column.name, err)
		}
	}
	return nil
}

func applySchedulerRunHistoryMigration(db *gorm.DB) error {
	if err := db.AutoMigrate(&models.SchedulerRun{}); err != nil {
		return fmt.Errorf("create scheduler_runs: %w", err)
	}
	return nil
}

// applyFeedSnapshotsMigration creates the durable last-good snapshot table.
// The DDL lives in the feed package so the store and the migration cannot drift.
// It is idempotent: a pre-existing table is left untouched.
func applyFeedSnapshotsMigration(db *gorm.DB) error {
	if db.Migrator().HasTable(feed.FeedSnapshotsTableName) {
		return nil
	}
	if err := db.Exec(feed.FeedSnapshotsCreateTableSQL).Error; err != nil {
		return fmt.Errorf("create %s table: %w", feed.FeedSnapshotsTableName, err)
	}
	if err := db.Exec(feed.FeedSnapshotsCreateIndexSQL).Error; err != nil {
		return fmt.Errorf("create %s eviction index: %w", feed.FeedSnapshotsTableName, err)
	}
	return nil
}

// applyPodcastAlternativeFeedsMigration creates the alternative-Feed verification
// cache used by #37. AutoMigrate is sufficient: the table holds only bounded
// metadata (URLs, identity keys, verification labels) — never Feed bodies.
func applyPodcastAlternativeFeedsMigration(db *gorm.DB) error {
	if err := db.AutoMigrate(&models.PodcastAlternativeFeed{}); err != nil {
		return fmt.Errorf("create podcast_alternative_feeds: %w", err)
	}
	return nil
}

func applyJobFeedAttemptsMigration(db *gorm.DB) error {
	if err := db.AutoMigrate(&models.JobFeedAttempt{}); err != nil {
		return fmt.Errorf("create job_feed_attempts: %w", err)
	}
	return nil
}

func applyJobCompensationLinksMigration(db *gorm.DB) error {
	if !db.Migrator().HasTable(&models.Job{}) {
		// Incomplete fixtures (e.g. partial upgrade tests without jobs) skip
		// column adds; a full baseline always creates jobs first.
		return nil
	}
	columns := []struct {
		name string
		ddl  string
	}{
		{name: "compensation_of_job_id", ddl: "INTEGER"},
		{name: "compensated_by_job_id", ddl: "INTEGER"},
	}
	for _, column := range columns {
		if db.Migrator().HasColumn(&models.Job{}, column.name) {
			continue
		}
		if err := db.Exec("ALTER TABLE jobs ADD COLUMN " + column.name + " " + column.ddl).Error; err != nil {
			return fmt.Errorf("add jobs.%s: %w", column.name, err)
		}
	}
	return nil
}

func applyJobExecutionFailurePhaseMigration(db *gorm.DB) error {
	if !db.Migrator().HasTable(&models.JobExecution{}) {
		return nil
	}
	if db.Migrator().HasColumn(&models.JobExecution{}, "feed_failure_phase") {
		return nil
	}
	if err := db.Exec("ALTER TABLE job_executions ADD COLUMN feed_failure_phase TEXT NOT NULL DEFAULT ''").Error; err != nil {
		return fmt.Errorf("add job_executions.feed_failure_phase: %w", err)
	}
	return nil
}

func applySingleActiveWorkflowJobMigration(db *gorm.DB) error {
	if !db.Migrator().HasTable(&models.Job{}) {
		return nil
	}
	if err := db.Exec(models.ActiveJobUniqueIndexSQL).Error; err != nil {
		return fmt.Errorf("create single-active workflow job index: %w", err)
	}
	return nil
}

func applyFeedUserAgentGatesMigration(db *gorm.DB) error {
	if err := db.Exec(feed.FeedUserAgentGatesCreateTableSQLV13).Error; err != nil {
		return fmt.Errorf("create %s table: %w", feed.FeedUserAgentGatesTableName, err)
	}
	if err := db.Exec(feed.FeedUserAgentGatesCreateIndexSQL).Error; err != nil {
		return fmt.Errorf("create %s state index: %w", feed.FeedUserAgentGatesTableName, err)
	}
	return nil
}

func applyFeedUserAgentRecoveryMigration(db *gorm.DB) error {
	if err := addColumnIfMissing(db, &models.JobExecution{}, "feed_user_agent_gate_state", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := addColumnIfMissing(db, &models.JobExecution{}, "feed_user_agent_probe_result", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := addColumnIfMissing(db, &models.JobExecution{}, "feed_user_agent_approved_by", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := addColumnIfMissing(db, &models.JobExecution{}, "feed_user_agent_approved_at", "DATETIME"); err != nil {
		return err
	}
	if err := addColumnIfMissing(db, &models.JobExecution{}, "feed_user_agent_last_probe_at", "DATETIME"); err != nil {
		return err
	}
	if err := addColumnIfMissing(db, &models.JobFeedAttempt{}, "feed_user_agent_gate_state", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := addColumnIfMissing(db, &models.JobFeedAttempt{}, "feed_user_agent_probe_result", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := addColumnIfMissing(db, &models.JobFeedAttempt{}, "feed_user_agent_approved_by", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := addColumnIfMissing(db, &models.JobFeedAttempt{}, "feed_user_agent_approved_at", "DATETIME"); err != nil {
		return err
	}
	if err := addColumnIfMissing(db, &models.JobFeedAttempt{}, "feed_user_agent_last_probe_at", "DATETIME"); err != nil {
		return err
	}

	for _, column := range []struct {
		name string
		ddl  string
	}{
		{name: "approved_by", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "approved_at", ddl: "INTEGER"},
		{name: "last_probe_at", ddl: "INTEGER"},
	} {
		if db.Migrator().HasColumn(feed.FeedUserAgentGatesTableName, column.name) {
			continue
		}
		if err := db.Exec("ALTER TABLE " + feed.FeedUserAgentGatesTableName + " ADD COLUMN " + column.name + " " + column.ddl).Error; err != nil {
			return fmt.Errorf("add %s.%s: %w", feed.FeedUserAgentGatesTableName, column.name, err)
		}
	}

	for _, statement := range []string{
		feed.FeedUserAgentGateAuditsCreateTableSQL,
		feed.FeedUserAgentGateAuditsCreateIndexSQL,
		feed.FeedUserAgentGateRecoveryFeedsCreateTableSQL,
		feed.FeedUserAgentGateRecoveryFeedsCreateIndexSQL,
	} {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply User-Agent recovery schema: %w", err)
		}
	}
	return nil
}

func applyEpisodeTriageDecisionsMigration(db *gorm.DB) error {
	if err := db.AutoMigrate(&models.EpisodeTriageDecision{}); err != nil {
		return fmt.Errorf("create episode triage decisions: %w", err)
	}
	return nil
}

func applyHomepageWorkflowReportsMigration(db *gorm.DB) error {
	// AutoMigrate adds nullable-safe columns with defaults for existing rows.
	if err := db.AutoMigrate(&models.Workflow{}, &models.Report{}); err != nil {
		return fmt.Errorf("apply homepage workflow report columns: %w", err)
	}
	return nil
}

func applyEpisodeConsumptionStateMigration(db *gorm.DB) error {
	if err := db.AutoMigrate(&models.EpisodeTriageDecision{}); err != nil {
		return fmt.Errorf("expand episode consumption state: %w", err)
	}

	// Backfill only legacy rows that have not already been expanded. The
	// original decided_at remains the first queue/dismissal timestamp, so the
	// migration is repeatable without rewriting newer user actions.
	if err := db.Exec(`
		UPDATE episode_triage_decisions
		SET queue_state = ?,
		    queue_updated_at = decided_at
		WHERE state = ?
		  AND queue_state IS NULL
		  AND dismissed_at IS NULL
		  AND queue_updated_at IS NULL
	`, models.QueueStateInbox, models.TriageStateShortlisted).Error; err != nil {
		return fmt.Errorf("backfill shortlisted episodes into Inbox: %w", err)
	}
	if err := db.Exec(`
		UPDATE episode_triage_decisions
		SET dismissed_at = decided_at
		WHERE state = ?
		  AND queue_state IS NULL
		  AND dismissed_at IS NULL
		  AND queue_updated_at IS NULL
	`, models.TriageStateDiscarded).Error; err != nil {
		return fmt.Errorf("backfill discarded episodes: %w", err)
	}
	return nil
}

func applyConsumptionQueueOrderMigration(db *gorm.DB) error {
	if err := db.AutoMigrate(&models.EpisodeTriageDecision{}, &models.ConsumptionQueueOrder{}); err != nil {
		return fmt.Errorf("create consumption queue order schema: %w", err)
	}
	if err := db.Exec(`
		CREATE INDEX IF NOT EXISTS idx_episode_triage_queue_position
		ON episode_triage_decisions(queue_state, queue_position, episode_id)
	`).Error; err != nil {
		return fmt.Errorf("create consumption queue position index: %w", err)
	}

	for _, queueState := range []string{
		models.QueueStateInbox,
		models.QueueStateFocus,
		models.QueueStateSomeday,
		models.QueueStateDone,
	} {
		var episodeIDs []uint
		if err := db.Model(&models.EpisodeTriageDecision{}).
			Where("queue_state = ?", queueState).
			Order("queue_updated_at DESC").
			Order("episode_id DESC").
			Pluck("episode_id", &episodeIDs).Error; err != nil {
			return fmt.Errorf("read %s queue order: %w", queueState, err)
		}
		for position, episodeID := range episodeIDs {
			if err := db.Exec(
				"UPDATE episode_triage_decisions SET queue_position = ? WHERE episode_id = ?",
				position,
				episodeID,
			).Error; err != nil {
				return fmt.Errorf("backfill %s queue position: %w", queueState, err)
			}
		}

		var existing models.ConsumptionQueueOrder
		err := db.Where("queue_state = ?", queueState).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := db.Create(&models.ConsumptionQueueOrder{
				QueueState: queueState,
				Revision:   1,
			}).Error; err != nil {
				return fmt.Errorf("create %s queue revision: %w", queueState, err)
			}
		} else if err != nil {
			return fmt.Errorf("read %s queue revision: %w", queueState, err)
		}
	}
	return nil
}

func applyEpisodeCompletionFactsMigration(db *gorm.DB) error {
	var missingCompletionTime int64
	if err := db.Model(&models.EpisodeTriageDecision{}).
		Where("queue_state = ? AND queue_updated_at IS NULL", models.QueueStateDone).
		Count(&missingCompletionTime).Error; err != nil {
		return fmt.Errorf("preflight current Done completion times: %w", err)
	}
	if missingCompletionTime > 0 {
		return fmt.Errorf(
			"preflight current Done completion times: %d episode(s) have no queue_updated_at",
			missingCompletionTime,
		)
	}

	if err := db.AutoMigrate(&models.EpisodeCompletion{}); err != nil {
		return fmt.Errorf("create episode completion facts: %w", err)
	}
	if err := db.Exec(`
		INSERT INTO episode_completions (
			episode_id,
			completed_at,
			created_at,
			updated_at
		)
		SELECT
			episode_id,
			queue_updated_at,
			queue_updated_at,
			queue_updated_at
		FROM episode_triage_decisions
		WHERE queue_state = ?
		  AND queue_updated_at IS NOT NULL
		ON CONFLICT(episode_id) DO NOTHING
	`, models.QueueStateDone).Error; err != nil {
		return fmt.Errorf("backfill current Done completion facts: %w", err)
	}
	return nil
}

func applyEpisodeProcessingFoundationMigration(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&models.EpisodeProcessingRun{},
		&models.ProcessingCheckpoint{},
		&models.EpisodeArtifactSet{},
		&models.KnowledgeDelivery{},
	); err != nil {
		return fmt.Errorf("create episode processing foundation: %w", err)
	}
	for _, statement := range []string{
		models.ActiveProcessingRunUniqueIndexSQL,
		models.CurrentEpisodeArtifactSetUniqueIndexSQL,
		models.ProcessingRunTerminalStatusTriggerSQL,
	} {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply episode processing invariant: %w", err)
		}
	}
	return nil
}

func applyEpisodeAudioAssetMigration(db *gorm.DB) error {
	if err := db.AutoMigrate(&models.EpisodeAudioAsset{}); err != nil {
		return fmt.Errorf("create managed episode audio assets: %w", err)
	}
	for _, statement := range []string{
		models.ActiveEpisodeAudioAssetUniqueIndexSQL,
		models.ReadyEpisodeAudioAssetUniqueIndexSQL,
	} {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply managed episode audio invariant: %w", err)
		}
	}
	return nil
}

func applyFocusProcessingScheduleMigration(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&models.EpisodeProcessingRun{},
		&models.ProcessingScheduleRun{},
		&models.ProcessingScheduleItem{},
	); err != nil {
		return fmt.Errorf("create Focus processing schedule history: %w", err)
	}
	for _, statement := range []string{
		models.ProcessingScheduleRunTriggerKeyUniqueIndexSQL,
		models.ProcessingScheduleItemUniqueIndexSQL,
	} {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply Focus processing schedule invariant: %w", err)
		}
	}
	return nil
}

func applyEpisodeVideoAvailabilityMigration(db *gorm.DB) error {
	if !db.Migrator().HasTable(&models.Episode{}) {
		return nil
	}
	if db.Migrator().HasColumn(&models.Episode{}, "video_availability") {
		return nil
	}
	if err := db.Exec("ALTER TABLE episodes ADD COLUMN video_availability TEXT NOT NULL DEFAULT ''").Error; err != nil {
		return fmt.Errorf("add episodes.video_availability: %w", err)
	}
	return nil
}

func applyEpisodeVideoAvailabilityConstraintMigration(db *gorm.DB) error {
	if !db.Migrator().HasTable(&models.Episode{}) || !db.Migrator().HasColumn(&models.Episode{}, "video_availability") {
		return nil
	}
	if db.Migrator().HasConstraint(&models.Episode{}, models.VideoAvailabilityConstraint) {
		return nil
	}

	// Schema 23 accepted arbitrary text. Preserve known states and map legacy
	// or malformed values to the existing unknown representation before the
	// table is rebuilt with the CHECK constraint.
	if err := db.Exec(`
		UPDATE episodes
		SET video_availability = CASE lower(trim(video_availability))
			WHEN 'unknown' THEN 'unknown'
			WHEN 'unavailable' THEN 'unavailable'
			WHEN 'available' THEN 'available'
			ELSE ''
		END
	`).Error; err != nil {
		return fmt.Errorf("normalize episodes.video_availability: %w", err)
	}
	if err := db.Migrator().CreateConstraint(&models.Episode{}, models.VideoAvailabilityConstraint); err != nil {
		return fmt.Errorf("constrain episodes.video_availability: %w", err)
	}
	return nil
}

func applyNativeMinutesArtifactIntegrityMigration(db *gorm.DB) error {
	// Keep this migration strictly additive. AutoMigrate follows the artifact
	// model's Episode association and may rebuild the referenced episodes table;
	// inside the versioned transaction SQLite cannot disable foreign keys, so
	// dropping that table would cascade-delete episode-owned records.
	columns := []struct {
		name string
		ddl  string
	}{
		{name: "audio_sha256", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "minutes_summary_sha256", ddl: "TEXT NOT NULL DEFAULT ''"},
		{name: "transcript_timeline_sha256", ddl: "TEXT NOT NULL DEFAULT ''"},
	}
	for _, column := range columns {
		if err := addColumnIfMissing(db, &models.EpisodeArtifactSet{}, column.name, column.ddl); err != nil {
			return fmt.Errorf("add native Minutes artifact integrity: %w", err)
		}
	}
	return nil
}

func applyEpisodeArtifactAudioRecoveryMigration(db *gorm.DB) error {
	if err := db.Exec(models.EpisodeArtifactAudioRecoveryCreateTableSQL).Error; err != nil {
		return fmt.Errorf("create episode artifact audio recoveries: %w", err)
	}
	for _, statement := range []string{
		models.EpisodeArtifactAudioRecoveryUniqueIndexSQL,
		models.EpisodeArtifactAudioRecoveryClaimIndexSQL,
		models.EpisodeArtifactAudioRecoveryNextAttemptIndexSQL,
	} {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply episode artifact audio recovery invariant: %w", err)
		}
	}
	return nil
}

func applyPersonIdentityMigration(db *gorm.DB) error {
	statements := []string{
		models.PeopleCreateTableSQL,
		models.PeopleStableKeyIndexSQL,
		models.PersonAliasesCreateTableSQL,
		models.PersonAliasesUniqueIndexSQL,
		models.PersonAliasesLookupIndexSQL,
		models.EpisodeAppearancesCreateTableSQL,
		models.EpisodeAppearancesUniqueIndexSQL,
		models.EpisodeAppearancesEpisodeIndexSQL,
		models.SpeechAttributionsCreateTableSQL,
		models.SpeechAttributionsUniqueIndexSQL,
		models.SpeechAttributionsPersonIndexSQL,
		models.PersonUserConfirmationsCreateTableSQL,
		models.PersonUserConfirmationsUniqueIndexSQL,
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply person identity schema: %w", err)
		}
	}
	return nil
}

func applyContentSearchMigration(db *gorm.DB) error {
	statements := []string{
		models.ContentSearchFragmentsCreateTableSQL,
		models.ContentSearchFragmentsUniqueIndexSQL,
		models.ContentSearchFragmentsQueryIndexSQL,
		models.ContentSearchCoverageCreateTableSQL,
		models.ContentSearchCoverageUniqueIndexSQL,
		models.ContentSearchShowNotesInvalidationSQL,
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply content search schema: %w", err)
		}
	}
	return nil
}

func addColumnIfMissing(db *gorm.DB, model any, name, ddl string) error {
	if db.Migrator().HasColumn(model, name) {
		return nil
	}
	table := ""
	switch model.(type) {
	case *models.FeedGap:
		table = "feed_gaps"
	case *models.Workflow:
		table = "workflows"
	case *models.Job:
		table = "jobs"
	case *models.Report:
		table = "reports"
	case *models.PodcastFeedReview:
		table = "podcast_feed_reviews"
	case *models.Episode:
		table = "episodes"
	case *models.JobExecution:
		table = (models.JobExecution{}).TableName()
	case *models.JobFeedAttempt:
		table = (models.JobFeedAttempt{}).TableName()
	case *models.EpisodeArtifactSet:
		table = (models.EpisodeArtifactSet{}).TableName()
	default:
		return fmt.Errorf("cannot resolve table for column %s", name)
	}
	if err := db.Exec("ALTER TABLE " + table + " ADD COLUMN " + name + " " + ddl).Error; err != nil {
		return fmt.Errorf("add %s.%s: %w", table, name, err)
	}
	return nil
}

// applyReportEpisodeInclusionMigration 创建跨期收录去重表并登记报告选集时刻。
// 上线前核对旧正式报告：官方轮次（cron / cron-catchup / compensation）中带
// 真实单集 ID 的结构化条目全部登记为已收录，避免首轮扩展抓取重新推荐旧内容
// （#756 §01「按工作流和稳定单集身份持久去重，兼容旧报告」）。缺少结构化
// 条目的旧报告证据不足，不登记。全部语句幂等，重放安全。
func applyReportEpisodeInclusionMigration(db *gorm.DB) error {
	if err := db.Exec(models.ReportEpisodeInclusionsCreateTableSQL).Error; err != nil {
		return fmt.Errorf("create report_episode_inclusions: %w", err)
	}
	for _, statement := range models.ReportEpisodeInclusionsIndexSQLs {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply report episode inclusions index: %w", err)
		}
	}
	if db.Migrator().HasTable("reports") && !db.Migrator().HasColumn(&models.Report{}, "SelectedAt") {
		if err := db.Exec(`ALTER TABLE reports ADD COLUMN selected_at datetime`).Error; err != nil {
			return fmt.Errorf("add reports.selected_at: %w", err)
		}
	}
	// 摘要可恢复性事实（#756 §02）：错误类别、覆盖事实与在途标记。
	// 旧行保持默认值（未知覆盖、无标记），展示层按 unknown 呈现。
	summaryColumns := []struct {
		name string
		ddl  string
	}{
		{"llm_error_kind", "TEXT NOT NULL DEFAULT ''"},
		{"llm_summary_total", "INTEGER NOT NULL DEFAULT 0"},
		{"llm_summary_covered", "INTEGER NOT NULL DEFAULT 0"},
		{"llm_coverage_limited", "TEXT NOT NULL DEFAULT ''"},
		{"llm_attempts", "INTEGER NOT NULL DEFAULT 0"},
		{"llm_attempt_started_at", "DATETIME"},
		{"llm_attempt_instance", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, column := range summaryColumns {
		if db.Migrator().HasColumn(&models.Report{}, column.name) {
			continue
		}
		if err := db.Exec("ALTER TABLE reports ADD COLUMN " + column.name + " " + column.ddl).Error; err != nil {
			return fmt.Errorf("add reports.%s: %w", column.name, err)
		}
	}
	// 部分夹具（缺 jobs/reports 的历史库）没有可回填的正式报告，跳过回填；
	// 完整生产库两表由 baseline 保证存在。
	if !db.Migrator().HasTable("reports") || !db.Migrator().HasTable("jobs") {
		return nil
	}
	return seedOfficialReportEpisodeInclusions(db)
}

// applyWorkflowPatrolFindingsMigration 创建每日巡检异常表：合并键唯一索引
// 保证同一对象同一轮同类异常只一行；状态索引服务管理页过滤。全新安装由
// baseline 建出同构表结构。
func applyWorkflowPatrolFindingsMigration(db *gorm.DB) error {
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS "workflow_patrol_findings" (
	"id" integer PRIMARY KEY AUTOINCREMENT,
	"created_at" datetime,
	"updated_at" datetime,
	"deleted_at" datetime,
	"workflow_id" integer NOT NULL,
	"cycle_key" text NOT NULL,
	"kind" text NOT NULL,
	"object_key" text NOT NULL DEFAULT '',
	"status" text NOT NULL DEFAULT 'open',
	"impact" text,
	"reason" text,
	"last_action" text NOT NULL DEFAULT '',
	"manual_hint" text,
	"occurrences" integer NOT NULL DEFAULT 1,
	"first_seen_at" datetime,
	"last_seen_at" datetime,
	"resolved_at" datetime
)`).Error; err != nil {
		return fmt.Errorf("create workflow_patrol_findings: %w", err)
	}
	indexes := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS "idx_patrol_finding_identity" ON "workflow_patrol_findings"("workflow_id","cycle_key","kind","object_key")`,
		`CREATE INDEX IF NOT EXISTS "idx_workflow_patrol_findings_status" ON "workflow_patrol_findings"("status")`,
	}
	for _, statement := range indexes {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply workflow patrol findings index: %w", err)
		}
	}
	return nil
}

// applyExpertStatementsMigration 创建观点/履历/整理状态表（#766 #769）。
func applyExpertStatementsMigration(db *gorm.DB) error {
	statements := []struct{ name, sql string }{
		{"expert_statements", models.ExpertStatementsCreateTableSQL},
		{"expert_career_events", models.ExpertCareerCreateTableSQL},
		{"expert_extractions", models.ExpertExtractionsCreateTableSQL},
	}
	for _, statement := range statements {
		if err := db.Exec(statement.sql).Error; err != nil {
			return fmt.Errorf("create %s: %w", statement.name, err)
		}
	}
	indexes := append(append(models.ExpertStatementsIndexSQLs, models.ExpertCareerIndexSQLs...), models.ExpertExtractionsIndexSQLs...)
	for _, statement := range indexes {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply expert statements index: %w", err)
		}
	}
	return nil
}

// applyExpertLibraryMigration 创建专家库基础表（#766 #768）。
func applyExpertLibraryMigration(db *gorm.DB) error {
	statements := []struct{ name, sql string }{
		{"experts", models.ExpertsCreateTableSQL},
		{"expert_aliases", models.ExpertAliasesCreateTableSQL},
		{"expert_appearances", models.ExpertAppearancesCreateTableSQL},
		{"expert_operations", models.ExpertOperationsCreateTableSQL},
	}
	for _, statement := range statements {
		if err := db.Exec(statement.sql).Error; err != nil {
			return fmt.Errorf("create %s: %w", statement.name, err)
		}
	}
	indexes := append(append(append(append([]string{}, models.ExpertsIndexSQLs...), models.ExpertAliasesIndexSQLs...), models.ExpertAppearancesIndexSQLs...), models.ExpertOperationsIndexSQLs...)
	for _, statement := range indexes {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply expert library index: %w", err)
		}
	}
	return nil
}

// seedOfficialReportEpisodeInclusions 把既有官方轮次报告的结构化单集登记为
// 该工作流的正式收录。手动运行报告不登记：手动收录不抢占正式收录，下一期
// 定时报告仍可收录同一集（#756 §01）。
func seedOfficialReportEpisodeInclusions(db *gorm.DB) error {
	var rows []struct {
		models.Report
		WorkflowID  uint   `gorm:"column:workflow_id"`
		TriggeredBy string `gorm:"column:triggered_by"`
	}
	err := db.Table("reports").
		Select("reports.id, reports.job_id, reports.generated_at, jobs.workflow_id AS workflow_id, jobs.triggered_by AS triggered_by, reports.structured_episodes").
		Joins("JOIN jobs ON jobs.id = reports.job_id AND jobs.deleted_at IS NULL").
		Where("reports.deleted_at IS NULL").
		Where("jobs.triggered_by IN ?", []string{"cron", "cron-catchup", "compensation"}).
		Order("reports.id ASC").
		Scan(&rows).Error
	if err != nil {
		return fmt.Errorf("read existing official reports: %w", err)
	}
	const inclusionBatchSize = 500
	batch := make([]models.ReportEpisodeInclusion, 0, inclusionBatchSize)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&batch, inclusionBatchSize).Error; err != nil {
			return fmt.Errorf("backfill official report inclusions: %w", err)
		}
		batch = batch[:0]
		return nil
	}
	for i := range rows {
		row := &rows[i]
		if !models.OfficialReportTrigger(row.TriggeredBy) {
			continue
		}
		// 预检和正式执行必须生成逐字段一致的登记。缺少报告时间时
		// 使用固定的归档时间，避免 GORM 自动填入本次迁移的系统时间。
		recordedAt := row.GeneratedAt.UTC()
		if recordedAt.IsZero() {
			recordedAt = time.Unix(0, 0).UTC()
		}
		for _, episode := range row.StructuredEpisodes.ValidEpisodes() {
			if episode.EpisodeID == 0 {
				continue
			}
			batch = append(batch, models.ReportEpisodeInclusion{
				BaseModel:  models.BaseModel{CreatedAt: recordedAt, UpdatedAt: recordedAt},
				WorkflowID: row.WorkflowID,
				EpisodeID:  episode.EpisodeID,
				ReportID:   row.Report.ID,
				JobID:      row.Report.JobID,
				Trigger:    row.TriggeredBy,
			})
			if len(batch) >= inclusionBatchSize {
				if err := flush(); err != nil {
					return err
				}
			}
		}
	}
	return flush()
}

func requiredTablesMissing(db *gorm.DB) []string {
	return requiredTablesMissingFrom(db, requiredTables)
}

func requiredTablesMissingFrom(db *gorm.DB, tables []string) []string {
	missing := make([]string, 0)
	for _, table := range tables {
		if !db.Migrator().HasTable(table) {
			missing = append(missing, table)
		}
	}
	return missing
}

// AutoMigrate 执行数据库自动迁移
func AutoMigrate(db *gorm.DB) error {
	logger.Info("🔄 Running database migrations...")

	// 按顺序迁移所有模型
	for _, model := range models.AllModels {
		if err := db.AutoMigrate(model); err != nil {
			return fmt.Errorf("failed to migrate %T: %w", model, err)
		}
		logger.Infof("   ✅ Migrated %T", model)
	}

	logger.Info("✅ All migrations completed successfully")
	return nil
}

func autoMigrateModels(db *gorm.DB) error {
	for _, model := range models.AllModels {
		// Collection tables are versioned in migrations 31 and 32. Keeping
		// them out of the baseline path preserves the explicit DDL, including
		// the foreign-key actions that GORM cannot infer from scalar IDs.
		switch model.(type) {
		case models.ReportRevision, models.EpisodeCollection, models.EpisodeCollectionItem,
			models.EpisodeExternalRef, models.EpisodeCollectionAdoption:
			continue
		}
		if err := db.AutoMigrate(model); err != nil {
			return fmt.Errorf("failed to create %T: %w", model, err)
		}
	}
	return nil
}

// CreateIndexes 创建自定义索引
func CreateIndexes(db *gorm.DB) error {
	logger.Info("🔄 Creating custom indexes...")

	// Podcast 索引
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_podcasts_xyz_id ON podcasts(xyz_id)").Error; err != nil {
		return fmt.Errorf("failed to create podcasts index: %w", err)
	}

	// Podcast 复合索引（优化列表查询排序）
	// is_subscribed + newest_episode_date: 用于按最新单集排序
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_podcasts_subscribed_date ON podcasts(is_subscribed, newest_episode_date)").Error; err != nil {
		return fmt.Errorf("failed to create podcasts date index: %w", err)
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_podcasts_recent_update_desc ON podcasts(COALESCE(newest_episode_date, created_at) DESC, id DESC)").Error; err != nil {
		return fmt.Errorf("failed to create podcasts recent update index: %w", err)
	}
	// is_subscribed + added_date: 用于按添加日期排序
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_podcasts_subscribed_added ON podcasts(is_subscribed, added_date)").Error; err != nil {
		return fmt.Errorf("failed to create podcasts added index: %w", err)
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_podcasts_added_date_desc ON podcasts(added_date DESC, id DESC)").Error; err != nil {
		return fmt.Errorf("failed to create podcasts added date index: %w", err)
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_podcasts_episode_count_desc ON podcasts(episode_count DESC, id DESC)").Error; err != nil {
		return fmt.Errorf("failed to create podcasts episode count index: %w", err)
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_podcasts_title_nocase ON podcasts(title COLLATE NOCASE ASC, id ASC)").Error; err != nil {
		return fmt.Errorf("failed to create podcasts title index: %w", err)
	}

	// Episode 索引
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_episodes_podcast_id ON episodes(podcast_id)").Error; err != nil {
		return fmt.Errorf("failed to create episodes index: %w", err)
	}
	// Episode 复合索引（优化按播客查询并按发布日期排序）
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_episodes_podcast_date ON episodes(podcast_id, published_date)").Error; err != nil {
		return fmt.Errorf("failed to create episodes date index: %w", err)
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_episodes_podcast_published_id_desc ON episodes(podcast_id, published_date DESC, id DESC)").Error; err != nil {
		return fmt.Errorf("failed to create episodes stable list index: %w", err)
	}
	// 注意：guid的uniqueIndex由GORM自动创建（通过model标签），这里不再手动创建

	// Workflow 索引
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_workflows_enabled ON workflows(is_enabled)").Error; err != nil {
		return fmt.Errorf("failed to create workflows index: %w", err)
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_workflows_updated_at_desc ON workflows(updated_at DESC, id DESC)").Error; err != nil {
		return fmt.Errorf("failed to create workflows updated index: %w", err)
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_workflows_next_run_at ON workflows(next_run_at ASC, id ASC)").Error; err != nil {
		return fmt.Errorf("failed to create workflows next run index: %w", err)
	}

	// Job 索引
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_jobs_workflow_id ON jobs(workflow_id)").Error; err != nil {
		return fmt.Errorf("failed to create jobs index: %w", err)
	}

	// JobExecution 索引
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_job_executions_job_id ON job_executions(job_id)").Error; err != nil {
		return fmt.Errorf("failed to create job_executions index: %w", err)
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_job_executions_status ON job_executions(status)").Error; err != nil {
		return fmt.Errorf("failed to create job_executions index: %w", err)
	}

	logger.Info("✅ Custom indexes created successfully")
	return nil
}

func applyPersonPreparationMigration(db *gorm.DB) error {
	for _, statement := range []string{models.PersonPreparationsCreateSQL, models.PersonAppearanceOverridesCreateSQL, "DROP TRIGGER invalidate_persona_on_show_notes", models.PersonPreparationEpisodeInvalidationSQL, models.PersonPreparationPodcastInvalidationSQL} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}

func applyEpisodeCollectionsMigration(db *gorm.DB) error {
	statements := []string{
		models.EpisodeCollectionsCreateSQL,
		models.EpisodeCollectionsSourceExternalUniqueIndexSQL,
		models.EpisodeCollectionsDeletedAtIndexSQL,
		models.EpisodeCollectionItemsCreateSQL,
		models.EpisodeCollectionItemsCollectionEidUniqueIndexSQL,
		models.EpisodeCollectionItemsEpisodeIndexSQL,
		models.EpisodeCollectionItemsPodcastIndexSQL,
		models.EpisodeCollectionItemsDeletedAtIndexSQL,
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply episode collection schema: %w", err)
		}
	}
	return nil
}

func applyEpisodeCollectionAdoptionIdentityMigration(db *gorm.DB) error {
	columns := []struct {
		table string
		name  string
		ddl   string
	}{
		{"episodes", "collection_only", "NUMERIC NOT NULL DEFAULT false"},
		{"podcasts", "external_episode_count", "NUMERIC NOT NULL DEFAULT 0"},
	}
	for _, column := range columns {
		if !db.Migrator().HasTable(column.table) {
			continue
		}
		if db.Migrator().HasColumn(column.table, column.name) {
			continue
		}
		if err := db.Exec("ALTER TABLE " + column.table + " ADD COLUMN " + column.name + " " + column.ddl).Error; err != nil {
			return fmt.Errorf("add %s.%s: %w", column.table, column.name, err)
		}
	}

	statements := []string{
		models.EpisodeExternalRefsCreateSQL,
		models.EpisodeExternalRefsUniqueIndexSQL,
		models.EpisodeExternalRefsEpisodeIndexSQL,
		models.EpisodeExternalRefsDeletedAtIndexSQL,
		models.EpisodeCollectionAdoptionsCreateSQL,
		models.EpisodeCollectionAdoptionsUniqueIndexSQL,
		models.EpisodeCollectionAdoptionsDeletedAtIndexSQL,
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply episode adoption identity schema: %w", err)
		}
	}
	return nil
}

// applyPodcastEpisodeSyncCursorMigration adds the dedicated episode sync
// cursor. Existing rows start with NULL, so the first smart/incremental sync
// after upgrade falls back to full mode and re-examines the feed instead of
// trusting a metadata-check timestamp as episode progress.
func applyPodcastEpisodeSyncCursorMigration(db *gorm.DB) error {
	if db.Migrator().HasTable("podcasts") && !db.Migrator().HasColumn("podcasts", "last_episode_sync_at") {
		if err := db.Exec("ALTER TABLE podcasts ADD COLUMN last_episode_sync_at DATETIME").Error; err != nil {
			return fmt.Errorf("add podcasts.last_episode_sync_at: %w", err)
		}
	}
	return nil
}

// importTaskSchemaV34 是 schema 34 时点 import_tasks 的结构快照。后续模型
// 字段必须由各自的版本化迁移添加，不允许泄漏进历史迁移的 AutoMigrate
// （数据安全门禁按合同逐版本核对实际 DDL）。
type importTaskSchemaV34 struct {
	models.BaseModel

	Status         string `gorm:"size:20;not null;default:'running'"`
	FileName       string `gorm:"size:255"`
	Total          int
	Processed      int
	SuccessCount   int
	PendingCount   int
	ConflictCount  int
	MergedCount    int
	UnchangedCount int
	SkippedCount   int
	FailedCount    int
	ResultJSON     string `gorm:"type:text"`
	ErrorMessage   string
	StartedAt      time.Time
	FinishedAt     *time.Time
}

func (importTaskSchemaV34) TableName() string { return "import_tasks" }

// applyPodcastHistorySyncTaskMigration 创建节目历史同步任务表。活动态任务的
// 部分唯一索引在数据库层保证同一节目同一时刻最多一个待执行/执行中任务，
// 重复触发、跨工作流覆盖与并发重试据此天然去重（#462）。索引全部用显式
// 定序 DDL 创建：Migration Report 按 DDL 执行顺序记录证据，AutoMigrate 的
// 多索引创建顺序不定，会造成 preflight 与 apply 重放不一致。
func applyPodcastHistorySyncTaskMigration(db *gorm.DB) error {
	if err := db.AutoMigrate(&models.PodcastHistorySyncTask{}); err != nil {
		return fmt.Errorf("create podcast_history_sync_tasks: %w", err)
	}
	indexes := []struct{ name, ddl string }{
		{
			name: "idx_history_sync_tasks_podcast",
			ddl:  "CREATE INDEX IF NOT EXISTS idx_history_sync_tasks_podcast ON podcast_history_sync_tasks(podcast_id)",
		},
		{
			name: "idx_history_sync_tasks_one_active_per_podcast",
			ddl: "CREATE UNIQUE INDEX IF NOT EXISTS idx_history_sync_tasks_one_active_per_podcast " +
				"ON podcast_history_sync_tasks(podcast_id) WHERE status IN ('pending','queued','running')",
		},
		{
			name: "idx_history_sync_tasks_retry",
			ddl:  "CREATE INDEX IF NOT EXISTS idx_history_sync_tasks_retry ON podcast_history_sync_tasks(status, next_retry_at)",
		},
	}
	for _, idx := range indexes {
		if !db.Migrator().HasIndex(models.PodcastHistorySyncTask{}.TableName(), idx.name) {
			if err := db.Exec(idx.ddl).Error; err != nil {
				return fmt.Errorf("create %s: %w", idx.name, err)
			}
		}
	}
	return nil
}

// applyImportTaskRetryParentMigration 以守卫式 DDL 添加重试父链列与索引；
// 全新安装由 baseline 直接创建当前模型，此处自然幂等（#417/#418）。
func applyImportTaskRetryParentMigration(db *gorm.DB) error {
	if !db.Migrator().HasTable("import_tasks") {
		return nil
	}
	if !db.Migrator().HasColumn("import_tasks", "parent_task_id") {
		if err := db.Exec("ALTER TABLE import_tasks ADD COLUMN parent_task_id INTEGER").Error; err != nil {
			return fmt.Errorf("add import_tasks.parent_task_id: %w", err)
		}
	}
	if !db.Migrator().HasIndex("import_tasks", "idx_import_tasks_parent_task_id") {
		if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_import_tasks_parent_task_id ON import_tasks(parent_task_id)").Error; err != nil {
			return fmt.Errorf("create idx_import_tasks_parent_task_id: %w", err)
		}
	}
	return nil
}

func applyExpertWorkspaceMigration(db *gorm.DB) error {
	for _, col := range []struct{ name, definition string }{
		{"person_id", "integer NOT NULL DEFAULT 0"}, {"source_version", "text NOT NULL DEFAULT ''"}, {"fragment_order", "integer NOT NULL DEFAULT 0"},
	} {
		if !db.Migrator().HasColumn("expert_career_events", col.name) {
			if err := db.Exec("ALTER TABLE expert_career_events ADD COLUMN " + col.name + " " + col.definition).Error; err != nil {
				return err
			}
		}
	}
	statements := []string{models.ExpertTrackingCreateTableSQL, models.ExpertPublicSourceCreateTableSQL, models.ExpertPublicCheckCreateTableSQL, models.ExpertChatWorkspacesCreateTableSQL}
	for _, stmt := range append(statements, models.ExpertTrackingIndexSQLs...) {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("create expert workspace: %w", err)
		}
	}
	return nil
}
