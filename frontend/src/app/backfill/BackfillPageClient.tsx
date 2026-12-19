"use client";

// #696 方案 A：历史补录独立分区（M1 拆分）。#700 深化：初始零选择、
// 六类筛选 + 搜索 + 跨筛选选择 + 常驻选择栏 + 预览弹层确认；
// 筛选、预览、取消都不写入。

import ManagementShell from "@/components/layout/ManagementShell";
import BackfillPanel from "@/components/import/BackfillPanel";

export default function BackfillPageClient() {
  return (
    <ManagementShell current="/backfill" title="历史补录" meta="按节目选择" className="import-page backfill-zone">
      <main className="import-main">
        <BackfillPanel />
      </main>
    </ManagementShell>
  );
}
