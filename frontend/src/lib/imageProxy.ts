/**
 * 图片代理工具函数
 * 用于代理无法直接访问的图片（如 i.typlog.com）
 */

import { getSafeImageSource } from "./imageSourcePolicy";

/**
 * 获取代理后的图片URL
 * @param originalUrl 原始图片URL
 * @returns 代理后的图片URL
 */
export function getProxiedImageUrl(
  originalUrl: string | undefined | null,
): string | undefined {
  return getSafeImageSource(originalUrl);
}

/**
 * 获取有效的封面URL（优先使用自定义封面）
 * @param customCoverUrl 自定义封面URL（用户设置，不会被同步覆盖）
 * @param originalCoverUrl 原始封面URL（来自RSS/PodcastIndex）
 * @returns 有效的封面URL（优先返回自定义封面）
 */
export function getEffectiveCoverUrl(
  customCoverUrl: string | undefined | null,
  originalCoverUrl: string | undefined | null,
): string | undefined {
  // 优先使用自定义封面
  if (customCoverUrl) {
    return customCoverUrl;
  }
  // 否则使用原始封面
  return originalCoverUrl || undefined;
}

type CoverKind = "podcasts" | "episodes" | "collection-items";

export function getStoredCoverSource(
  kind: CoverKind,
  id: number,
  originalUrl?: string | null,
  size?: "small",
): string | undefined {
  const source = originalUrl?.trim();
  if (!source) return undefined;
  if (!/^https?:/i.test(source)) return getSafeImageSource(source);

  // Match the old URL-based cache invalidation without sending the original
  // address in the request. This version is only a cache key.
  let version = 0x811c9dc5;
  for (let index = 0; index < source.length; index++) {
    version = Math.imul(version ^ source.charCodeAt(index), 0x01000193);
  }
  const path = `/images/covers/${kind}/${id}/${(version >>> 0).toString(16).padStart(8, "0")}`;
  return size ? `${path}/${size}` : path;
}

export function getPodcastCoverSource(podcast: {
  id: number;
  cover_url?: string | null;
  custom_cover_url?: string | null;
}) {
  return getStoredCoverSource(
    "podcasts",
    podcast.id,
    getEffectiveCoverUrl(podcast.custom_cover_url?.trim(), podcast.cover_url),
  );
}

export function getEpisodeCoverSource(episode: {
  episode_id: number;
  podcast_id: number;
  image_url?: string | null;
  podcast_cover_url?: string | null;
}) {
  return episode.image_url?.trim()
    ? getStoredCoverSource("episodes", episode.episode_id, episode.image_url)
    : getStoredCoverSource("podcasts", episode.podcast_id, episode.podcast_cover_url);
}
