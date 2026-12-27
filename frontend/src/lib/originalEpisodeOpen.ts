import { sanitizeContentUrl } from "@/lib/imageSourcePolicy";

const XIAOYUZHOU_EPISODE_HOSTS = new Set([
  "www.xiaoyuzhoufm.com",
  "xiaoyuzhoufm.com",
  "web.xiaoyuzhoufm.com",
]);

export function getSafeOriginalUrl(value: string | undefined | null) {
  const safeUrl = sanitizeContentUrl(value);
  if (
    /^https?:\/\//i.test(safeUrl) ||
    (safeUrl.startsWith("/") && !safeUrl.startsWith("//"))
  ) {
    return safeUrl;
  }
  return "";
}

function getXiaoyuzhouAppUrl(parsed: URL) {
  const host = parsed.hostname.replace(/\.$/, "").toLowerCase();
  if (parsed.port || !XIAOYUZHOU_EPISODE_HOSTS.has(host)) {
    return undefined;
  }

  const segments = parsed.pathname.split("/").filter(Boolean);
  if (segments.length === 2 && segments[0] === "episode") {
    return `cosmos://page.cos/episode/${segments[1]}`;
  }
  return undefined;
}

export const ORIGINAL_EPISODE_MISSING_TEXT = "原节目链接暂缺";
export const ORIGINAL_EPISODE_REJECTED_TEXT = "原节目链接不可安全打开";

export type OriginalEpisodeAccess =
  | { state: "openable"; openUrl: string; appUrl?: string }
  | { state: "missing" }
  | { state: "rejected" };

export function originalEpisodeWebLabel(
  access: Extract<OriginalEpisodeAccess, { state: "openable" }>,
) {
  if (access.appUrl) return "在小宇宙打开";
  const url = new URL(access.openUrl);
  const episodeIds = url.searchParams.getAll("i");
  if (
    url.host === "podcasts.apple.com" &&
    /^\/(?:[a-z]{2}\/)?podcast\/(?:[^/]+\/)?id\d+\/?$/.test(url.pathname) &&
    episodeIds.length === 1 &&
    /^\d+$/.test(episodeIds[0])
  ) {
    return "在 Apple 播客打开";
  }
  return "原节目网页";
}

export function originalEpisodeAccessText(access: OriginalEpisodeAccess) {
  if (access.state === "missing") {
    return ORIGINAL_EPISODE_MISSING_TEXT;
  }
  if (access.state === "rejected") {
    return ORIGINAL_EPISODE_REJECTED_TEXT;
  }
  return "";
}

/**
 * The single tri-state open planner shared by every user entry (Inbox,
 * podcast detail, Discovery, reports). Empty or blank values mean the source
 * data has no link (暂缺); a non-empty value that fails real URL parsing, is
 * not an absolute http(s) address with a host, or carries a dangerous scheme
 * is rejected (不可安全打开). Only the openable state may navigate.
 */
export function planOriginalEpisodeAccess(
  value: string | undefined | null,
): OriginalEpisodeAccess {
  const candidate = value?.trim() ?? "";
  if (!candidate) {
    return { state: "missing" };
  }
  const parsed = parseAbsoluteHttpUrl(candidate);
  if (!parsed) {
    return { state: "rejected" };
  }
  return {
    state: "openable",
    openUrl: candidate,
    appUrl: getXiaoyuzhouAppUrl(parsed),
  };
}

function parseAbsoluteHttpUrl(value: string) {
  try {
    if (!/^https?:\/\/[^/\\\s]/i.test(value) || /[\\\r\n\t]/.test(value)) {
      return null;
    }
    const parsed = new URL(value);
    if (
      (parsed.protocol === "http:" || parsed.protocol === "https:") &&
      parsed.hostname !== ""
    ) {
      return parsed;
    }
    return null;
  } catch {
    return null;
  }
}
