"use client";

import Link from "next/link";
import { Suspense, useEffect, useState } from "react";
import { useSearchParams } from "next/navigation";
import PageLayout from "@/components/layout/PageLayout";
import ExpertCreateDialog from "@/components/experts/ExpertCreateDialog";
import {
  expertApi,
  type DiscoveryQuery,
  type DiscoveryEpisode,
  type ExpertSeedPreview,
  type AppearanceSeed,
} from "@/lib/api/expert";
import { tagApi } from "@/lib/api/tag";
import { getApiErrorMessage } from "@/lib/api/errorHandler";
import { episodeIDFromHref } from "@/lib/navigation";
import type { Tag } from "@/types";

const defaults: DiscoveryQuery = {
  mode: "person",
  query: "",
  podcast_tags: [],
  episode_tags: [],
  from: "",
  until: "",
  transcript: "",
  confirmed: "",
  offset: 0,
};

function toggle(values: number[], id: number) {
  return values.includes(id) ? values.filter((value) => value !== id) : [...values, id];
}

function sameSeed(a: AppearanceSeed, b: AppearanceSeed) {
  return a.episode_id === b.episode_id && a.person_id === b.person_id;
}

function sameNameOrAlias(person: ExpertSeedPreview, reference: ExpertSeedPreview) {
  if (person.person_id === reference.person_id) return true;
  const names = new Set(
    [reference.person_name, ...(reference.aliases ?? [])]
      .map((name) => name.trim().toLowerCase())
      .filter(Boolean),
  );
  return [person.person_name, ...(person.aliases ?? [])].some((value) =>
    names.has(value.trim().toLowerCase()),
  );
}

function speakerRole(role: string) {
  return role === "host" ? "主持人" : role === "guest" ? "嘉宾" : "发言人";
}

function SearchTags({
  tags,
  title,
  selected,
  change,
}: {
  tags: Tag[];
  title: string;
  selected: number[];
  change: (values: number[]) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  if (!tags.length) return null;
  return (
    <fieldset className="expert-filter">
      <legend>{title}</legend>
      {tags
        .filter((tag, index) => expanded || index < 6 || selected.includes(tag.id))
        .map((tag) => (
          <button
            className="editorial-tab"
            type="button"
            key={tag.id}
            aria-pressed={selected.includes(tag.id)}
            onClick={() => change(toggle(selected, tag.id))}
          >
            {selected.includes(tag.id) && "✓ "}
            {tag.name}
          </button>
        ))}
      {tags.length > 6 && (
        <button
          type="button"
          className="editorial-quiet-action"
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? "收起标签" : "更多标签"}
        </button>
      )}
    </fieldset>
  );
}

