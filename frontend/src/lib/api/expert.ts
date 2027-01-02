import { api, handleResponse, inlineApiErrorConfig, type ApiRequestConfig } from "./client";
import type { ApiResponse } from "@/types";

/** 一段可回跳的可靠发言样本。 */
export interface ExpertSpeechSample {
  speaker?: string;
  caution?: string;
  fragment_order: number;
  start_ms: number;
  text: string;
  source_version: string;
}

/** 建档/加出场前的一行预览。 */
export interface ExpertSeedPreview {
  source_version?: string;
  samples_deferred?: boolean;
  revision?: string;
  episode_id: number;
  person_id: number;
  episode_title: string;
  podcast_title: string;
  published_at: string;
  person_name: string;
  aliases?: string[];
  role: string;
  identity_note: string;
  identity_confirmed?: boolean;
  ok: boolean;
  reason?: string;
  confirmed_speech: number;
  pending_speech: number;
  samples?: ExpertSpeechSample[];
  holder?: ExpertRef | null;
}

/** 档案引用。 */
export interface ExpertRef {
  id: number;
  display_name: string;
  affiliation?: string;
}

/** 专家出场有效性状态。 */
export type ExpertAppearanceValidity =
  | "valid"
  | "version_drifted"
  | "attribution_changed"
  | "excluded"
  | "episode_deleted";

/** 详情页的一行出场。 */
export interface ExpertAppearanceView {
  id: number;
  expert_id: number;
  episode_id: number;
  person_id: number;
  person_name: string;
  role: string;
  basis: string;
  status: string;
  added_via: string;
  source_version: string;
  episode_title: string;
  podcast_id: number;
  podcast_title: string;
  published_at: string;
  validity: ExpertAppearanceValidity;
  valid: boolean;
  validity_reason?: string;
  confirmed_speech: number;
  pending_speech: number;
  samples?: ExpertSpeechSample[];
}

/** 档案详情。 */
export interface ExpertDetail {
  id: number;
  display_name: string;
  affiliation: string;
  disambiguation_note: string;
  aliases: string[];
  status: string;
  appearances: ExpertAppearanceView[];
  stats: {
    episode_count: number;
    valid_count: number;
    needs_review_count: number;
    pending_count?: number;
  };
  created_at: string;
  updated_at: string;
}

/** 列表行。 */
export interface ExpertListItem {
  latest_view?: string;
  latest_date?: string;
  topics?: string[];
  review_count?: number;
  valid_count?: number;
  completed_count?: number;
  last_extraction?: string;
  id: number;
  display_name: string;
  affiliation: string;
  disambiguation_note: string;
  aliases: string[];
  status: string;
  episode_count: number;
  created_at: string;
  updated_at: string;
}

export interface ExpertListResult {
  topic_counts?: Record<string,number>;
  items: ExpertListItem[];
  total: number;
}

/** 变更台账行。 */
export interface ExpertOperationView {
  id: number;
  kind: string;
  summary: string;
  created_at: string;
  undone_at?: string | null;
  undoable: boolean;
}

export interface ExpertUndoPreview {
  blocked?: boolean;
  operation?: ExpertOperationView | null;
  effect?: string;
  appearance_ids?: number[];
}

/** 合并预览。 */
export interface ExpertMergePreview {
  target: ExpertRef;
  source: ExpertRef;
  move: ExpertSeedPreview[];
  duplicated: ExpertSeedPreview[];
  aliases: string[];
  name_conflict: boolean;
  source_ops: number;
}

/** 拆分预览。 */
export interface ExpertSplitPreview {
  source: ExpertRef;
  target?: ExpertRef | null;
  new_expert?: { display_name?: string } | null;
  move: ExpertSeedPreview[];
  create_target: boolean;
}

export interface AppearanceSeed {
  pending?: boolean;
  reviewed?: string;
  episode_id: number;
  person_id: number;
}

export interface ExpertCreatePayload {
  display_name?: string;
  affiliation?: string;
  disambiguation_note?: string;
  aliases?: string[];
  appearances: AppearanceSeed[];
  entry?: "single_episode" | "expert_list";
}

export interface ExpertUpdatePayload {
  display_name?: string;
  affiliation?: string;
  disambiguation_note?: string;
  aliases?: string[];
}

export interface ExpertSplitPayload {
  appearance_ids: number[];
  target_expert_id?: number;
  new_expert?: {
    display_name?: string;
    affiliation?: string;
    disambiguation_note?: string;
    aliases?: string[];
  };
}

export interface DiscoveryQuery {
  list_tags?: boolean;
  tags?: number[];
  group_people?: boolean;
  person_id?: number;
  expert_id?: number;
  aliases?: string[];
  query: string;
  mode: "person" | "episode" | "content";
  detail?: "summary" | "full";
  limit?: number;
  skip_total?: boolean;
  podcast_tags: number[];
  episode_tags: number[];
  from: string;
  until: string;
  transcript: string;
  confirmed: string;
  offset: number;
  episodes?: number[];
}

