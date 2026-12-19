import { api, inlineApiErrorConfig } from "./client";

// #603 T5：持久同步批量任务的客户端。启动入口（POST /sync/subscriptions）
// 快速返回任务标识；这里负责查询最近批次、逐档进度与取消/重试。

export type SyncBatchTaskStatus =
  | "queued"
  | "running"
  | "cancelling"
  | "cancelled"
  | "partial"
  | "failed"
  | "completed";

export interface SyncBatchPodcastProgress {
  id: number;
  title: string;
  status: "pending" | "done" | "no_update" | "failed" | "skipped" | "restricted";
  created?: number;
  updated?: number;
  unchanged?: number;
  conflicts?: number;
  skipped?: number;
  errors?: number;
  detail?: string;
}

export interface SyncBatchTask {
  id: number;
  kind: string;
  status: SyncBatchTaskStatus;
  trigger: string;
  business_status?: string;
  total_podcasts: number;
  success_podcasts: number;
  failed_podcasts: number;
  skipped_podcasts: number;
  no_update_podcasts: number;
  pending_podcasts: number;
  created_episodes: number;
  updated_episodes: number;
  unchanged_episodes?: number;
  conflict_episodes?: number;
  episode_errors?: number;
  podcast_progress: SyncBatchPodcastProgress[];
  error_message?: string;
  cancel_requested?: boolean;
  created_at?: string;
  started_at?: string | null;
  finished_at?: string | null;
}

function unwrapTask(payload: unknown): SyncBatchTask {
  const body = payload as { data?: { task?: SyncBatchTask }; task?: SyncBatchTask };
  const task = body?.data?.task ?? body?.task;
  if (!task) throw new Error("同步批量任务响应缺少任务数据");
  return { ...task, podcast_progress: task.podcast_progress ?? [] };
}

export const syncBatchApi = {
  // #700：「尚无同步批量任务」（404）是首次进入 /sync 的常态，不是错误。
  // 错误呈现改为 inline：命中 404 时静默返回 null（视为无任务）；
  // 其余失败照常抛出，由面板区分「无任务」与「读取失败」（后者给重试），
  // 不再触发全局「网络错误」toast。
  latest: async (): Promise<SyncBatchTask | null> => {
    try {
      const response = await api.get("/api/v1/sync/batch/latest", inlineApiErrorConfig);
      return unwrapTask(response.data);
    } catch (error) {
      if (isNotFound(error)) return null;
      throw error;
    }
  },

  get: async (taskId: number): Promise<SyncBatchTask> => {
    const response = await api.get(`/api/v1/sync/batch/${taskId}`);
    return unwrapTask(response.data);
  },

  cancel: async (taskId: number): Promise<SyncBatchTask> => {
    const response = await api.post(
      `/api/v1/sync/batch/${taskId}/cancel`,
      { confirmation_text: "CANCEL SYNC" },
      { headers: { "X-MagicPodcast-Confirmation": "CANCEL SYNC" } },
    );
    return unwrapTask(response.data);
  },

  retry: async (taskId: number): Promise<SyncBatchTask> => {
    const response = await api.post(
      `/api/v1/sync/batch/${taskId}/retry`,
      { confirmation_text: "RETRY SYNC" },
      { headers: { "X-MagicPodcast-Confirmation": "RETRY SYNC" } },
    );
    return unwrapTask(response.data);
  },
};

function isNotFound(error: unknown): boolean {
  const status = (error as { response?: { status?: number } })?.response?.status;
  return status === 404;
}

// #605 T7：补录候选预览（只读）。claimed=源站报告集数（0 表示未知），
// actual=库内活跃单集。
export interface BackfillPreviewEntry {
  id: number;
  title: string;
  claimed: number;
  actual: number;
  estimated_new: number;
  bucket: "missing" | "partial" | "complete" | "unknown";
  feed_url_valid: boolean;
  fetch_error_count: number;
  history_status?: string;
}

export interface BackfillStartResult {
  created: number;
  reused: number;
  rejected: number;
  // #700：逐档结果明细（旧后端可能不返回，保持可选向后兼容）。
  // outcome：created 新建 / reused 复用进行中任务 / not_found 已取消关注
  // / error 启动失败。
  results?: Array<{
    podcast_id: number;
    outcome: "created" | "reused" | "not_found" | "error";
    task_id?: number;
  }>;
}

export const backfillApi = {
  preview: async (): Promise<BackfillPreviewEntry[]> => {
    const response = await api.get("/api/v1/sync/backfill/preview");
    const body = response.data as { data?: { entries?: BackfillPreviewEntry[] } };
    return body?.data?.entries ?? [];
  },

  // 一次请求启动全部所选节目：逐档请求会被同步操作限流拒绝。
  start: async (podcastIds: number[]): Promise<BackfillStartResult> => {
    const response = await api.post(
      "/api/v1/sync/backfill",
      { podcast_ids: podcastIds },
      { headers: { "X-MagicPodcast-Confirmation": "BACKFILL HISTORY" } },
    );
    const body = response.data as { data?: Partial<BackfillStartResult> };
    return {
      created: body?.data?.created ?? 0,
      reused: body?.data?.reused ?? 0,
      rejected: body?.data?.rejected ?? 0,
      results: body?.data?.results,
    };
  },
};
