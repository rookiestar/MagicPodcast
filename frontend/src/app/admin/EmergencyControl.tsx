"use client";

import { useEffect, useRef, useState } from "react";
import styles from "./page.module.css";
import { AlertTriangleIcon } from "./GrantIcons";

// 紧急控制：与「限制为仅订阅」（单入口）明确区分——
// 紧急停用影响全部入口的新 API 请求，保留在途结算，校准/刷新/换期不解除。
// 确认弹层只呈现一层：Escape 取消，关闭后焦点恢复到触发按钮。
export default function EmergencyControl({
  stopped,
  stopping,
  stopError,
  disabled,
  onConfirm,
}: {
  stopped: boolean;
  stopping: boolean;
  stopError: string;
  disabled: boolean;
  onConfirm: () => void;
}) {
  const [confirming, setConfirming] = useState(false);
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

  return (
    <section className={styles.emergency} aria-label="紧急控制">
      <div>
        <h3 className={styles.emergencyTitle}>
          <AlertTriangleIcon className={styles.emergencyIcon} />
          紧急控制
        </h3>
        <p>
          紧急停用影响全部入口：禁止发起新 API 请求，在途费用仍会保留并结算；
          校准、刷新、换期都不会解除停用。单入口的限制见上方各入口明细。
        </p>
        {stopped && (
          <p className={styles.alertLine}>API 已紧急停用，新请求全部拒绝。</p>
        )}
        {stopError && (
          <p role="alert" className={styles.alertLine}>
            {stopError}
          </p>
        )}
      </div>
      <button
        ref={triggerRef}
        type="button"
        className="editorial-btn editorial-btn--danger"
        disabled={stopped || stopping || disabled}
        onClick={(event) => {
          if (event.isTrusted) setConfirming(true);
        }}
      >
        {stopped ? "API 已紧急停用" : stopping ? "正在停用…" : "紧急停用 API"}
      </button>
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
            className={styles.dialog}
          >
            <h4 className={styles.dialogTitle}>紧急停用 API？</h4>
            <p>
              将禁止全部入口发起新 API 请求，在途费用仍会结算。校准无法解除停用；
              恢复需要管理员在服务器侧处理。
            </p>
            <div className={styles.dialogActions}>
              <button
                ref={cancelRef}
                type="button"
                className="editorial-btn"
                onClick={() => {
                  setConfirming(false);
                  triggerRef.current?.focus();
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
                  onConfirm();
                }}
              >
                确认停用
              </button>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
