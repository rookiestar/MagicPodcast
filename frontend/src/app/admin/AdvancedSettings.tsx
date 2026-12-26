"use client";

import { containDialogTab } from "@/lib/dialogTab";
import { useEffect, useRef, useState } from "react";
import { IconAdjustmentsHorizontal } from "@tabler/icons-react";
import styles from "./page.module.css";
import {
  optionName,
  usd,
  type Snapshot,
} from "./model";
import { AlertTriangleIcon, ChevronIcon } from "./GrantIcons";

// 高级设置（#713 T3）：默认折叠。费用明细（本期比例与上限、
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
            本期可用比例 {grant.BudgetPercent}% · 支出上限 {usd(grant.Ceiling)} · 预算剩余 {usd(grant.Available)}
          </p>
          <p className={styles.advancedLine}>
            本期已结算 {usd(settled)}　·　待核账 {usd(pending)}　·　处理中{" "}
            {usd(held)}
          </p>
          <p className={styles.advancedNote}>
            {pending + held > 0 ? "待核账和在途费用已预留，结算后按实际费用更新。" : "通过「更新余额」调整比例，已结算金额继续计入。"}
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