export interface DiscoveryEpisode {
  cover?: string;
  tags?: string[];
  tag_sources?: Record<number,string>;
  match_id?: number;
  appearances?: number;
  id: number;
  podcast_id?: number;
  podcast: string;
  title: string;
  cover_url?: string;
  date: string;
  transcript: boolean;
  people: ExpertSeedPreview[] | null;
  notes?: string;
  speaker?: number;
  hit?: string;
  position?: number;
  source?: string;
  fragment?: number;
}

export interface DiscoveryResult {
  available_tags?: number[];
  items: DiscoveryEpisode[];
  total: number;
  total_known?: boolean;
  has_more?: boolean;
}

export interface IdentityResult {
  status: string;
  reason: string;
  warning: string;
  revision: string;
  samples: ExpertSpeechSample[];
  requests: number;
}

export const expertApi = {
  checkSeed: async (reference: AppearanceSeed, candidate: AppearanceSeed, expertID?: number, signal?: AbortSignal) => {
    const response = await api.post<ApiResponse<IdentityResult>>(
      "/api/v1/experts/check-seed",
      { reference, candidate, expert_id: expertID },
      { ...inlineApiErrorConfig, signal, timeout: 240000 },
    );
    return handleResponse(response);
  },
  discover: async (query: DiscoveryQuery, config?: ApiRequestConfig): Promise<DiscoveryResult> => {
    const response = await api.post<ApiResponse<DiscoveryResult>>(
      "/api/v1/experts/discover", query, config,
    );
    return handleResponse(response);
  },
  list: async (
    params: { picker?: 1; q?: string; topic?: string; status?: string; limit?: number; offset?: number } = {},
    config?: ApiRequestConfig,
  ): Promise<ExpertListResult> => {
    const response = await api.get<ApiResponse<ExpertListResult>>("/api/v1/experts", {
      params,
      ...config,
    });
    return handleResponse(response);
  },

  previewSeeds: async (appearances: AppearanceSeed[], expertID?: number, config?: ApiRequestConfig): Promise<{ previews: ExpertSeedPreview[] }> => {
    const response = await api.post<ApiResponse<{ previews: ExpertSeedPreview[] }>>(
      "/api/v1/experts/preview-seeds",
      { appearances, expert_id: expertID },
      config,
    );
    return handleResponse(response);
  },

  create: async (payload: ExpertCreatePayload, config?: ApiRequestConfig): Promise<ExpertDetail> => {
    const response = await api.post<ApiResponse<ExpertDetail>>("/api/v1/experts", payload, config);
    return handleResponse(response);
  },

  get: async (id: number, config?: ApiRequestConfig): Promise<ExpertDetail> => {
    const response = await api.get<ApiResponse<ExpertDetail>>(`/api/v1/experts/${id}`, {
      headers: { "Cache-Control": "no-cache" },
      ...config,
    });
    return handleResponse(response);
  },

  update: async (id: number, payload: ExpertUpdatePayload): Promise<ExpertDetail> => {
    const response = await api.patch<ApiResponse<ExpertDetail>>(`/api/v1/experts/${id}`, payload);
    return handleResponse(response);
  },

  setStatus: async (id: number, status: "active" | "paused"): Promise<ExpertDetail> => {
    const response = await api.post<ApiResponse<ExpertDetail>>(`/api/v1/experts/${id}/status`, { status });
    return handleResponse(response);
  },

  addAppearances: async (id: number, appearances: AppearanceSeed[]): Promise<ExpertDetail> => {
    const response = await api.post<ApiResponse<ExpertDetail>>(`/api/v1/experts/${id}/appearances`, {
      appearances,
    });
    return handleResponse(response);
  },

  removeAppearance: async (id: number, appearanceId: number, reason = ""): Promise<ExpertDetail> => {
    const response = await api.post<ApiResponse<ExpertDetail>>(
      `/api/v1/experts/${id}/appearances/${appearanceId}/remove`,
      { reason },
    );
    return handleResponse(response);
  },

  mergePreview: async (id: number, sourceExpertId: number): Promise<ExpertMergePreview> => {
    const response = await api.post<ApiResponse<ExpertMergePreview>>(`/api/v1/experts/${id}/merge/preview`, {
      source_expert_id: sourceExpertId,
    });
    return handleResponse(response);
  },

  merge: async (id: number, sourceExpertId: number): Promise<ExpertDetail> => {
    const response = await api.post<ApiResponse<ExpertDetail>>(`/api/v1/experts/${id}/merge`, {
      source_expert_id: sourceExpertId,
    });
    return handleResponse(response);
  },

  splitPreview: async (id: number, payload: ExpertSplitPayload): Promise<ExpertSplitPreview> => {
    const response = await api.post<ApiResponse<ExpertSplitPreview>>(`/api/v1/experts/${id}/split/preview`, payload);
    return handleResponse(response);
  },

  split: async (id: number, payload: ExpertSplitPayload): Promise<ExpertDetail> => {
    const response = await api.post<ApiResponse<ExpertDetail>>(`/api/v1/experts/${id}/split`, payload);
    return handleResponse(response);
  },

  operations: async (id: number): Promise<{ operations: ExpertOperationView[] }> => {
    const response = await api.get<ApiResponse<{ operations: ExpertOperationView[] }>>(
      `/api/v1/experts/${id}/operations`,
    );
    return handleResponse(response);
  },

  undoPreview: async (id: number): Promise<ExpertUndoPreview> => {
    const response = await api.post<ApiResponse<ExpertUndoPreview>>(`/api/v1/experts/${id}/undo/preview`, {}, inlineApiErrorConfig);
    return handleResponse(response);
  },

  undo: async (id: number, operationID: number): Promise<ExpertDetail | null> => {
    const response = await api.post<ApiResponse<ExpertDetail | null>>(`/api/v1/experts/${id}/undo`, { operation_id: operationID }, inlineApiErrorConfig);
    return handleResponse(response);
  },

  delete: async (id: number): Promise<void> => {
    await api.delete(`/api/v1/experts/${id}`);
  },

  byPerson: async (personId: number, episodeId?: number): Promise<ExpertRef | null> => {
    const response = await api.get<ApiResponse<{ expert: ExpertRef | null }>>(
      `/api/v1/experts/by-person/${personId}`,
      { params: episodeId ? { episode_id: episodeId } : undefined },
    );
    const data = handleResponse(response);
    return data.expert ?? null;
  },
};

