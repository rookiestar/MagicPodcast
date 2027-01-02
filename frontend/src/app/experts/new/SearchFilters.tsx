import { useState } from "react";
import {
  IconAdjustmentsHorizontal,
  IconCheck,
  IconChevronDown,
} from "@tabler/icons-react";
import type { DiscoveryQuery } from "@/lib/api/expert";
import type { Tag } from "@/types";

function dayBefore(days: number) {
  const date = new Date();
  date.setDate(date.getDate() - days);
  return [
    date.getFullYear(),
    String(date.getMonth() + 1).padStart(2, "0"),
    String(date.getDate()).padStart(2, "0"),
  ].join("-");
}

const periods = ["全部时间", "近 30 天", "近 90 天", "今年"] as const;
function range(label: string) {
  const today = dayBefore(0);
  if (label === periods[0]) return { from: "", until: "" };
  return {
    from:
      label === "今年"
        ? today.slice(0, 4) + "-01-01"
        : dayBefore(label === "近 30 天" ? 29 : 89),
    until: today,
  };
}

type Scope = "tags" | "podcast_tags" | "episode_tags";

export default function SearchFilters({
  tags,
  query,
  filter,
}: {
  tags: Tag[];
  query: DiscoveryQuery;
  filter: (changes: Partial<DiscoveryQuery>) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const [advanced, setAdvanced] = useState(false);
  const [source, setSource] = useState<Scope>("tags");
  const selected = Array.from(
    new Set([
      ...(query.tags ?? []),
      ...query.podcast_tags,
      ...query.episode_tags,
    ]),
  );
  const scope =
    query.podcast_tags.length && query.episode_tags.length
      ? "mixed"
      : query.podcast_tags.length
        ? "podcast_tags"
        : query.episode_tags.length
          ? "episode_tags"
          : source;
  function change(values: number[], kind: Scope) {
    filter({ tags: [], podcast_tags: [], episode_tags: [], [kind]: values });
  }
  function toggle(id: number) {
    if (scope === "mixed") {
      filter({
        podcast_tags: query.podcast_tags.filter((t) => t !== id),
        episode_tags: query.episode_tags.filter((t) => t !== id),
        tags: selected.includes(id)
          ? query.tags?.filter((t) => t !== id)
          : [...(query.tags ?? []), id],
      });
    } else
      change(
        selected.includes(id)
          ? selected.filter((t) => t !== id)
          : [...selected, id],
        scope,
      );
  }
  const presets = periods.map((label) => ({ label, ...range(label) }));
  const custom =
    !!(query.from || query.until) &&
    !presets.some((p) => p.from === query.from && p.until === query.until);
  const extra = [
    query.from,
    query.until,
    query.transcript === "yes"
      ? "有逐字稿"
      : query.transcript
        ? "无逐字稿"
        : "",
    query.confirmed === "yes"
      ? "已确认人物"
      : query.confirmed
        ? "未确认人物"
        : "",
    scope === "tags"
      ? ""
      : scope === "podcast_tags"
        ? "仅播客"
        : scope === "episode_tags"
          ? "仅单集"
          : "按原来源",
  ].filter(Boolean);
  const ordered = [...tags].sort(
    (a, b) => Number(selected.includes(b.id)) - Number(selected.includes(a.id)),
  );
  function clear() {
    setSource("tags");
    filter({
      tags: [],
      episode_tags: [],
      podcast_tags: [],
      transcript: "",
      confirmed: "",
      from: "",
      until: "",
    });
  }
  return (
    <>
      <div className="wiki-tagbar" data-expanded={expanded}>
        <div className="wiki-tags" role="group" aria-label="标签">
          <button
            aria-pressed={!selected.length}
            onClick={() => change([], "tags")}
          >
            全部
          </button>
          {ordered.map((tag, index) => (
            <button
              type="button"
              data-rank={index}
              hidden={!expanded && index >= 6 && !selected.includes(tag.id)}
              key={tag.id}
              aria-pressed={selected.includes(tag.id)}
              onClick={() => toggle(tag.id)}
            >
              <i style={{ backgroundColor: tag.color || "#96511e" }} />
              {tag.name}
              {selected.includes(tag.id) && <IconCheck size={14} aria-hidden />}
            </button>
          ))}
        </div>
        {ordered.length > Math.max(3, selected.length) && (
          <button
            className="editorial-quiet-action wiki-more-tags"
            data-compact-only={ordered.length <= Math.max(6, selected.length)}
            aria-expanded={expanded}
            onClick={() => setExpanded(!expanded)}
          >
            {expanded ? "收起" : "更多"}
            <IconChevronDown size={15} />
          </button>
        )}
        <button
          className="editorial-quiet-action wiki-filter-trigger"
          aria-expanded={advanced}
          onClick={() => setAdvanced(!advanced)}
        >
          <IconAdjustmentsHorizontal size={17} />
          筛选{extra.length ? " · " + extra.length : ""}
        </button>
      </div>
      <div className="wiki-presets">
        <button
          aria-pressed={query.transcript === "yes"}
          onClick={() =>
            filter({ transcript: query.transcript === "yes" ? "" : "yes" })
          }
        >
          有逐字稿
        </button>
        <button
          aria-pressed={query.confirmed === "yes"}
          onClick={() =>
            filter({ confirmed: query.confirmed === "yes" ? "" : "yes" })
          }
        >
          已确认人物
        </button>
        <div>
          {presets.map(({ label, from, until }) => (
            <button
              key={label}
              aria-pressed={from === query.from && until === query.until}
              onClick={() => filter({ from, until })}
            >
              {label}
            </button>
          ))}
        </div>
      </div>
      {advanced && (
        <div className="expert-filters wiki-advanced">
          <select
            aria-label="标签来源"
            value={scope}
            onChange={(e) => {
              const kind = e.target.value as Scope;
              setSource(kind);
              change(selected, kind);
            }}
          >
            <option value="tags">全部来源</option>
            <option value="podcast_tags">仅播客</option>
            <option value="episode_tags">仅单集</option>
            {scope === "mixed" && <option value="mixed">按原来源</option>}
          </select>
          <select
            aria-label="时间范围"
            value={
              presets.find(
                (p) => p.from === query.from && p.until === query.until,
              )?.label ?? "自定义"
            }
            onChange={(e) => {
              if (e.target.value !== "自定义") filter(range(e.target.value));
              else document.getElementById("expert-from")?.focus();
            }}
          >
            {periods.map((p) => (
              <option key={p}>{p}</option>
            ))}
            <option>自定义</option>
          </select>
          <label>
            发布于{" "}
            <input
              type="date"
              id="expert-from"
              value={query.from}
              max={query.until}
              onChange={(e) => filter({ from: e.target.value })}
            />
          </label>
          <label>
            至{" "}
            <input
              type="date"
              value={query.until}
              min={query.from}
              onChange={(e) => filter({ until: e.target.value })}
            />
          </label>
          <select
            aria-label="逐字稿状态"
            value={query.transcript}
            onChange={(e) => filter({ transcript: e.target.value })}
          >
            <option value="">全部逐字稿状态</option>
            <option value="yes">已有逐字稿</option>
            <option value="no">缺少逐字稿</option>
          </select>
          <select
            aria-label="确认状态"
            value={query.confirmed}
            onChange={(e) => filter({ confirmed: e.target.value })}
          >
            <option value="">全部人物状态</option>
            <option value="yes">已有确认人物</option>
            <option value="no">没有确认人物</option>
          </select>
        </div>
      )}
      <div className="wiki-applied">
        {selected.length > 1 && <span>同时满足所选全部标签</span>}
        {extra.length > 0 && <span>{extra.join(" · ")}</span>}
        {custom && query.from && query.until && query.from > query.until && (
          <span role="alert">结束日期不能早于开始日期</span>
        )}
        <button
          type="button"
          className="editorial-quiet-action"
          onClick={clear}
        >
          清除筛选
        </button>
      </div>
    </>
  );
}
