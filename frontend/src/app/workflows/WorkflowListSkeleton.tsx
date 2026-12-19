"use client";

import { IconCalendarEvent, IconCalendarWeek } from "@tabler/icons-react";

// #714：工作流列表等待骨架——分组卡沿用完成态分组/行/列版式：
// 分组名与数量、节目范围、执行状态、下次执行时间等未知内容以短线
// 示意，不预填；列头（节目范围/最近 7 次执行/下次执行/操作）是
// 页面固定结构，保持真实文本。装饰占位不可交互、读屏跳过。
const GROUPS: Array<{ key: string; icon: typeof IconCalendarEvent; rows: number }> = [
  { key: "daily", icon: IconCalendarEvent, rows: 3 },
  { key: "weekly", icon: IconCalendarWeek, rows: 4 },
];

export default function WorkflowListSkeleton() {
  return (
    <div className="workflow-rhythm-list is-skeleton" aria-hidden="true">
      {GROUPS.map(({ key, icon: Icon, rows }) => (
        <section className="workflow-rhythm-group is-skeleton" key={key}>
          <div className="rhythm-header">
            {/* 分组名沿用完成态的 h2 结构：`.rhythm-header>span:first-of-type`
                的响应式隐藏规则因此同样命中「节目范围」列头。 */}
            <h2>
              <Icon size={18} aria-hidden="true" />
              <span className="editorial-skeleton-line" style={{ width: 64 }} aria-hidden="true" />
            </h2>
            <span className="workflow-rhythm-column-head" aria-hidden="true">
              节目范围
            </span>
            <span className="workflow-rhythm-column-head" aria-hidden="true">
              最近 7 次执行
            </span>
            <span className="workflow-rhythm-column-head" aria-hidden="true">
              下次执行
            </span>
            <span className="workflow-rhythm-column-head" aria-hidden="true">
              操作
            </span>
          </div>
          <ul>
            {Array.from({ length: rows }).map((_, row) => (
              <li key={row} className="workflow-rhythm-row is-skeleton">
                <div className="workflow-rhythm-name is-skeleton">
                  <span className="editorial-skeleton-line is-row-title" style={{ width: `${46 + ((row * 13) % 22)}%` }} />
                  <span className="editorial-skeleton-note is-row-desc" style={{ width: `${58 + ((row * 17) % 26)}%` }} />
                </div>
                <span className="workflow-runs-skeleton">
                  {[0, 1, 2, 3, 4].map((bar) => (
                    <i key={bar} className="editorial-skeleton-note is-run-bar" />
                  ))}
                </span>
                <span className="workflow-rhythm-schedule is-skeleton">
                  <span className="editorial-skeleton-note is-schedule-text" />
                  <span className="editorial-skeleton-note is-schedule-date" />
                </span>
                <span className="workflow-rhythm-actions is-skeleton">
                  {[0, 1].map((dot) => (
                    <span key={dot} className="editorial-skeleton-note is-action-dot" />
                  ))}
                </span>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}
