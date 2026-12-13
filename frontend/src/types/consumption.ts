import type { Tag } from "@/types";

export const CONSUMPTION_QUEUES = [
  "inbox",
  "focus",
  "someday",
  "done",
] as const;

export type ConsumptionQueue = (typeof CONSUMPTION_QUEUES)[number];
export type ConsumptionAttention = "" | "stale" | "review";
export type CompletionHistoryStatus =
  | ConsumptionQueue
  | "dismissed"
  | "unassigned";

export interface CompletionUndo {
  token: string;
  expires_at: string;
}

export interface ConsumptionItem {
  episode_id: number;
  podcast_id: number;
  podcast_title: string;
  podcast_author: string;
  podcast_cover_url: string;
  episode_title: string;
  episode_no: string;
  duration: number;
  published_date: string;
  show_notes: string;
  original_url: string;
  image_url: string;
  notes: string;
  tags: Tag[];
  queue_state: ConsumptionQueue | null;
  dismissed_at?: string;
  queue_updated_at?: string;
  completed_at?: string;
  has_transcript?: boolean;
  in_progress_at?: string;
  read_at?: string;
  activity_at?: string;
  attention?: ConsumptionAttention;
  completion_undo?: CompletionUndo;
  collection_sources?: ConsumptionCollectionSource[];
}

export interface ConsumptionCollectionSource {
  source_platform: string;
  collection_id?:number;
  collection_title: string;
  collection_url: string;
  adopted_at: string;
}

export interface ConsumptionSummary {
  counts: Record<ConsumptionQueue, number>;
  focus_limit: number;
  focus_over_limit: boolean;
}

export interface ConsumptionQueuePayload {
  queue_state: ConsumptionQueue;
  revision: number;
  items: ConsumptionItem[];
  has_more: boolean;
  summary?: ConsumptionSummary;
}

export interface ConsumptionQueuePlacementRequest {
  queue_state: ConsumptionQueue;
  before_episode_id: number | null;
  expected_revisions: Partial<Record<ConsumptionQueue, number>>;
  acknowledge_focus_limit?: boolean;
}

export interface ConsumptionQueuePlacementResult {
  queues: Partial<Record<ConsumptionQueue, ConsumptionQueuePayload>>;
  completion_undo?: CompletionUndo;
}

export interface CompletionHistoryItem {
  episode_id: number;
  podcast_id: number;
  podcast_title: string;
  podcast_cover_url: string;
  episode_title: string;
  episode_no: string;
  image_url: string;
  completed_at: string;
  current_status: CompletionHistoryStatus;
  has_transcript?: boolean;
}

export type TranscriptFilterValue = "1" | "0" | null;

export interface CompletionHistoryPayload {
  items: CompletionHistoryItem[];
  total_count: number;
  match_count: number;
  transcribed_count?: number;
  untranscribed_count?: number;
  has_more: boolean;
  next_cursor?: string;
  search_query: string;
}

export interface ConsumptionErrorDetails {
  code?: string;
  message: string;
  status?: number;
  currentCount?: number;
  focusLimit?: number;
}