/** 观点时间线（#769）。 */
export interface ExpertStatementView {
  id: number;
  expert_id: number;
  episode_id: number;
  person_id: number;
  source_version: string;
  topic: string;
  kind: string;
  statement: string;
  conditions: string;
  quote: string;
  fragment_orders: number[];
  start_ms: number;
  published_at: string;
  status: string;
  withdrawn_reason?: string;
  extraction_version: string;
  valid: boolean;
  relation_label?: string;
}

export interface ExpertTopicTimeline {
  topic: string;
  statements: ExpertStatementView[];
}

export interface ExpertCareerView {
  source_version?: string;
  fragment_order?: number;
  id: number;
  title: string;
  org: string;
  period_start: string;
  period_end: string;
  precision: string;
  source_note: string;
  episode_id: number;
  status: string;
}

export interface ExpertExtractionView {
  expert_id: number;
  episode_id: number;
  person_id: number;
  person_name: string;
  episode_title: string;
  podcast_title: string;
  source_version: string;
  status: string;
  attempts: number;
  last_error?: string;
  stale: boolean;
  statement_count: number;
}

export interface ExpertTimelineDetail {
  expert_id: number;
  topics: ExpertTopicTimeline[];
  career: ExpertCareerView[];
  extractions: ExpertExtractionView[];
  needs_recompute: number;
}

/** 观点类别展示标签。 */
export const EXPERT_STATEMENT_KINDS: Record<string, string> = {
  viewpoint: "观点",
  condition: "条件",
  negation: "否定",
  hypothesis: "假设",
  question: "提问",
  paraphrase: "转述",
  quote: "引用",
};

export const timelineApi = {
  get: async (id: number): Promise<ExpertTimelineDetail> => {
    const response = await api.get<ApiResponse<ExpertTimelineDetail>>(`/api/v1/experts/${id}/timeline`, {
      headers: { "Cache-Control": "no-cache" },
    });
    return handleResponse(response);
  },

  extract: async (id: number, episodeId: number): Promise<ExpertDetail> => {
    const response = await api.post<ApiResponse<ExpertDetail>>(`/api/v1/experts/${id}/extract`, {
      episode_id: episodeId,
    }, { timeout: 240000 });
    return handleResponse(response);
  },

  rebuild: async (id: number): Promise<ExpertTimelineDetail> => {
    const response = await api.post<ApiResponse<ExpertTimelineDetail>>(`/api/v1/experts/${id}/rebuild`, {}, { timeout: 240000 });
    return handleResponse(response);
  },

  withdraw: async (id: number, statementId: number, reason = ""): Promise<ExpertTimelineDetail> => {
    const response = await api.post<ApiResponse<ExpertTimelineDetail>>(
      `/api/v1/experts/${id}/statements/${statementId}/withdraw`,
      { reason },
    );
    return handleResponse(response);
  },

  restore: async (id: number, statementId: number): Promise<ExpertTimelineDetail> => {
    const response = await api.post<ApiResponse<ExpertTimelineDetail>>(
      `/api/v1/experts/${id}/statements/${statementId}/restore`,
      {},
    );
    return handleResponse(response);
  },
};
