import { useCallback, useEffect, useRef, useState, type CSSProperties } from "react";
import { IconHeadphones } from "@tabler/icons-react";
import PlainImage from "@/components/ui/PlainImage";
import type { CollectionCoverPriority } from "./useCollectionCoverStatus";
import type { CollectionCoverCollage } from "@/types/collection";

const seenImages = new Set<string>();
const SEEN_IMAGE_LIMIT = 400;
const IMAGE_RETRY_LIMIT = 2;

function CollageImage({ url, priority, onUnavailable }: {
  url: string;
  priority?: CollectionCoverPriority;
  onUnavailable: (url: string) => void;
}) {
  const [display, setDisplay] = useState<"pending" | "instant" | "fade">("pending");
  const [attempt, setAttempt] = useState(0);
  const [failed, setFailed] = useState(false);
  const [started, setStarted] = useState(priority !== undefined);
  const shouldStart = started || priority !== undefined;
  useEffect(() => {
    if (priority !== undefined) setStarted(true);
  }, [priority]);
  const timer = useRef<ReturnType<typeof setTimeout>>();
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      clearTimeout(timer.current);
    };
  }, []);

  const show = useCallback(async (image: HTMLImageElement) => {
    try {
      await image.decode();
    } catch {
      if (!image.naturalWidth) return;
    }
    if (!mounted.current || !image.isConnected || !image.naturalWidth) return;
    const lastRequest = performance.getEntriesByName(image.currentSrc || image.src)
      .at(-1) as PerformanceResourceTiming | undefined;
    const cached = seenImages.has(url) || lastRequest?.transferSize === 0;
    if (seenImages.size >= SEEN_IMAGE_LIMIT) {
      const oldest = seenImages.values().next().value;
      if (oldest) seenImages.delete(oldest);
    }
    seenImages.add(url);
    setDisplay((previous) => previous === "pending" ? (cached ? "instant" : "fade") : previous);
  }, [url]);

  const syncCompletedImage = useCallback((image: HTMLImageElement | null) => {
    if (image?.complete && image.naturalWidth) void show(image);
  }, [show]);

  if (failed || !shouldStart) return null;
  return (
    <PlainImage
      key={attempt}
      ref={syncCompletedImage}
      src={url}
      alt=""
      loading={priority === "visible" ? "eager" : "lazy"}
      fetchPriority={priority === "visible" ? "high" : "low"}
      className={`collection-collage-image ${display !== "pending" ? "is-visible" : ""} ${display === "fade" ? "is-animated" : ""}`}
      onLoad={(event) => void show(event.currentTarget)}
      onError={() => {
        if (attempt >= IMAGE_RETRY_LIMIT) {
          setFailed(true);
          onUnavailable(url);
          return;
        }
        clearTimeout(timer.current);
        timer.current = setTimeout(() => setAttempt(attempt + 1), 500 * (attempt + 1));
      }}
    />
  );
}

export default function CollectionCardCover({ id, cover, priority, onUnavailable }: {
  id: number;
  cover: CollectionCoverCollage;
  onUnavailable: (url: string) => void;
  priority?: CollectionCoverPriority;
}) {
  const empty = cover.state === "empty";
  const cells = cover.cell_count ?? cover.colors?.length ?? 1;
  return (
    <div className="collection-card-covers" data-collection-cover={id} aria-hidden="true">
      <div className="collection-collage" data-cover-empty={empty || undefined}>
        {empty ? <IconHeadphones size="42%" stroke={1.2} /> : (
          <div className="collection-collage-preview" data-cover-preview={cover.colors?.some(Boolean) || undefined}>
            {Array.from({ length: cells }, (_, index) => (
              <span key={index} style={{ "--cover-color": cover.colors?.[index] || undefined } as CSSProperties} />
            ))}
          </div>
        )}
        {cover.url && <CollageImage key={cover.url} url={cover.url} priority={priority} onUnavailable={onUnavailable} />}
      </div>
    </div>
  );
}
