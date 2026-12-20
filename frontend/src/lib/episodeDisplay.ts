import { getSafeOriginalUrl } from "@/lib/originalEpisodeOpen";
import type { Episode } from "@/types";

export function formatEpisodeDuration(seconds?: number | null) {
  if (!seconds || seconds <= 0) {
    return null;
  }

  const totalSeconds = Math.floor(seconds);
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const remainingSeconds = totalSeconds % 60;

  const parts: string[] = [];

  if (hours > 0) {
    parts.push(`${hours}小时`);
  }

  if (minutes > 0) {
    parts.push(`${minutes}分`);
  }

  if (remainingSeconds > 0 || parts.length === 0) {
    parts.push(`${remainingSeconds}秒`);
  }

  return parts.join("");
}

export function formatEpisodeNumber(value?: string | null) {
  const normalized = value?.trim() ?? "";
  if (!normalized) return null;

  if (/^s\d{1,3}e\d{1,4}$/i.test(normalized)) {
    return normalized.toUpperCase();
  }

  const numeric = normalized.match(
    /^(?:#|e(?:pisode)?|ep|vol(?:ume)?)[ ._-]*(\d{1,4})$/i,
  );
  if (numeric) return `#${numeric[1]}`;
  if (/^\d{1,4}$/.test(normalized)) return `#${normalized}`;
  if (/^\d+$/.test(normalized)) return null;

  return normalized;
}

export function formatEpisodeFileSize(bytes?: number | null) {
  if (!bytes || bytes <= 0) {
    return null;
  }

  const mb = bytes / (1024 * 1024);
  return `${mb.toFixed(1)} MB`;
}

export function shouldShowEpisodeTitleLink(link?: string | null) {
  return Boolean(link);
}

export function shouldShowEpisodePlayButton(mediumUrl?: string | null) {
  return Boolean(mediumUrl);
}

export function shouldShowEpisodeShowNotes(
  showNotes?: string | null,
  hasShowNotes?: boolean,
) {
  return hasShowNotes ?? Boolean(showNotes);
}

export type EpisodeVideoAction =
  | { show: false }
  | { show: true; href: string };

export function planEpisodeVideoAction(
  videoAvailability: string | undefined | null,
  openUrl: string | undefined | null,
): EpisodeVideoAction {
  if (videoAvailability !== "available") {
    return { show: false };
  }
  const href = getSafeOriginalUrl(openUrl);
  if (!href) {
    return { show: false };
  }
  return { show: true, href };
}

export function formatPlaybackTime(seconds: number, unknown = false) {
  if (!Number.isFinite(seconds) || seconds < 0 || unknown) return "--:--";
  const wholeSeconds = Math.floor(seconds);
  const hours = Math.floor(wholeSeconds / 3600);
  const minutes = Math.floor((wholeSeconds % 3600) / 60);
  const remainder = wholeSeconds % 60;
  if (hours > 0) {
    return `${hours}:${String(minutes).padStart(2, "0")}:${String(
      remainder,
    ).padStart(2, "0")}`;
  }
  return `${String(minutes).padStart(2, "0")}:${String(remainder).padStart(
    2,
    "0",
  )}`;
}
