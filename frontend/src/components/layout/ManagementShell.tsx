"use client";

// #696 方案 A 管理页外壳：桌面左侧目录（工作流 / 节目维护四项 / AI 用量与额度），
// 约 925px 及以下转顶部横排两行四项（#768 七分区），标题与主要操作同排。
// 一次只显示一个当前分区。本组件只负责导航与标题行，不发起任何请求或写入。

import Link from "next/link";
import React from "react";
import {
  IconCalendarTime,
  IconFileImport,
  IconRefresh,
  IconHistory,
  IconTags,
  IconWallet,
  IconHeadphones,
} from "@tabler/icons-react";
import EditorialTitle from "@/components/layout/EditorialTitle";
import PageLayout from "@/components/layout/PageLayout";
import styles from "./ManagementShell.module.css";

// #768 专家库一级入口上线后，标签管理移入管理分区：位于「历史补录」与
// 「AI 用量与额度」之间，保留 /tags 原网址与参数。
export const MANAGEMENT_ZONES = [
  { href: "/workflows", label: "工作流", icon: IconCalendarTime },
  { href: "/import", label: "导入订阅", icon: IconFileImport },
  { href: "/sync", label: "同步节目", icon: IconRefresh },
  { href: "/backfill", label: "历史补录", icon: IconHistory },
  { href: "/tags", label: "标签管理", icon: IconTags },
  { href: "/audio", label: "转写音频", icon: IconHeadphones },
  { href: "/admin", label: "AI 用量与额度", icon: IconWallet },
] as const;

export type ManagementZoneHref = (typeof MANAGEMENT_ZONES)[number]["href"];

/** 桌面目录在这些位置插入细线分组：工作流｜导入/同步/补录/标签/音频｜用量与额度。 */
const GROUP_BREAKS: ReadonlyArray<number> = [1, 6];

export function isManagementPath(pathname: string) {
  return MANAGEMENT_ZONES.some(
    ({ href }) => pathname === href || pathname.startsWith(href + "/"),
  );
}

export function isManagementZone(current: string): current is ManagementZoneHref {
  return MANAGEMENT_ZONES.some(({ href }) => href === current);
}

interface ManagementShellProps {
  /** 当前分区地址，如 "/workflows"。 */
  current: ManagementZoneHref;
  /** 分区标题，如「工作流」。 */
  title: string;
  /** 标题行的次要信息（总数、状态等）。 */
  meta?: React.ReactNode;
  /** 标题行右侧的主要操作（创建、排序等），仅属于当前分区。 */
  actions?: React.ReactNode;
  /** 透传给 PageLayout 内容容器的类名（沿用各分区既有作用域样式）。 */
  className?: string;
  children: React.ReactNode;
}

export default function ManagementShell({
  current,
  title,
  meta,
  actions,
  className,
  children,
}: ManagementShellProps) {
  return (
    <PageLayout
      rootClassName="editorial-page-shell rhythm-page-shell"
      className={className}
      toolbar={false}
    >
      <div className={styles.layout}>
        <div className={styles.side}>
          <h2 className={styles.sideHeading}>管理</h2>
          <nav aria-label="管理分区" className={styles.zoneNav}>
            {MANAGEMENT_ZONES.map(({ href, label, icon: Icon }, index) => (
              <React.Fragment key={href}>
                {GROUP_BREAKS.includes(index) && (
                  <span className={styles.sep} aria-hidden="true" />
                )}
                <Link
                  href={href}
                  prefetch={false}
                  className={styles.zoneLink}
                  aria-current={current === href ? "page" : undefined}
                >
                  <Icon className={styles.zoneIcon} aria-hidden="true" />
                  <span>{label}</span>
                </Link>
              </React.Fragment>
            ))}
          </nav>
        </div>
        <div className={styles.content}>
          <header className={styles.titleRow}>
            <EditorialTitle as="h1" className={styles.title}>
              {title}
            </EditorialTitle>
            {meta != null && <span className={styles.titleMeta}>{meta}</span>}
            {actions != null && <div className={styles.titleActions}>{actions}</div>}
          </header>
          {children}
        </div>
      </div>
    </PageLayout>
  );
}
