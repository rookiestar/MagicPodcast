export type ProcessingRunStatus =
  | "queued"
  | "running"
  | "waiting_external"
  | "completed"
  | "failed"
  | "cancelled";

export interface ProcessingRun {
  part_index?: number;
  part_count?: number;
  completed_parts?: number;
  part_stage?: "preparing" | "transcribing" | "enrichment" | "combining";
  id: number;
  episode_id: number;
  pipeline_version: string;
  trigger_source: "manual" | "scheduled";
  status: ProcessingRunStatus;
  current_step: string;
  previous_run_id?: number;
  attempt_count: number;
  max_attempts: number;
  next_attempt_at?: string;
  started_at?: string;
  finished_at?: string;
  cancelled_at?: string;
  error_code?: string;
  error_message?: string;
  error_retryable: boolean;
  created_at: string;
  updated_at: string;
}

export interface EpisodeArtifactSet {
  id: number;
  run_id: number;
  episode_id: number;
  pipeline_version: string;
  manifest_path: string;
  manifest_sha256: string;
  minutes_summary_sha256?: string;
  transcript_sha256: string;
  notes_sha256: string;
  transcript_timeline_sha256?: string;
  capabilities: EpisodeArtifactCapabilities;
  is_current: boolean;
  created_at: string;
}

export interface EpisodeArtifactCapabilities {
  minutes_summary: boolean;
  transcript: boolean;
  structured_timeline: boolean;
  matching_audio: boolean;
  legacy_episode_notes: boolean;
}

export interface ProcessingRunEvent {
  id: number;
  occurred_at: string;
  step: string;
  kind: string;
  attempt?: number;
  error_code?: string;
}

export interface ProcessingRunDetail {
  events?: ProcessingRunEvent[];
  run: ProcessingRun;
  artifact?: EpisodeArtifactSet;
  current_artifact?: EpisodeArtifactSet;
  deliveries: KnowledgeDelivery[];
  external_result_unresolved?: boolean;
  earlier_unconfirmed_upload?: {
    run_id: number;
    stage: "drive" | "minutes" | "unknown";
  };
  feishu_retry_step?: "drive_upload_intent" | "minutes_upload_intent";
  action_suggestion?: string;
}

export interface FeishuRetryResolution {
  existing_url?: string;
  confirmed_absent?: boolean;
}

export type KnowledgeDeliveryStatus =
  "pending" | "delivering" | "delivered" | "failed" | "cancelled";

export interface KnowledgeDelivery {
  id: number;
  artifact_set_id: number;
  target: string;
  destination: string;
  adapter_version: string;
  status: KnowledgeDeliveryStatus;
  attempt_count: number;
  remote_ref?: string;
  public_url?: string;
  error_code?: string;
  error_message?: string;
  error_retryable: boolean;
  delivered_at?: string;
  created_at: string;
  updated_at: string;
}

export interface ProcessingStartResult {
  run?: ProcessingRun;
  reused_active: boolean;
  reused_successful: boolean;
  audio_asset?: EpisodeAudioAsset;
  preparing_audio: boolean;
}

export interface EpisodeAudioAsset {
  id: number;
  episode_id: number;
  status: "queued" | "downloading" | "ready" | "failed";
  sha256?: string;
  size_bytes: number;
  duration_seconds: number;
  media_type?: string;
  extension?: string;
  error_code?: string;
  error_message?: string;
  queued_at: string;
  downloading_at?: string;
  ready_at?: string;
  failed_at?: string;
  created_at: string;
  updated_at: string;
}

export interface ArtifactContent {
  episode_summary?: string;
  topics?: { title: string; body: string; start_ms: number }[];
  minute_sources?: {
    start_ms: number;
    end_ms: number;
    summary: string;
    media_ids?: string[];
    quotes?: MinutesQuote[];
    links?: MinutesLink[];
    decisions?: string[];
  }[];
  kind: ArtifactContentKind;
  content: string;
  sha256: string;
  segments?: TranscriptSegment[];
  timeline_sha256?: string;
  media_available: boolean;
  /** Duration of the managed audio matching the artifact digest; omitted when unknown. */
  audio_duration_seconds?: number;
  audio_recovery?: AudioRecoverySummary;
  chapters?: MinutesChapter[];
  keywords?: string[];
  decisions?: string[];
  quotes?: MinutesQuote[];
  links?: MinutesLink[];
  whiteboard?: MinutesWhiteboard;
  visual_items?: MinutesVisualItem[];
  inline_images?: MinutesInlineImage[];
}

export interface MinutesChapter {
  order: number;
  start_ms: number;
  end_ms?: number;
  title: string;
  summary?: string;
}

export interface MinutesQuote {
  quote: string;
  explanation?: string;
}

export interface MinutesLink {
  title: string;
  url: string;
}

export interface MinutesWhiteboard {
  media_id: string;
  media_type: string;
  width?: number;
  height?: number;
  sha256: string;
  alt: string;
}

export interface MinutesVisualItem {
  type: "whiteboard" | "image";
  media_id: string;
  media_type: string;
  width?: number;
  height?: number;
  sha256: string;
  summary?: string;
  alt: string;
}

export interface MinutesInlineImage {
  media_id: string;
  section?: "body" | "summary" | "chapters" | "decisions" | "quotes" | "links";
  section_start?: boolean;
  anchor_text?: string;
  anchor_occurrence?: number;
}

export type ArtifactContentKind =
  "minutes_summary" | "transcript" | "episode_notes";

export type AudioRecoveryStatus =
  "queued" | "downloading" | "completed" | "failed";

export interface AudioRecoverySummary {
  recoverable: boolean;
  status?: AudioRecoveryStatus;
  error_code?: string;
  error_message?: string;
  can_retry: boolean;
  next_attempt_at?: string;
  updated_at?: string;
}

export interface AudioRecoveryEnqueueResult {
  artifact_set_id: number;
  audio_recovery: AudioRecoverySummary;
  queued: boolean;
  reused: boolean;
  already_available: boolean;
}

export interface TranscriptSegment {
  reading_speaker?: string;
  needs_review?: boolean;
  order: number;
  speaker: string;
  start_ms: number;
  text: string;
}

export interface ProcessingErrorDetails {
  code?: string;
  message: string;
  status?: number;
}

export type ProcessingScheduleRunStatus = "running" | "completed" | "failed";

export interface ProcessingScheduleItem {
  id: number;
  schedule_run_id: number;
  episode_id: number;
  queue_position: number;
  outcome: "started" | "skipped";
  reason?: string;
  processing_run_id?: number;
  created_at: string;
  updated_at: string;
}

export interface ProcessingScheduleRun {
  id: number;
  scheduled_for: string;
  cron_expression: string;
  timezone: string;
  batch_size: number;
  status: ProcessingScheduleRunStatus;
  candidate_count: number;
  started_count: number;
  skipped_count: number;
  error_code?: string;
  error_message?: string;
  finished_at?: string;
  created_at: string;
  updated_at: string;
}

export interface ProcessingScheduleRunDetail {
  run: ProcessingScheduleRun;
  items: ProcessingScheduleItem[];
}

export interface ProcessingScheduleStatus {
  enabled: boolean;
  cron: string;
  timezone: string;
  batch_size: number;
  next_run_at?: string;
  latest_run?: ProcessingScheduleRunDetail;
}
