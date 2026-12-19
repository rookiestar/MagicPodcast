"use client";

// #696 方案 A：历史补录独立分区（M1 拆分）。面向主动选择的已有节目，
// 默认零选择；筛选、预览、取消都不写入。#700 将按票深化本分区交互。

import ManagementShell from "@/components/layout/ManagementShell";
import BackfillPanel from "@/components/import/BackfillPanel";

export default function BackfillPageClient() {
  return (
    <ManagementShell current="/backfill" title="历史补录" className="import-page backfill-zone">
      <main className="import-main">
        <BackfillPanel />
      </main>
    </ManagementShell>
  );
}
