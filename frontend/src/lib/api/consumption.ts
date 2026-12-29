import { notifyDiscoveryChange } from "@/lib/discoveryUpdates";
import {
  api,
  handleResponse,
  inlineApiErrorConfig,
  type ApiRequestConfig,
} from "./client";
import { mutate } from "swr";
import type { ApiResponse } from "@/types";
import type {
  CompletionHistoryPayload,
  TranscriptFilterValue,
  ConsumptionErrorDetails,
  ConsumptionItem,
  ConsumptionQueue,
  ConsumptionQueuePlacementRequest,
  ConsumptionQueuePlacementResult,
  ConsumptionQueuePayload,
  ConsumptionSummary,
} from "@/types/consumption";

interface ConsumptionApiErrorPayload {
  success?: boolean;
  error?: {
    code?: string;
    message?: string;
    current_count?: number;
    focus_limit?: number;
  };
}

interface AxiosLikeError {
  message?: string;
  response?: {
    status?: number;
    data?: ConsumptionApiErrorPayload;
  };
}

export const FOCUS_CONFIRMATION_ERROR = "FOCUS_LIMIT_CONFIRMATION_REQUIRED";
export const QUEUE_ORDER_CONFLICT = "QUEUE_ORDER_CONFLICT";
export const COMPLETION_UNDO_CONFLICT = "COMPLETION_UNDO_CONFLICT";
export const COMPLETION_UNDO_EXPIRED = "COMPLETION_UNDO_EXPIRED";
export const CONSUMPTION_SUMMARY_KEY = "/api/v1/consumption/summary";

export function revalidateConsumptionSummary() {
  return mutate(CONSUMPTION_SUMMARY_KEY);
}

export function getConsumptionErrorDetails(
  error: unknown,
): ConsumptionErrorDetails {
  const candidate =
    error && typeof error === "object" ? (error as AxiosLikeError) : undefined;
  const payload = candidate?.response?.data?.error;

  return {
    code: payload?.code,
    message:
      payload?.message ||
      candidate?.message ||
      (typeof error === "string" ? error : "请求失败，请稍后重试"),
    status: candidate?.response?.status,
    currentCount: payload?.current_count,
    focusLimit: payload?.focus_limit,
  };
}

export function requiresFocusConfirmation(error: unknown) {
  return getConsumptionErrorDetails(error).code === FOCUS_CONFIRMATION_ERROR;
}

export function isQueueOrderConflict(error: unknown) {
  return getConsumptionErrorDetails(error).code === QUEUE_ORDER_CONFLICT;
}

export function isCompletionUndoConflict(error: unknown) {
  return getConsumptionErrorDetails(error).code === COMPLETION_UNDO_CONFLICT;
}

export function isCompletionUndoExpired(error: unknown) {
  return getConsumptionErrorDetails(error).code === COMPLETION_UNDO_EXPIRED;
}

export const consumptionApi = {
  getSummary: async (): Promise<ConsumptionSummary> => {
    const response = await api.get<ApiResponse<ConsumptionSummary>>(
      CONSUMPTION_SUMMARY_KEY,
    );
    return handleResponse(response);
  },

  listQueue: async (
    queue: ConsumptionQueue,
  ): Promise<ConsumptionQueuePayload> => {
    const response = await api.get<ApiResponse<ConsumptionQueuePayload>>(
      `/api/v1/consumption/queues/${queue}?view=summary`,
    );
    return handleResponse(response);
  },

  listCompletionHistory: async (
    options: {
      query?: string;
      transcript?: TranscriptFilterValue;
      cursor?: string;
      limit?: number;
    } = {},
  ): Promise<CompletionHistoryPayload> => {
    const params = new URLSearchParams();
    const query = options.query?.trim();
    if (query) params.set("q", query);
    if (options.transcript) params.set("transcript", options.transcript);
    if (options.cursor) params.set("cursor", options.cursor);
    if (options.limit) params.set("limit", String(options.limit));
    const suffix = params.size > 0 ? `?${params.toString()}` : "";
    const response = await api.get<ApiResponse<CompletionHistoryPayload>>(
      `/api/v1/consumption/completions${suffix}`,
    );
    return handleResponse(response);
  },

  getItem: async (episodeId: number): Promise<ConsumptionItem> => {
    const response = await api.get<ApiResponse<ConsumptionItem>>(
      `/api/v1/consumption/episodes/${episodeId}`,
    );
    return handleResponse(response);
  },

  setQueue: async (
    episodeId: number,
    queueState: ConsumptionQueue,
    options: { acknowledgeFocusLimit?: boolean; changeSender?: BroadcastChannel } &
      Pick<ApiRequestConfig, "errorPresentation"> = {},
  ): Promise<ConsumptionItem> => {
    const requestConfig: ApiRequestConfig = {
      errorPresentation: options.errorPresentation,
    };
    const response = await api.put<ApiResponse<ConsumptionItem>>(
      `/api/v1/consumption/episodes/${episodeId}/queue`,
      {
        queue_state: queueState,
        acknowledge_focus_limit: options.acknowledgeFocusLimit ?? false,
      },
      requestConfig,
    );
    const item = handleResponse(response);
    notifyDiscoveryChange(options.changeSender);
    void revalidateConsumptionSummary();
    return item;
  },

  placeQueue: async (
    episodeId: number,
    request: ConsumptionQueuePlacementRequest,
  ): Promise<ConsumptionQueuePlacementResult> => {
    const response = await api.put<ApiResponse<ConsumptionQueuePlacementResult>>(
      `/api/v1/consumption/episodes/${episodeId}/placement`,
      request,
      inlineApiErrorConfig,
    );
    const result = handleResponse(response);
    notifyDiscoveryChange();
    void revalidateConsumptionSummary();
    return result;
  },

  undoCompletion: async (
    episodeId: number,
    token: string,
  ): Promise<ConsumptionQueuePlacementResult> => {
    const response = await api.post<ApiResponse<ConsumptionQueuePlacementResult>>(
      `/api/v1/consumption/episodes/${episodeId}/completion/undo`,
      { token },
      inlineApiErrorConfig,
    );
    const result = handleResponse(response);
    notifyDiscoveryChange();
    void revalidateConsumptionSummary();
    return result;
  },

  clearQueue: async (episodeId: number): Promise<ConsumptionItem> => {
    const response = await api.delete<ApiResponse<ConsumptionItem>>(
      `/api/v1/consumption/episodes/${episodeId}/queue`,
    );
    const item = handleResponse(response);
    notifyDiscoveryChange();
    void revalidateConsumptionSummary();
    return item;
  },

  markRead: async (episodeId: number): Promise<ConsumptionItem> => {
    const response = await api.post<ApiResponse<ConsumptionItem>>(
      `/api/v1/consumption/episodes/${episodeId}/read`,
    );
    const item = handleResponse(response);
    notifyDiscoveryChange();
    return item;
  },

  markInProgress: async (episodeId: number): Promise<ConsumptionItem> => {
    const response = await api.post<ApiResponse<ConsumptionItem>>(
      `/api/v1/consumption/episodes/${episodeId}/in-progress`,
    );
    const item = handleResponse(response);
    notifyDiscoveryChange();
    return item;
  },
};
