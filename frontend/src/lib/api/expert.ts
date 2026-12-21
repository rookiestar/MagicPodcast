import { api } from "./client";
import { handleResponse, type ApiRequestConfig } from "./client";
import type { ApiResponse } from "@/types";

/** 一段可回跳的可靠发言样本。 */
export interface ExpertSpeechSample {
  fragment_order: number;
  start_ms: number;
  text: string;
  source_version: string;
}

/** 建档/加出场前的一行预览。 */
export interface ExpertSeedPreview {
  episode_id: number;
  person_id: number;
  episode_title: string;
  podcast_title: string;
  published_at: string;
  person_name: string;
  role: string;
  identity_note: string;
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
  };
  created_at: string;
  updated_at: string;
}

/** 列表行。 */
export interface ExpertListItem {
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

export const expertApi = {
  list: async (
    params: { q?: string; status?: string; limit?: number; offset?: number } = {},
    config?: ApiRequestConfig,
  ): Promise<ExpertListResult> => {
    const response = await api.get<ApiResponse<ExpertListResult>>("/api/v1/experts", {
      params,
      ...config,
    });
    return handleResponse(response);
  },

  previewSeeds: async (appearances: AppearanceSeed[], config?: ApiRequestConfig): Promise<{ previews: ExpertSeedPreview[] }> => {
    const response = await api.post<ApiResponse<{ previews: ExpertSeedPreview[] }>>(
      "/api/v1/experts/preview-seeds",
      { appearances },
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
    const response = await api.post<ApiResponse<ExpertUndoPreview>>(`/api/v1/experts/${id}/undo/preview`, {});
    return handleResponse(response);
  },

  undo: async (id: number): Promise<ExpertDetail> => {
    const response = await api.post<ApiResponse<ExpertDetail>>(`/api/v1/experts/${id}/undo`, {});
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