function Selection() {
  const params = useSearchParams();
  const target = Number(params.get("target")) || undefined;
  const key = "expert-selection:" + params.toString();
  const [query, setQuery] = useState<DiscoveryQuery>({
    ...defaults,
    mode: params.has("episodes") ? "episode" : "person",
    query: params.get("q") ?? "",
  });
  const [selected, setSelected] = useState<ExpertSeedPreview[]>([]);
  const [pending, setPending] = useState<string[]>([]);
  const [programs, setPrograms] = useState<DiscoveryEpisode[]>([]);
  const [grouped, setGrouped] = useState(false);
  const [selectionError, setSelectionError] = useState("");
  const [ready, setReady] = useState(false);
  const [tags, setTags] = useState<Tag[]>([]);
  const [tagError, setTagError] = useState(false);
  const [retry, setRetry] = useState(0);
  const [items, setItems] = useState<DiscoveryEpisode[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [targetError, setTargetError] = useState("");
  const [targetName, setTargetName] = useState("");
  const [preview, setPreview] = useState<AppearanceSeed[] | null>(null);
  const [typing, setTyping] = useState(false);

  useEffect(() => {
    let cancelled = false;
    let saved: string | null = null;
    try {
      saved = sessionStorage.getItem(key);
      if (saved) {
        const draft = JSON.parse(saved);
        if (
          !draft ||
          !Array.isArray(draft.selected) ||
          !Array.isArray(draft.programs) ||
          !draft.query ||
          !Array.isArray(draft.query.episode_tags) ||
          !Array.isArray(draft.query.podcast_tags)
        )
          saved = null;
      }
    } catch {
      saved = null;
    }
    if (saved) {
      const draft = JSON.parse(saved);
      setQuery(draft.query);
      setSelected(draft.selected);
      setPending(Array.isArray(draft.pending) ? draft.pending : []);
      setPrograms(draft.programs);
      setGrouped(draft.grouped);
    }
    const episode = Number(params.get("episode"));
    const person = Number(params.get("person"));
    if (!saved && episode && person) {
      expertApi
        .previewSeeds([{ episode_id: episode, person_id: person }])
        .then(({ previews }) => {
          if (cancelled) return;
          const first = previews[0];
          if (first?.ok) {
            setSelected([first]);
            setQuery({ ...defaults, query: first.person_name, aliases: first.aliases });
          } else setError("参照人物已变化，请重新选择");
        })
        .catch((cause) => {
          if (!cancelled) setError(getApiErrorMessage(cause));
        })
        .finally(() => {
          if (!cancelled) setReady(true);
        });
    } else setReady(true);
    return () => {
      cancelled = true;
    };
  }, [key, params]);

  useEffect(() => {
    if (!target) return;
    let cancelled = false;
    let hasDraft = false;
    try {
      hasDraft = !!sessionStorage.getItem(key);
    } catch {
      hasDraft = false;
    }
    setTargetError("");
    expertApi
      .get(target)
      .then((detail) => {
        if (!cancelled) {
          setTargetName(detail.display_name);
          if (!hasDraft)
            setQuery((current) =>
              current.query
                ? current
                : { ...defaults, query: detail.display_name, aliases: detail.aliases },
            );
        }
      })
      .catch((cause) => {
        if (!cancelled) setTargetError(getApiErrorMessage(cause));
      });
    return () => {
      cancelled = true;
    };
  }, [key, retry, target]);

  useEffect(() => {
    if (!ready) return;
    try {
      sessionStorage.setItem(key, JSON.stringify({ query, selected, programs, grouped, pending }));
    } catch {
      setError("浏览器暂时无法保存选择，请在本页完成核对。");
    }
  }, [ready, key, query, selected, programs, grouped, pending]);

  useEffect(() => {
    let cancelled = false;
    tagApi
      .list()
      .then((data) => {
        if (!cancelled) {
          setTags(data);
          setTagError(false);
        }
      })
      .catch(() => {
        if (!cancelled) setTagError(true);
      });
    return () => {
      cancelled = true;
    };
  }, [retry]);

  useEffect(() => {
    if (!ready || typing || grouped) return;
    if (query.from && query.until && query.from > query.until) {
      setLoading(false);
      setError("起始日期不能晚于截止日期。");
      return;
    }
    if (query.mode === "content" && !query.query.trim()) {
      setItems([]);
      setTotal(0);
      setLoading(false);
      setError("");
      return;
    }
    const controller = new AbortController();
    setError("");
    setLoading(true);
    const timer = setTimeout(async () => {
      try {
        const term = query.query.trim();
        const id =
          episodeIDFromHref(term.replace(/^https?:\/\/[^/]+/i, "")) ??
          (query.mode === "episode" && /^[1-9]\d*$/.test(term) ? Number(term) : null);
        const request = id
          ? { ...query, mode: "episode" as const, episodes: [id], query: "", offset: 0 }
          : query;
        const result = await expertApi.discover(request, {
          signal: controller.signal,
          errorPresentation: "inline",
        });
        if (controller.signal.aborted) return;
        if (query.offset > 0 && query.offset >= result.total) {
          setQuery((previous) => ({ ...previous, offset: 0 }));
          return;
        }
        setItems(result.items);
        setTotal(result.total);
      } catch (cause) {
        if (!controller.signal.aborted) setError(getApiErrorMessage(cause));
      } finally {
        if (!controller.signal.aborted) setLoading(false);
      }
    }, 250);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [query, ready, retry, typing, grouped]);

  const programIDs = programs.map((row) => row.id).join(",");
  useEffect(() => {
    if (!ready || !grouped || !programIDs) return;
    const ids = programIDs.split(",").map(Number);
    const controller = new AbortController();
    async function refreshPrograms() {
      try {
        const refreshed = new Map<number, DiscoveryEpisode>();
        for (let i = 0; i < ids.length; i += 12) {
          const result = await expertApi.discover(
            { ...defaults, mode: "episode", episodes: ids.slice(i, i + 12) },
            { signal: controller.signal, errorPresentation: "inline" },
          );
          if (controller.signal.aborted) return;
          for (const row of result.items) refreshed.set(row.id, row);
        }
        setPrograms((current) => current.map((row) => refreshed.get(row.id) ?? row));
      } catch {
        /* 刷新失败时保留已选节目快照，不丢弃选择。 */
      }
    }
    void refreshPrograms();
    return () => controller.abort();
  }, [ready, grouped, programIDs, retry]);

  function filter(changes: Partial<DiscoveryQuery>) {
    setGrouped(false);
    setSelectionError("");
    setQuery((current) => ({
      ...current,
      offset: 0,
      aliases: changes.mode || changes.query !== undefined ? undefined : current.aliases,
      ...changes,
    }));
  }

  function pick(person: ExpertSeedPreview) {
    setSelectionError("");
    if (selected.some((item) => sameSeed(item, person))) {
      const removedAnchor = !target && selected[0] && sameSeed(selected[0], person);
      setPending((values) => (removedAnchor ? [] : values.filter((id) => id !== person.revision)));
      setSelected(selected.filter((item) => !sameSeed(item, person)));
      return;
    }
    if (selected.some((row) => row.episode_id === person.episode_id)) {
      setSelectionError("同一集已选其他发言人，请先移除后再选择。");
      return;
    }
    setSelected([...selected, person]);
    if (!selected.length && !target && !grouped) {
      filter({ mode: "person", query: person.person_name, aliases: person.aliases });
    }
  }

  function toggleProgram(item: DiscoveryEpisode) {
    if (programs.some((row) => row.id === item.id)) {
      const removed = selected.find((row) => row.episode_id === item.id);
      const removedAnchor = !target && selected[0]?.episode_id === item.id;
      setPending((values) => (removedAnchor ? [] : values.filter((id) => id !== removed?.revision)));
      setPrograms(programs.filter((row) => row.id !== item.id));
      setSelected(selected.filter((row) => row.episode_id !== item.id));
      setSelectionError("");
      return;
    }
    setPrograms([...programs, item]);
  }

  const anchor = selected[0];
  const groupedConflicts = new Set(selected.map((row) => row.episode_id)).size !== selected.length;
  const candidates = selected.filter((row) => !row.holder);
  const holder = selected.find((row) => row.holder)?.holder;
  const linkID = target ?? holder?.id;
  const conflicts = groupedConflicts || selected.some((row) => row.holder && row.holder.id !== linkID);
  const rows = grouped ? programs : items;
  const speakerGroups = new Map<string, ExpertSeedPreview[]>();
  if (grouped) {
    for (const item of programs) {
      for (const person of item.people ?? []) {
        if (anchor && !sameNameOrAlias(person, anchor)) continue;
        const id = person.person_id + ":" + person.person_name;
        const entries = speakerGroups.get(id) ?? [];
        entries.push(person);
        speakerGroups.set(id, entries);
      }
    }
  }
  const destination = target ? "/experts/" + target : "/experts";
  const count = new Set(candidates.map((row) => row.episode_id)).size;

  return (
    <div className="expert-shell">
      <Link href={destination} className="editorial-quiet-action expert-back-link">
        ← {target ? "返回档案" : "专家库"}
      </Link>
      <header className="editorial-page-toolbar expert-toolbar">
        <h1 className="type-page-title">
          {target ? "给" + (targetName || "已有档案") + "补充单集" : "建立专家档案"}
        </h1>
      </header>
      {targetError && (
        <p role="alert">
          {targetError}{" "}
          <button className="editorial-quiet-action" onClick={() => setRetry(retry + 1)}>
            重新加载档案
          </button>
        </p>
      )}
      <div className="expert-picker">
        <section aria-label="查找人物与单集">
          <nav aria-label="查找方式" className="expert-topics">
            {(
              [
                ["person", "找人物"],
                ["episode", "找节目"],
                ["content", "相关线索"],
              ] as const
            ).map(([mode, label]) => (
              <button
                key={mode}
                className="editorial-tab"
                type="button"
                aria-pressed={!grouped && query.mode === mode}
                onClick={() => filter({ mode, query: "" })}
              >
                {label}
              </button>
            ))}
          </nav>
          <input
            type="search"
            aria-label="查找出场"
            className="expert-search-input"
            value={query.query}
            onCompositionStart={() => setTyping(true)}
            onCompositionEnd={() => setTyping(false)}
            onChange={(event) => filter({ query: event.target.value })}
            placeholder={
              {
                person: "姓名、别名或单集链接",
                episode: "播客或单集标题",
                content: "在简介、逐字稿中查找",
              }[query.mode]
            }
          />
          <SearchTags
            title="播客标签"
            tags={tags}
            selected={query.podcast_tags}
            change={(podcast_tags) => filter({ podcast_tags })}
          />
          <SearchTags
            title="单集标签"
            tags={tags}
            selected={query.episode_tags}
            change={(episode_tags) => filter({ episode_tags })}
          />
          {tagError && (
            <button className="editorial-quiet-action" onClick={() => setRetry(retry + 1)}>
              标签加载失败，重试
            </button>
          )}
          <div className="expert-filters">
            <label>
              发布于{" "}
              <input
                type="date"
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
            <button
              className="editorial-quiet-action"
              onClick={() => filter({ ...defaults, mode: "episode" })}
            >
              清除筛选
            </button>
          </div>
          {query.episode_tags.length + query.podcast_tags.length > 1 && (
            <p className="type-secondary">同时满足所选全部标签</p>
          )}
          {programs.length > 0 && (
            <button className="editorial-btn editorial-btn--ghost" onClick={() => setGrouped(!grouped)}>
              {grouped ? "返回搜索结果" : "查看所选 " + programs.length + " 集的发言人"}
            </button>
          )}
          {grouped ? (
            <h2 className="type-section-title">选择一位发言人</h2>
          ) : error ? (
            <p role="alert">
              {error}{" "}
              <button className="editorial-quiet-action" onClick={() => setRetry(retry + 1)}>
                重试
              </button>
            </p>
          ) : loading ? (
            <p role="status">正在查找…</p>
          ) : (
            <p className="type-secondary" role="status">
              {query.mode === "content" && !query.query.trim()
                ? "输入简介或逐字稿中的关键词"
                : total
                  ? "找到 " + total + " 集"
                  : "未找到匹配的单集"}
            </p>
          )}
          {grouped &&
            [...speakerGroups].map(([id, entries]) => (
              <article key={id} className="expert-result">
                <h2>
                  {entries[0].person_name} · {entries.length} 集
                </h2>
                {entries.map((row) => (
                  <div className="expert-candidate" key={row.episode_id}>
                    <div>
                      <p>
                        {row.podcast_title} · {row.episode_title}
                      </p>
                      <p>
                        {speakerRole(row.role)}
                        {row.identity_note && " · " + row.identity_note}
                      </p>
                      <p>{row.samples?.[0]?.text || "暂无可靠本人发言"}</p>
                    </div>
                    <button
                      type="button"
                      className="editorial-btn editorial-btn--ghost"
                      aria-pressed={selected.some((person) => sameSeed(person, row))}
                      onClick={() => pick(row)}
                    >
                      {selected.some((person) => sameSeed(person, row)) ? "已选择" : "选择"}
                    </button>
                  </div>
                ))}
              </article>
            ))}
          {grouped && anchor && (
            <button
              type="button"
              className="editorial-quiet-action"
              onClick={() =>
                filter({
                  ...defaults,
                  mode: "person",
                  query: anchor.person_name,
                  aliases: anchor.aliases,
                })
              }
            >
              从全库找「{anchor.person_name}」的其他出场
            </button>
          )}
          {grouped && speakerGroups.size === 0 && <p>所选单集尚无已确认人物，去单集核对后再试。</p>}
          {!grouped &&
            !error &&
            !loading &&
            rows.map((item) => {
              const speaker = item.people?.find((row) => row.person_id === item.speaker);
              return (
                <article className="expert-result" key={item.id}>
                  <p className="type-secondary">
                    {item.podcast}
                    {item.date && " · " + item.date}
                  </p>
                  <h2>
                    <Link href={"/episodes/" + item.id} prefetch={false}>
                      {item.title}
                    </Link>
                  </h2>
                  {query.mode === "episode" && (
                    <label className="expert-identity-check">
                      <input
                        type="checkbox"
                        checked={programs.some((row) => row.id === item.id)}
                        onChange={() => toggleProgram(item)}
                      />
                      选择本集
                    </label>
                  )}
                  {item.notes && (
                    <p className="type-body">
                      <Link href={`/episodes/${item.id}`}>简介 · {item.notes}</Link>
                      <small>仅作查找线索，需核实本人是否参与</small>
                    </p>
                  )}
                  {item.hit && (
                    <p className="type-body">
                      <Link
                        href={`/episodes/${item.id}?tab=transcript&artifact=transcript&source=${encodeURIComponent(item.source ?? "")}&fragment=${item.fragment ?? 0}`}
                      >
                        逐字稿 · {item.hit}
                      </Link>
                      <small>
                        {speaker?.person_name
                          ? "这段发言已确认属于「" + speaker.person_name + "」，文中提及的人需另行核实"
                          : "命中片段尚待核对，提及他人不能作为本人出场"}
                      </small>
                    </p>
                  )}
                  {!item.people?.length && (
                    <Link
                      href={`/episodes/${item.id}?tab=transcript`}
                      className="editorial-quiet-action"
                    >
                      {item.transcript
                        ? "暂无已确认发言人，去「人物与发言」核对"
                        : "缺少逐字稿，查看单集"}
                    </Link>
                  )}
                  {item.people?.map((person) => {
                    const chosen = selected.some((row) => sameSeed(row, person));
                    return (
                      <div key={person.person_id} className="expert-candidate">
                        <div>
                          <strong>{person.person_name}</strong> · {speakerRole(person.role)}
                          {person.identity_note && <span> · {person.identity_note}</span>}
                          {query.mode === "person" && query.query && (
                            <p className="type-secondary">
                              {anchor && person.person_id === anchor.person_id
                                ? "同一人物记录"
                                : person.person_name
                                      .toLowerCase()
                                      .includes(query.query.trim().toLowerCase())
                                  ? "姓名匹配，需核对是否同一人"
                                  : "别名匹配 · " + (person.aliases ?? []).join("、")}
                              {anchor && anchor.podcast_title === item.podcast && " · 同一节目"}
                            </p>
                          )}
                          <p>{person.samples?.[0]?.text || "暂无可靠发言，不能提炼观点"}</p>
                          {person.holder && (
                            <Link href={"/experts/" + person.holder.id}>
                              已收录于「{person.holder.display_name}」
                            </Link>
                          )}
                        </div>
                        <button
                          type="button"
                          aria-pressed={chosen}
                          className="editorial-btn editorial-btn--ghost"
                          onClick={() => pick(person)}
                        >
                          {chosen ? "已选择" : anchor || target ? "加入核对" : "选定本人"}
                        </button>
                      </div>
                    );
                  })}
                </article>
              );
            })}
          {!grouped && !error && total > 12 && (
            <nav className="expert-filters" aria-label="翻页">
              <button
                className="editorial-quiet-action"
                disabled={!query.offset || loading}
                onClick={() => filter({ offset: query.offset - 12 })}
              >
                上一页
              </button>
              <span>
                {query.offset / 12 + 1} / {Math.ceil(total / 12)}
              </span>
              <button
                className="editorial-quiet-action"
                disabled={query.offset + 12 >= total || loading}
                onClick={() => filter({ offset: query.offset + 12 })}
              >
                下一页
              </button>
            </nav>
          )}
        </section>
        <aside className="expert-picked" aria-label="已选出场" aria-live="polite">
          <details>
            <summary>
              {targetName || anchor?.person_name || "已选"} · {selected.length} 个出场
            </summary>
            {programs.map((row) => (
              <button className="editorial-quiet-action" key={row.id} onClick={() => toggleProgram(row)}>
                移除单集 · {row.title}
              </button>
            ))}
            {selected.map((row) => (
              <div key={row.episode_id + ":" + row.person_id} className="expert-candidate">
                <span>
                  {row.person_name} · {row.episode_title}
                  {row.holder && " · 已关联" + row.holder.display_name}
                  {pending.includes(row.revision ?? "") && " · 留待核对"}
                </span>
                <button
                  className="editorial-quiet-action"
                  aria-label={"移除" + row.episode_title + "的" + row.person_name}
                  onClick={() => pick(row)}
                >
                  移除
                </button>
              </div>
            ))}
          </details>
          {anchor && (
            <p className="type-secondary expert-picked-anchor">
              {anchor.person_name} · {anchor.episode_title}
            </p>
          )}
          {holder && !conflicts && count > 0 && (
            <p className="type-secondary">
              已收录 {selected.length - count} 集 · 可新增 {count} 集
            </p>
          )}
          {selectionError && <p role="alert">{selectionError}</p>}
          {conflicts && <p role="alert">所选出场分属不同档案，请分别处理。</p>}
          {holder && !conflicts && (
            <Link className="editorial-quiet-action" href={"/experts/" + holder.id}>
              查看「{holder.display_name}」
            </Link>
          )}
          {(count > 0 || !holder || conflicts) && (
            <button
              className="editorial-btn editorial-btn--primary"
              disabled={!count || conflicts || (!!target && !targetName)}
              onClick={() =>
                setPreview(
                  candidates.map((row) => ({
                    episode_id: row.episode_id,
                    person_id: row.person_id,
                    ...(row.revision && pending.includes(row.revision)
                      ? { pending: true, reviewed: row.revision }
                      : {}),
                  })),
                )
              }
            >
              {linkID ? "核对新增" : "核对已选"} {count} 集
            </button>
          )}
        </aside>
      </div>
      {preview && (
        <ExpertCreateDialog
          isOpen
          entry="expert_list"
          initialSeeds={preview}
          onDeferredChange={(revision, defer) => {
            setPending((values) =>
              defer
                ? values.includes(revision)
                  ? values
                  : [...values, revision]
                : values.filter((id) => id !== revision),
            );
          }}
          targetID={linkID}
          onCreated={() => {
            try {
              sessionStorage.removeItem(key);
            } catch {
              /* 已保存的档案仍然可以打开。 */
            }
          }}
          onClose={() => setPreview(null)}
        />
      )}
    </div>
  );
}

export default function ExpertSelectionPage() {
  return (
    <PageLayout rootClassName="editorial-page-shell" className="expert-page">
      <Suspense fallback={<p role="status">正在加载…</p>}>
        <Selection />
      </Suspense>
    </PageLayout>
  );
}
