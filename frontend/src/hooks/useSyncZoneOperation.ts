"use client";

// #696 M1：同步分区专用的同步触发。复用与导入页相同的 SSE 执行与文案模块，
// 仅保留「同步已关注节目」一个动作；连点与运行中被 useExclusiveAsyncAction 挡下。

import { useCallback, useEffect, useState } from "react";
import { syncApi } from "@/lib/api";
import { removeStorageValue, writeStorageValue } from "@/lib/browserStorage";
import { STORAGE_KEYS } from "@/lib/config";
import { buildSyncErrorMessage } from "@/lib/syncOperationMessages";
import { runSseOperation, type AddSyncLog } from "@/lib/syncSseOperation";
import type { SyncLogMode } from "@/lib/syncLogState";
import { requestTypedConfirmation } from "@/lib/confirmation";
import { useExclusiveAsyncAction } from "./useExclusiveAsyncAction";

interface UseSyncZoneOperationOptions {
  addLog: AddSyncLog;
  resetLogScroll: () => void;
  startLogSession: (mode: SyncLogMode) => void;
}

export function useSyncZoneOperation({
  addLog,
  resetLogScroll,
  startLogSession,
}: UseSyncZoneOperationOptions) {
  const [syncing, setSyncing] = useState(false);
  const runExclusiveOperation = useExclusiveAsyncAction({
    isBlocked: syncing,
  });

  // 运行标记与旧导入页一致：仅同步进行中保留，刷新后据此提示状态丢失。
  useEffect(() => {
    if (syncing) writeStorageValue(STORAGE_KEYS.SYNCING, "true");
    else removeStorageValue(STORAGE_KEYS.SYNCING);
  }, [syncing]);

  const handleSync = useCallback(async () => {
    await runExclusiveOperation(async () => {
      const confirmationText = requestTypedConfirmation({
        action: "同步已关注节目",
        impact:
          "会检查全部已关注节目的 RSS，更新节目资料，并新增或更新最近 7 天内的单集；更早的历史请使用「补录历史单集」。任务在后台执行，可关闭页面。",
        phrase: "SYNC ALL",
      });
      if (!confirmationText) return;

      setSyncing(true);
      resetLogScroll();
      startLogSession("sync");

      try {
        await runSseOperation({
          mode: "sync",
          addLog,
          startMessage: "开始同步已关注节目的元数据...",
          fallbackSuccessMessage: "同步已完成",
          run: (onProgress) =>
            syncApi.syncPodcastsMetadataSSE(onProgress, confirmationText),
        });
      } catch (error) {
        console.error("同步失败:", error);
        addLog("error", buildSyncErrorMessage(error));
      } finally {
        setSyncing(false);
      }
    });
  }, [addLog, resetLogScroll, runExclusiveOperation, startLogSession]);

  return { syncing, handleSync };
}
