"use client";

import { containDialogTab } from "@/lib/dialogTab";
import { useEffect, useRef } from "react";
import styles from "./page.module.css";
import {
  checks,
  optionName,
  options,
  usd,
  type Snapshot,
} from "./model";

// 启用试用（#713 T3）：与登记余额完全分开的独立弹窗。五项风险确认 +
// 已验证档位选择；先标准后 Fast（撤销标准连带清除 Fast）、后台仅标准、
// 本期启用后不可追加；费用未决期间阻断并说明原因。
export default function EnableDialog({
  open,
  grant,
  busy,
  confirmed,
  selected,
  error,
  onConfirm,
  onSelect,
  onClose,
  onApprove,
}: {
  open: boolean;
  grant: Snapshot;
  busy: "read" | "approve" | "calibrate" | null;
  confirmed: Record<string, boolean>;
  selected: string[];
  error: string;
  onConfirm: (next: Record<string, boolean>) => void;
  onSelect: (next: string[]) => void;
  onClose: () => void;
  onApprove: () => void;
}) {
  const cancelRef = useRef<HTMLButtonElement>(null);

  // 初始聚焦只在弹窗打开时执行一次：勾选档位或确认项会更新父组件状态，
  // 焦点不得被抢回底部按钮，否则键盘用户无法连续勾选（评审 P2 修复）。
  useEffect(() => {
    if (!open) return;
    cancelRef.current?.focus();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.stopPropagation();
        onClose();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [open, onClose]);

  const undecided = grant.Pending > 0 || grant.Held > 0;
  const allConfirmed = Object.keys(checks).every((k) => confirmed[k]);

  return (
    <div
      className={styles.dialogBackdrop}
      hidden={!open}
      onClick={(event) => {
        if (event.target === event.currentTarget) onClose();
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label="启用本期 API 试点"
        className={styles.balanceDialog}
        onKeyDown={containDialogTab}
      >
        <h2 className={styles.dialogTitle}>启用 API</h2>
        <div className={styles.balanceForm}>
          <p className={styles.balanceIntro}>
            四项功能共用 $3 累计限额，本期启用后不能追加档位。仅可选择已经通过
            API 与订阅双通道实测的组合。
          </p>
          <b className={styles.enableGroupTitle}>已验证的标准档位</b>
          <ul className={styles.checkList}>
            {options.map((id) => (
              <li key={id}>
                <label className={styles.checkRow}>
                  <input
                    type="checkbox"
                    checked={selected.includes(id)}
                    disabled={
                      !!busy ||
                      (id.endsWith("-fast") &&
                        !selected.includes(id.slice(0, -5)))
                    }
                    onChange={(e) =>
                      onSelect(
                        e.target.checked
                          ? [...selected, id]
                          : selected.filter(
                              (v) => v !== id && v !== id + "-fast",
                            ),
                      )
                    }
                  />
                  <span>{optionName(id)}</span>
                </label>
              </li>
            ))}
          </ul>
          <p className={styles.advancedNote}>
            先标准后 Fast；撤销标准会连带清除对应 Fast。后台任务仅使用标准速度。
          </p>
          <b className={styles.enableGroupTitle}>请逐项确认</b>
          <ul className={styles.checkList}>
            {Object.entries(checks).map(([id, label]) => (
              <li key={id}>
                <label className={styles.checkRow}>
                  <input
                    type="checkbox"
                    checked={!!confirmed[id]}
                    disabled={!!busy}
                    onChange={(e) =>
                      onConfirm({ ...confirmed, [id]: e.target.checked })
                    }
                  />
                  <span>{label}</span>
                </label>
              </li>
            ))}
          </ul>
          {undecided && (
            <p role="alert" className={styles.balanceError}>
              存在待核账或在途费用（待核账 {usd(grant.Pending)} / 在途{" "}
              {usd(grant.Held)}）。费用未决期间无法启用，请先核账。
            </p>
          )}
          {error && !undecided && (
            <p role="alert" className={styles.balanceError}>
              {error}
            </p>
          )}
          <div className={styles.dialogActions}>
            <button
              ref={cancelRef}
              type="button"
              className="editorial-btn"
              onClick={(event) => {
                if (event.isTrusted) onClose();
              }}
            >
              取消
            </button>
            <button
              type="button"
              className="editorial-btn editorial-btn--primary"
              disabled={!selected.length || !!busy || undecided || !allConfirmed}
              onClick={(event) => {
                if (!event.isTrusted) return;
                onApprove();
              }}
            >
              {busy === "approve" ? "正在核对…" : "启用 $3 试用"}
            </button>
          </div>
          {!allConfirmed && (
            <small className={styles.advancedNote}>
              勾选全部五项条件并至少选择一个档位后才能启用。
            </small>
          )}
        </div>
      </div>
    </div>
  );
}
