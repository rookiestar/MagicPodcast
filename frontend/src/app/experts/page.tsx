"use client";

// 专家库一级入口（#766 #768）：按姓名、别名、机构或议题查找专家；
// 查询条件保存在网址参数，返回列表时恢复查询与位置。

import Link from "next/link";
import { Suspense, useEffect, useMemo, useRef, useState } from "react";
import PageLayout from "@/components/layout/PageLayout";
import ExpertCreateDialog from "@/components/experts/ExpertCreateDialog";
import { expertApi, type ExpertListItem } from "@/lib/api/expert";
import { getApiErrorMessage } from "@/lib/api/errorHandler";
import { singleParam, updateQuery, useLocationHref } from "@/lib/navigation";
import { ExpertsGridSkeleton } from "./ExpertsGridSkeleton";



function ExpertsContent() {
  const href = useLocationHref();
  const searchParams = useMemo(
    () => new URL(href || "/experts", "http://navigation.local").searchParams,
    [href],
  );
  const query = singleParam(searchParams, "q") ?? "";
  const [inputValue, setInputValue] = useState(query);
  const [items, setItems] = useState<ExpertListItem[]>([]);
  const [total, setTotal] = useState<number | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [reloadKey, setReloadKey] = useState(0);
  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  // 外部地址变化（如浏览器返回）时同步输入框。
  useEffect(() => {
    setInputValue(query);
  }, [query]);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    expertApi
      .list({ q: query || undefined, limit: 200 })
      .then((data) => {
        if (cancelled) return;
        setItems(data.items);
        setTotal(data.total);
        setError(null);
      })
      .catch((cause) => {
        if (cancelled) return;
        setError(getApiErrorMessage(cause));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [query, reloadKey]);

  const handleInputChange = (value: string) => {
    setInputValue(value);
    if (debounceRef.current) clearTimeout(debounceRef.current);
    debounceRef.current = setTimeout(() => {
      updateQuery({ q: value.trim() === "" ? null : value.trim() }, false);
    }, 300);
  };

  useEffect(() => {
    return () => {
      if (debounceRef.current) clearTimeout(debounceRef.current);
    };
  }, []);

  const summary =
    total === null
      ? null
      : total === 0
        ? null
        : `${total} 位专家`;

  return (
    <div className="expert-shell">
      <header className="editorial-page-toolbar expert-toolbar">
        <div className="expert-toolbar-heading">
          <h1 className="expert-toolbar-title">专家库</h1>
          {summary && <span className="expert-toolbar-meta">{summary}</span>}
        </div>
        <div className="expert-toolbar-actions">
          <input
            type="search"
            className="expert-search-input"
            placeholder="按姓名、别名、机构或议题查找"
            aria-label="查找专家"
            value={inputValue}
            onChange={(event) => handleInputChange(event.target.value)}
          />
          <button
            type="button"
            className="editorial-btn editorial-btn--primary"
            onClick={() => setCreateOpen(true)}
          >
            从单集建档
          </button>
        </div>
      </header>

      {error && (
        <div className="expert-state" role="alert">
          <p>{error}</p>
          <button
            type="button"
            className="editorial-btn editorial-btn--ghost"
            onClick={() => setReloadKey((value) => value + 1)}
          >
            重试
          </button>
        </div>
      )}

      {!error && loading && items.length === 0 && <ExpertsGridSkeleton />}

      {!error && !loading && items.length === 0 && (
        <div className="expert-empty">
          {query ? (
            <>
              <p className="expert-empty-title">没有匹配「{query}」的专家</p>
              <p className="expert-empty-hint">试试姓名、别名或机构的一部分。</p>
            </>
          ) : (
            <>
              <p className="expert-empty-title">还没有专家档案</p>
              <p className="expert-empty-hint">
                从一集播客的「人物与发言」中选一位实际发言者建档；也可以在任意单集页选择已确认人物。
                系统不会自动为库中人物建档。
              </p>
              <button
                type="button"
                className="editorial-btn editorial-btn--primary"
                onClick={() => setCreateOpen(true)}
              >
                从单集建档
              </button>
            </>
          )}
        </div>
      )}

      {!error && items.length > 0 && (
        <ul className="expert-list">
          {items.map((expert) => (
            <li key={expert.id}>
              <Link href={`/experts/${expert.id}`} prefetch={false} className="expert-card">
                <div className="expert-card-main">
                  <span className="expert-card-name">
                    {expert.display_name}
                    {expert.status === "paused" && (
                      <span className="expert-card-badge">已暂停</span>
                    )}
                  </span>
                  {expert.affiliation && (
                    <span className="expert-card-affiliation">{expert.affiliation}</span>
                  )}
                  {expert.disambiguation_note && (
                    <span className="expert-card-note">{expert.disambiguation_note}</span>
                  )}
                  {(expert.aliases?.length ?? 0) > 0 && (
                    <span className="expert-card-aliases">
                      {(expert.aliases ?? []).map((alias) => (
                        <span key={alias} className="expert-card-alias">
                          {alias}
                        </span>
                      ))}
                    </span>
                  )}
                </div>
                <span className="expert-card-count">
                  {expert.episode_count} 集
                  {expert.completed_count != null && <small style={{display:"block"}}>已整理 {expert.completed_count} 集{expert.last_extraction && ` · ${expert.last_extraction}`}</small>}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      )}

      <ExpertCreateDialog
        isOpen={createOpen}
        onClose={() => setCreateOpen(false)}
        entry="expert_list"
      />
    </div>
  );
}

export default function ExpertsPage() {
  return (
    <PageLayout rootClassName="editorial-page-shell" className="expert-page">
      <Suspense fallback={<ExpertsGridSkeleton />}>
        <ExpertsContent />
      </Suspense>
    </PageLayout>
  );
}
