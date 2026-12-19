"use client";

import Link from "next/link";
import type { ReactNode } from "react";
import { HomepageReportLoading } from "@/components/discovery/WorkflowReportWorkbench";

// #714：Discovery 等待骨架。侧栏、栏目名与筛选保持真实框架；
// 最近更新沿用完成态的列表结构（同一区块标题、同一行高），只以
// 浅色轮廓示意未知内容。骨架静态、不循环扫光，读屏只听一句状态。
const SKELETON_ROWS = [0, 1, 2, 3, 4];

export default function DiscoveryPageSkeleton({
  failed = false,
  onRetry,
  reportContent,
  focusContent,
}: {
  failed?: boolean;
  onRetry?: () => void;
  reportContent?: ReactNode;
  focusContent?: ReactNode;
}) {
  return (
    <main
      className="discovery-desk discovery-unified-layout discovery-page-skeleton"
      aria-label="正在读取工作流最近更新"
      aria-busy={!failed}
    >
      <p className="sr-only" aria-live="polite">
        {failed
          ? "最近更新暂时无法读取，可以重新尝试。"
          : "正在后台读取工作流最近更新。"}
      </p>

      <aside className="discovery-sidebar" aria-label="Discovery 导航与筛选">
        <div className="discovery-workbench-copy editorial-title-group">
          <h1 className="editorial-section-title">Discovery</h1>
          <span className="discovery-source-label">最近更新 · 14 天</span>
        </div>
        <Link
          href="/collections"
          prefetch={false}
          className="discovery-collections-entry"
          aria-label="Curated Lists"
        >
          <span>Curated Lists</span>
        </Link>
        <div className="discovery-status-filters" aria-hidden="true">
          {["全部", "未读", "未收集"].map((label) => (
            <span key={label}>
              {label}
              <strong>—</strong>
            </span>
          ))}
        </div>
        <section
          className="discovery-focus-rail"
          aria-label="Focus 快捷区域"
        >
          {focusContent}
        </section>
      </aside>

      <section className="discovery-stream">
        {reportContent ?? <HomepageReportLoading />}
        <section className="discovery-list-section is-skeleton">
          <header className="discovery-section-heading">
            <div>
              <p className="discovery-kicker">RECENT UPDATES</p>
              <h2>最近更新</h2>
            </div>
            <span>按工作流同步时间 · 最近 14 天</span>
          </header>
          {failed && (
            <div className="discovery-load-notice is-error" role="alert">
              <span>
                <strong data-editorial-display-text="true">
                  最近更新暂时无法读取
                </strong>
                <small>连接多次未成功，页面其他功能仍可继续使用。</small>
              </span>
              {onRetry && (
                <button type="button" onClick={onRetry}>
                  重新尝试
                </button>
              )}
            </div>
          )}
          {!failed && (
          <ol className="discovery-candidate-list">
            {SKELETON_ROWS.map((row) => (
              <li key={row}>
                {/* 与完成态同构：操作列是 .discovery-candidate 的兄弟，
                    占卡片网格的独立第二列，行高与封面对位一致。 */}
                <article className="discovery-candidate-card is-skeleton">
                  <div className="discovery-candidate is-skeleton">
                    <span className="discovery-index">
                      <span className="editorial-skeleton-note" />
                    </span>
                    <span className="discovery-list-cover is-skeleton" />
                    <span className="discovery-candidate-copy is-skeleton">
                      <span className="editorial-skeleton-note is-half" />
                      <span className="editorial-skeleton-line" />
                      <span className="editorial-skeleton-note is-wide" />
                    </span>
                  </div>
                  <span className="discovery-candidate-state is-skeleton">
                    <span className="editorial-skeleton-note" />
                  </span>
                </article>
              </li>
            ))}
          </ol>
          )}
        </section>
      </section>
    </main>
  );
}
