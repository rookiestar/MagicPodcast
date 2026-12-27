import { api, handleResponse, inlineApiErrorConfig } from "./client";
import type { ApiResponse } from "@/types";
import type {
  EpisodeArtifactSet,
  ArtifactContentKind,
  ArtifactContent,
  AudioRecoveryEnqueueResult,
  EpisodeAudioAsset,
  FeishuRetryResolution,
  ProcessingErrorDetails,
  ProcessingRun,
  ProcessingRunDetail,
  ProcessingScheduleStatus,
  ProcessingStartResult,
} from "@/types/processing";

interface AxiosLikeError {
  message?: string;
  response?: {
    status?: number;
    data?: {
      error?: {
        code?: string;
        message?: string;
      };
    };
  };
}

export function getProcessingErrorDetails(
  error: unknown,
): ProcessingErrorDetails {
  const candidate =
    error && typeof error === "object" ? (error as AxiosLikeError) : undefined;
  return {
    code: candidate?.response?.data?.error?.code,
    message:
      candidate?.response?.data?.error?.message ||
      candidate?.message ||
      "加工请求失败，请稍后重试",
    status: candidate?.response?.status,
  };
}

export const processingApi = {
  getEpisodeArtifact: async (episodeId: number, artifactId: number): Promise<EpisodeArtifactSet> => {
    const response = await api.get<ApiResponse<EpisodeArtifactSet>>(`/api/v1/episodes/${episodeId}/artifact-sets/${artifactId}`, inlineApiErrorConfig);
    return handleResponse(response);
  },
  listEpisodeRuns: async (episodeId: number): Promise<ProcessingRun[]> => {
    const response = await api.get<ApiResponse<ProcessingRun[]>>(
      `/api/v1/episodes/${episodeId}/processing-runs`,
      inlineApiErrorConfig,
    );
    return handleResponse(response);
  },

  start: async (
    episodeId: number,
    force = false,
  ): Promise<ProcessingStartResult> => {
    const response = await api.post<ApiResponse<ProcessingStartResult>>(
      `/api/v1/episodes/${episodeId}/processing-runs`,
      { force },
    );
    return handleResponse(response);
  },

  getRun: async (runId: number): Promise<ProcessingRunDetail> => {
    const response = await api.get<ApiResponse<ProcessingRunDetail>>(
      `/api/v1/processing-runs/${runId}`,
      inlineApiErrorConfig,
    );
    return handleResponse(response);
  },

  getLatestAudio: async (episodeId: number): Promise<EpisodeAudioAsset> => {
    const response = await api.get<ApiResponse<EpisodeAudioAsset>>(
      `/api/v1/episodes/${episodeId}/audio-assets/latest`,
      inlineApiErrorConfig,
    );
    return handleResponse(response);
  },

  getScheduleStatus: async (): Promise<ProcessingScheduleStatus> => {
    const response = await api.get<ApiResponse<ProcessingScheduleStatus>>(
      "/api/v1/processing-schedule",
      inlineApiErrorConfig,
    );
    return handleResponse(response);
  },

  cancel: async (runId: number): Promise<ProcessingRun> => {
    const response = await api.post<ApiResponse<ProcessingRun>>(
      `/api/v1/processing-runs/${runId}/cancel`,
    );
    return handleResponse(response);
  },

  retry: async (runId: number, recovery?: FeishuRetryResolution): Promise<ProcessingStartResult> => {
    const response = await api.post<ApiResponse<ProcessingStartResult>>(
      `/api/v1/processing-runs/${runId}/retry`,
      recovery ? { recovery } : undefined,
      recovery ? inlineApiErrorConfig : undefined,
    );
    return handleResponse(response);
  },

  getArtifactContent: async (
    artifactSetId: number,
    kind: ArtifactContentKind,
  ): Promise<ArtifactContent> => {
    const response = await api.get<ApiResponse<ArtifactContent>>(
      `/api/v1/artifact-sets/${artifactSetId}/${kind}`,
      inlineApiErrorConfig,
    );
    return handleResponse(response);
  },

  downloadAudio: async (artifactSetId: number) => {
    const response = await api.post<ApiResponse<{queued: boolean}>>(
      `/api/v1/artifact-sets/${artifactSetId}/audio/download`,
    );
    return handleResponse(response);
  },

  recoverAudio: async (
    artifactSetId: number,
  ): Promise<AudioRecoveryEnqueueResult> => {
    const response = await api.post<ApiResponse<AudioRecoveryEnqueueResult>>(
      `/api/v1/artifact-sets/${artifactSetId}/audio/recovery`,
    );
    return handleResponse(response);
  },
};
