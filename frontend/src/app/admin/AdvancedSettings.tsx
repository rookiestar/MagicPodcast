"use client";

import { containDialogTab } from "@/lib/dialogTab";
import { useEffect, useRef, useState } from "react";
import { IconAdjustmentsHorizontal } from "@tabler/icons-react";
import styles from "./page.module.css";
import {
  TRIAL_LIMIT,
  optionName,
  usd,
  type Snapshot,
} from "./model";
import { AlertTriangleIcon, ChevronIcon } from "./GrantIcons";

// 高级设置（#713 T3）：默认折叠。费用明细（试用累计占用与上限、
// 已结算/待核账/处理中、预算估算）、本期已启用的档位与紧急停用。
// 收起时关键警示仍在总览上方与状态行呈现。
export default function AdvancedSettings({
  grant,
  stopped,
  stopping,
  stopError,
  selected,
  pilot,
  onConfirmStop,
}: {
  grant: Snapshot;
  stopped: boolean;
  stopping: boolean;
  stopError: string;
  selected: string[];
  pilot: boolean;
  onConfirmStop: () => void;
}) {
  const [confirming, setConfirming] = useState(false);
  const summaryRef = useRef<HTMLElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!confirming) return;
    cancelRef.current?.focus();
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.stopPropagation();
        setConfirming(false);
        triggerRef.current?.focus();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [confirming]);

  const held = grant.Held;
  const pending = grant.Pending;
  const settled = grant.Settled;
  // 预算估算剩余：与服务端一致地展示占用与上限的关系，仅作核对参考。
  const remaining = Math.max(0, TRIAL_LIMIT - grant.PilotUsed);

  return (
    <details className={styles.advanced}>
      <summary ref={summaryRef}>
        <IconAdjustmentsHorizontal size={19} stroke={1.85} aria-hidden="true" />
        <b>高级设置</b>
        <span className={styles.advancedSub}>费用明细与安全控制</span>
        <ChevronIcon className={styles.chevron} />
      </summary>
      <div className={styles.advancedBody}>
        <div className={styles.advancedRow}>
          <b>费用明细</b>
          <p className={styles.advancedLine}>
            累计试用占用 {usd(grant.PilotUsed)} / {usd(TRIAL_LIMIT)} ·
            换期不重置 · 距当前上限还剩 {usd(remaining)}
          </p>
          <p className={styles.advancedLine}>
            本期已结算 {usd(settled)}　·　待核账 {usd(pending)}　·　处理中{" "}
            {usd(held)}
          </p>
          <p className={styles.advancedNote}>
            项目预算估算剩余 {usd(grant.Available)}，另受累计上限和启用状态限制。
            {grant.PilotUsed > TRIAL_LIMIT && "历史累计占用超过当前上限，已停止新增 API 支出。待核账金额不代表实际扣费。"}
          </p>
        </div>
        <div className={styles.advancedRow}>
          <b>本期已启用的档位</b>
          <p className={styles.advancedLine}>
            {pilot && selected.length
              ? selected.map(optionName).join("、")
              : "尚未启用"}
          </p>
          <p className={styles.advancedNote}>
            点开上方功能可查看调用详情，或将该功能限制为仅使用订阅。
          </p>
        </div>
        <div className={styles.advancedRow}>
          <div>
            <b>紧急停用 API</b>
            <p className={styles.advancedNote}>
              阻止所有新的 API 请求，已发出的请求仍会结算。此页无法恢复，
              需要管理员在服务器上处理。
            </p>
            {stopped && (
              <p className={styles.stopLine}>API 已紧急停用，新请求全部拒绝。</p>
            )}
            {stopError && (
              <p role="alert" className={styles.stopLine}>
                {stopError}
              </p>
            )}
          </div>
          <button
            ref={triggerRef}
            type="button"
            className="editorial-btn editorial-btn--danger"
            disabled={stopped || stopping}
            onClick={(event) => {
              if (event.isTrusted) setConfirming(true);
            }}
          >
            <AlertTriangleIcon className={styles.emergencyIcon} />
            {stopped ? "已停用" : stopping ? "正在停用…" : "紧急停用"}
          </button>
        </div>
      </div>
      {confirming && (
        <div
          className={styles.dialogBackdrop}
          onClick={(event) => {
            if (event.target === event.currentTarget) {
              setConfirming(false);
              triggerRef.current?.focus();
            }
          }}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label="确认紧急停用"
            className={styles.balanceDialog}
            onKeyDown={containDialogTab}
          >
            <h2 className={styles.dialogTitle}>紧急停用全部 API 请求？</h2>
            <p className={styles.advancedNote}>
              所有功能都将停止发起新的 API
              请求，已发出的请求仍会结算。更新余额和换期都无法恢复，
              需要管理员在服务器上处理。
            </p>
            <div className={styles.dialogActions}>
              <button
                ref={cancelRef}
                type="button"
                className="editorial-btn"
                onClick={(event) => {
                  if (event.isTrusted) {
                    setConfirming(false);
                    triggerRef.current?.focus();
                  }
                }}
              >
                取消
              </button>
              <button
                type="button"
                className="editorial-btn editorial-btn--danger"
                onClick={(event) => {
                  if (!event.isTrusted) return;
                  setConfirming(false);
                  summaryRef.current?.focus();
                  onConfirmStop();
                }}
              >
                确认停用
              </button>
            </div>
          </div>
        </div>
      )}
    </details>
  );
}
