import useSWR from "swr";
import { tagApi } from "@/lib/api/tag";
import { inlineApiErrorConfig } from "@/lib/api/client";
import { swrConfig, cacheStrategies } from "@/lib/swrConfig";

// ============ 标签列表 Hook ============

export function useTags() {
  const { data, error, isLoading, mutate } = useSWR(
    "/api/v1/tags",
    // 重新验证时绕过浏览器的旧标签列表，保留 SWR 的请求去重。
    () => tagApi.list({
      ...inlineApiErrorConfig,
      headers: { "Cache-Control": "no-cache" },
    }),
    { ...swrConfig, ...cacheStrategies.tags }
  );

  return {
    tags: data ?? [],
    isLoading,
    isError: !!error,
    error,
    mutate,
  };
}
