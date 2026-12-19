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

function SyncPageContent() {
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
    <main className="import-main">
      <div className="import-workspace" data-stage={syncing ? "running" : "idle"}>
        <section className="import-operation-panel" aria-label="同步节目设置">
          <SyncMetadataPanel
            disabled={syncing}
            syncing={syncing}
            onSync={handleSync}
          />
          <SyncBatchTaskPanel refreshKey={syncing ? 1 : 0} />
        </section>
        <aside className="import-log-column" aria-label="同步日志">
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
  );
}

export default function SyncPageClient() {
  return (
    <ManagementShell current="/sync" title="同步节目" className="import-page sync-zone">
      <SyncPageContent />
    </ManagementShell>
  );
}
