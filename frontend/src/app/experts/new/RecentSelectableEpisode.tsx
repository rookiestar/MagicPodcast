import { useEffect, useState } from "react";
import { expertApi, type DiscoveryEpisode, type DiscoveryQuery } from "@/lib/api/expert";
import { getApiErrorMessage } from "@/lib/api/errorHandler";

type Props = {
  query: DiscoveryQuery;
  target?: number;
  page: DiscoveryEpisode[];
  programs: DiscoveryEpisode[];
  checking: boolean;
  canSelect: (item: DiscoveryEpisode) => boolean;
  onToggle: (item: DiscoveryEpisode) => void;
};

// 仅在首页没有可选单集时查一条摘要，不改变列表的排序、页码或总数。
export default function RecentSelectableEpisode({
  query, target, page, programs, checking, canSelect, onToggle,
}: Props) {
  const [item, setItem] = useState<DiscoveryEpisode>();
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [retry, setRetry] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    expertApi.discover(
      {
        ...query,
        expert_id: target,
        transcript: "yes",
        confirmed: "yes",
        detail: "summary",
        skip_total: true,
        limit: 1,
        offset: 0,
      },
      { signal: controller.signal, errorPresentation: "inline" },
    ).then(({ items }) => {
      if (!controller.signal.aborted) setItem(items[0]);
    }).catch((cause) => {
      if (!controller.signal.aborted) setError(getApiErrorMessage(cause));
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, [query, target, retry]);

  if (loading) {
    return <p className="type-secondary" data-episode-shortcut aria-busy="true">正在找最近可选的单集…</p>;
  }
  if (error) {
    return (
      <p role="alert" data-episode-shortcut>
        最近可选的单集加载失败，{error}{" "}
        <button type="button" className="editorial-quiet-action" onClick={() => setRetry(retry + 1)}>重试</button>
      </p>
    );
  }
  if (!item || page.some((row) => row.id === item.id) || !canSelect(item)) return null;
  return (
    <aside className="wiki-shortcut" data-episode-shortcut aria-label="最近可选">
      <label className="expert-identity-check">
        <input
          type="checkbox"
          checked={programs.some((row) => row.id === item.id)}
          disabled={checking}
          onChange={() => onToggle(item)}
        />
        <span>
          <strong>最近可选</strong> · {item.title}
          <small>{item.podcast} · {item.date || "日期未知"}</small>
        </span>
      </label>
    </aside>
  );
}
