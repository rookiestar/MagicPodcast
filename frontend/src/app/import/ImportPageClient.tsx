"use client";

// #696 方案 A：导入订阅独立分区（M1 拆分）。原第二层页签取消；
// 同步已关注节目迁往 /sync，历史补录迁往 /backfill。本分区只负责
// 选择/拖入订阅文件、预览差异、确认导入与上次任务跟踪。

import { useEffect, useMemo, useRef, useState } from "react";
import ManagementShell from "@/components/layout/ManagementShell";
import ImportOpmlPanel from "@/components/import/ImportOpmlPanel";
import SyncLogPanel from "@/components/import/SyncLogPanel";
import ImportRetryConfirmationDialog from "@/components/import/ImportRetryConfirmationDialog";
import type { ImportEntryResult } from "@/lib/api/importTasks";
import { RETRY_CONFIRMATION_TEXT } from "@/lib/api/importTasks";
import { useImportSyncOperations } from "@/hooks/useImportSyncOperations";
import { useStableLogScroll } from "@/hooks/useStableLogScroll";
import { useSyncLogSession } from "@/hooks/useSyncLogSession";

function ImportPageContent() {
  const [retryConfirmation, setRetryConfirmation] = useState<{
    taskId: number;
    entry?: ImportEntryResult;
    count: number;
  } | null>(null);

  const {
    logs,
    logMode,
    filter,
    setFilter,
    stats,
    filteredLogs,
    addLog,
    startLogSession,
    clearLogSession,
  } = useSyncLogSession();
  const {
    autoScroll,
    logContainerRef,
    logEndRef,
    handleLogScroll,
    resetLogScroll,
    resumeAutoScroll,
  } = useStableLogScroll(filteredLogs.length);
  const {
    file,
    importing,
    preview,
    previewLoading,
    previewError,
    previewConsumed,
    latestTaskLoaded,
    canSubmitImport,
    confirmedUrls,
    lastTask,
    taskEntries,
    latestTaskError,
    countRetryableEntries,
    selectFile,
    handleFileChange,
    handleImport,
    toggleConfirmed,
    confirmAllPending,
    handleRetry,
    retryPreview,
    refreshLatestTask,
  } = useImportSyncOperations({
    addLog,
    resetLogScroll,
    startLogSession,
  });

  const operationRunning = importing;
  const requestRetryConfirmation = (entry?: ImportEntryResult) => {
    if (!lastTask) return;
    const count = entry ? 1 : countRetryableEntries(lastTask, taskEntries);
    if (count <= 0) return;
    setRetryConfirmation({ taskId: lastTask.id, entry, count });
  };
  const confirmRetry = async (confirmationText: string) => {
    const pending = retryConfirmation;
    if (!pending || !lastTask || lastTask.id !== pending.taskId) {
      setRetryConfirmation(null);
      return;
    }
    setRetryConfirmation(null);
    await handleRetry(pending.entry, confirmationText);
  };
  const liveProgress = importing && logMode === "import"
    ? [...logs].reverse().find((log) => typeof log.current === "number" && typeof log.total === "number" && log.total > 0)
    : undefined;

  // 使用当前交互阶段，不比较浏览器与服务器的时钟。
  const freshPreview =
    previewLoading || !!previewError || (!!preview && !previewConsumed);
  const stage = operationRunning
    ? "running"
    : freshPreview
      ? "preview"
      : lastTask
        ? "done"
        : "idle";

  const logPanel = (
    <aside hidden={!operationRunning && logs.length === 0} className="import-log-column" aria-label="操作日志">
      <details className="import-log-disclosure" open={operationRunning}>
        <summary>详细日志<span>{logs.length > 0 ? `${logs.length} 条记录` : "暂无本次日志"}</span></summary>
        <SyncLogPanel
          title="导入日志"
          logs={logs}
          filteredLogs={filteredLogs}
          stats={stats}
          filter={filter}
          isRunning={operationRunning}
          autoScroll={autoScroll}
          onFilterChange={setFilter}
          onLogScroll={handleLogScroll}
          onResumeAutoScroll={resumeAutoScroll}
          onClearLogs={() => {
            clearLogSession("import");
            resetLogScroll();
          }}
          logContainerRef={logContainerRef}
          logEndRef={logEndRef}
        />
      </details>
    </aside>
  );

  return (
    <main className="import-main">
      <div className="import-workspace" data-stage={stage}>
        <section className="import-operation-panel" aria-label="导入订阅设置">
          <ImportOpmlPanel
            file={file}
            disabled={operationRunning}
            importing={importing}
            preview={preview}
            previewLoading={previewLoading}
            previewError={previewError}
            canSubmitImport={canSubmitImport}
            confirmedUrls={confirmedUrls}
            lastTask={lastTask}
            taskEntries={taskEntries}
            latestTaskError={latestTaskError}
            latestTaskLoaded={latestTaskLoaded}
            previewConsumed={previewConsumed}
            onFileSelect={selectFile}
            hasNewPreview={Boolean(freshPreview)}
            liveProgress={liveProgress?.current !== undefined && liveProgress.total !== undefined ? { current: liveProgress.current, total: liveProgress.total } : undefined}
            onFileChange={handleFileChange}
            onImport={handleImport}
            onToggleConfirmed={toggleConfirmed}
            onConfirmAllPending={confirmAllPending}
            onRetry={requestRetryConfirmation}
            onRetryPreview={retryPreview}
            onRetryLatestTask={() => {
              void refreshLatestTask();
            }}
            countRetryableEntries={countRetryableEntries}
          />
        </section>
        {logPanel}
      </div>
      {retryConfirmation && lastTask && lastTask.id === retryConfirmation.taskId && (
        <ImportRetryConfirmationDialog
          task={lastTask}
          retryableCount={retryConfirmation.count}
          conflictEntry={retryConfirmation.entry}
          disabled={operationRunning}
          confirmationText={RETRY_CONFIRMATION_TEXT}
          onCancel={() => setRetryConfirmation(null)}
          onConfirm={confirmRetry}
        />
      )}
    </main>
  );
}

// M1 外壳：标题行由 ManagementShell 承担，不再有全宽重复「管理」标题条。
export default function ImportPageClient() {
  return (
    <ManagementShell current="/import" title="导入订阅" meta="OPML" className="import-page">
      <ImportPageContent />
    </ManagementShell>
  );
}
