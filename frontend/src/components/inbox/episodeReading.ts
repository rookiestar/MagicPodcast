import type {
  ArtifactContent,
  MinutesChapter,
  MinutesInlineImage,
  MinutesLink,
  MinutesQuote,
  MinutesVisualItem,
} from "@/types/processing";

type Source = NonNullable<ArtifactContent["minute_sources"]>[number];
export type EpisodeTopic = NonNullable<ArtifactContent["topics"]>[number];

export function hasEpisodeReading(content?: ArtifactContent) {
  return Boolean(content?.episode_summary?.trim() || content?.minute_sources?.length || content?.topics?.length);
}

// The audio overlap is at most 15 seconds. A repeated title alone is not evidence
// of a duplicate when its time window, wording or surrounding topic differs.
export function readingChapters(chapters?: MinutesChapter[]) {
  if (!chapters?.length) return chapters;
  const sorted = [...chapters].sort((a, b) => a.start_ms - b.start_ms);
  const result: MinutesChapter[] = [];
  for (const current of sorted) {
    const previous = result.at(-1);
    if (previous && previous.title.trim() === current.title.trim() &&
        (previous.summary ?? "").trim() === (current.summary ?? "").trim() &&
        (previous.start_ms === current.start_ms ||
          (current.start_ms - previous.start_ms <= 15_000 &&
           previous.end_ms !== undefined && previous.end_ms > current.start_ms))) {
      if (current.end_ms !== undefined && current.end_ms > (previous.end_ms ?? 0)) {
        result[result.length - 1] = { ...previous, end_ms: current.end_ms };
      }
    } else {
      result.push(current);
    }
  }
  return result;
}

export function readingMaterials(sources: Source[], isSafeLink: (raw: string) => boolean) {
  const quotes: MinutesQuote[] = [];
  const links = new Map<string, MinutesLink>();
  let lastSource: Source | undefined;
  for (const source of sources) {
    // Quotes have no individual timestamps. Match only across overlapping
    // neighbouring sources with the same independent annotation, one for one.
    const candidates = lastSource && lastSource.end_ms > source.start_ms
      ? [...(lastSource.quotes ?? [])] : [];
    for (const item of source.quotes ?? []) {
      const duplicate = candidates.findIndex(other =>
        other.quote.trim() === item.quote.trim() && item.explanation?.trim() &&
        item.explanation.trim() === other.explanation?.trim());
      if (duplicate < 0) quotes.push(item);
      else candidates.splice(duplicate, 1);
    }
    for (const link of source.links ?? []) {
      if (!isSafeLink(link.url)) continue;
      const target = new URL(link.url).href;
      if (!links.has(target)) links.set(target, link);
    }
    lastSource = source;
  }
  return { quotes, links: [...links.values()] };
}

export function readingVisual(item: MinutesVisualItem, safeLabel: (text: string) => string): MinutesVisualItem {
  const label = (text?: string) =>
    text && !/(?:meetgraph|\.(?:png|webp|jpe?g|svg|gif|avif)\b|https?:|[\\/]|(?:boxcn|obcn|wbcn|doxcn|docx_)[\w-]{4,}|[\da-f]{32})/i.test(text)
      ? safeLabel(text.trim()) : "";
  const summary = label(item.summary);
  const alt = label(item.alt) || summary ||
    (item.type === "whiteboard" ? "飞书智能纪要画板" : "飞书智能纪要图片");
  return { ...item, alt, summary };
}

export function placeReadingImages(
  images: MinutesVisualItem[], inline: MinutesInlineImage[], paragraphs: string[],
) {
  const seen = new Set<string>();
  const placed = new Map<number, MinutesVisualItem[]>();
  const gallery: MinutesVisualItem[] = [];
  for (const image of images) {
    if (image.type === "whiteboard" || image.alt === "飞书智能纪要画板") continue;
    const key = /^[a-f0-9]{64}$/i.test(image.sha256) ? image.sha256.toLowerCase() : image.media_id;
    if (seen.has(key)) continue;
    seen.add(key);
    const anchor = inline.find(item => item.media_id === image.media_id && item.section === "summary")?.anchor_text?.trim()
      || image.summary;
    const matches = anchor && anchor.length >= 4
      ? paragraphs.flatMap((text, index) => text.includes(anchor) ? [index] : []) : [];
    if (matches.length === 1) {
      const index = matches[0];
      placed.set(index, [...(placed.get(index) ?? []), image]);
    } else {
      gallery.push(image);
    }
  }
  return { placed, gallery };
}
