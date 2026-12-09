import { api } from "./client";
import { handleResponse, handleVoidResponse, type ApiRequestConfig } from "./client";
import type { ApiResponse, Tag } from "@/types";

export const tagApi = {
  // 获取所有标签
  list: async (config?: ApiRequestConfig): Promise<Tag[]> => {
    const response = await api.get<ApiResponse<Tag[]>>("/api/v1/tags", config);
    return handleResponse(response);
  },

  // 获取单个标签详情
  get: async (id: number): Promise<Tag> => {
    const response = await api.get<ApiResponse<Tag>>(`/api/v1/tags/${id}`, {
      headers: { "Cache-Control": "no-cache" },
    });
    return handleResponse(response);
  },

  // 创建标签
  create: async (data: { name: string; color?: string }, config?: ApiRequestConfig): Promise<Tag> => {
    const response = await api.post<ApiResponse<Tag>>("/api/v1/tags", data, config);
    return handleResponse(response);
  },

  // 更新标签
  update: async (id: number, data: { name?: string; color?: string }): Promise<Tag> => {
    const response = await api.put<ApiResponse<Tag>>(
      `/api/v1/tags/${id}`,
      data,
    );
    return handleResponse(response);
  },

  // 删除标签
  delete: async (id: number, config?: ApiRequestConfig): Promise<void> => {
    const response = await api.delete<ApiResponse<void>>(`/api/v1/tags/${id}`, config);
    handleVoidResponse(response);
  },
};
