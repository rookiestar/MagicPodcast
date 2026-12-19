"use client";

// #696 方案 A：同步节目独立分区（M1 拆分）。覆盖全部已关注节目最近 7 天，
// 批次进度、未完成原因与同步日志都在本分区呈现；历史补录在 /backfill。

import ManagementShell from "@/components/layout/ManagementShell";
import SyncMetadataPanel from "@/components/import/SyncMetadataPanel";
import SyncBatchTaskPanel from "@/components/import/SyncBatchTaskPanel";
import SyncLogPanel from "@/components/import/SyncLogPanel";
import { useSyncZoneOperation } from "@/hooks/useSyncZoneOperation";
import { useStableLogScroll } from "@/hooks/useStableLogScroll";
import { useSyncLogSession } from "@/hooks/useSyncLogSession";

export default function SyncPageClient() {
  const {
    logs,
    filter,
    setFilter,
    stats,
    filteredLogs,
    addLog,
    startLogSession,
    clearLogSession,
  } = useSyncLogSession("sync");
  const {
    autoScroll,
    logContainerRef,
    logEndRef,
    handleLogScroll,
    resetLogScroll,
    resumeAutoScroll,
  } = useStableLogScroll(filteredLogs.length);
  const { syncing, handleSync } = useSyncZoneOperation({
    addLog,
    resetLogScroll,
    startLogSession,
  });

  return (
    <ManagementShell current="/sync" title="同步节目" meta="最近 7 天" className="import-page sync-zone" actions={
          <SyncMetadataPanel
            disabled={syncing}
            syncing={syncing}
            onSync={handleSync}
          />
    }>
    <main className="import-main">
      <div className="import-workspace" data-stage={syncing ? "running" : "idle"}>
        <section className="import-operation-panel" aria-label="同步节目设置">
          <p className="import-guidance-copy">检查全部已关注节目的 RSS，更新节目资料及任务开始前最近 7 天的单集。</p>
          <SyncBatchTaskPanel refreshKey={syncing ? 1 : 0} />
        </section>
        <aside hidden={!syncing && logs.length === 0} className="import-log-column" aria-label="同步日志">
          <details className="import-log-disclosure" open={syncing}>
            <summary>详细日志<span>{logs.length > 0 ? `${logs.length} 条记录` : "暂无本次日志"}</span></summary>
            <SyncLogPanel
              title="同步日志"
              logs={logs}
              filteredLogs={filteredLogs}
              stats={stats}
              filter={filter}
              isRunning={syncing}
              autoScroll={autoScroll}
              onFilterChange={setFilter}
              onLogScroll={handleLogScroll}
              onResumeAutoScroll={resumeAutoScroll}
              onClearLogs={() => {
                clearLogSession("sync");
                resetLogScroll();
              }}
              logContainerRef={logContainerRef}
              logEndRef={logEndRef}
            />
          </details>
        </aside>
      </div>
    </main>
    </ManagementShell>
  );
}
