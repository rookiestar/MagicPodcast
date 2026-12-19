"use client";

import { useEffect, useRef } from "react";
import { containDialogTab } from "@/lib/dialogTab";
import styles from "./page.module.css";
import { amountValid, timeZoneLabel, type Snapshot } from "./model";

// 登记与更新共用一个弹窗（方案 A #710）：主动打开官方 Credit grants
// 核对后，只记录本期 Pro 赠送的余额。本期只能确认或下调，不能改期；
// 已过期（或尚无记录）才可录入新一期。保存不启用、不恢复、不重置占用。
export default function BalanceDialog({
  open,
  renewing,
  grant,
  busy,
  amount,
  expiry,
  error,
  onAmount,
  onExpiry,
  onClose,
  onSubmit,
}: {
  open: boolean;
  renewing: boolean;
  grant: Snapshot | null;
  busy: "read" | "approve" | "calibrate" | null;
  amount: string;
  expiry: string;
  error: string;
  onAmount: (value: string) => void;
  onExpiry: (value: string) => void;
  onClose: () => void;
  onSubmit: () => void;
}) {
  const cancelRef = useRef<HTMLButtonElement>(null);
  const amountRef = useRef<HTMLInputElement>(null);

  // 初始聚焦只在弹窗打开时执行一次：父组件的重渲染（如每分钟的
  // 时间戳刷新）不得把焦点从正在编辑的字段抢回（评审 P2 修复）。
  useEffect(() => {
    if (!open) return;
    amountRef.current?.focus();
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

  // 下调时提前说明不可自行调回；调高在提交前就被拒绝。
  const lowered =
    !renewing && grant && amountValid(amount) && Number(amount) * 1e6 < grant.Remaining;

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
        aria-label={renewing ? "登记 OpenAI API 额度" : "更新 API 余额"}
        className={styles.balanceDialog}
        onKeyDown={containDialogTab}
      >
        <h2 className={styles.dialogTitle} id="balance-dialog-title">
          {renewing ? "登记 OpenAI API 额度" : "更新 API 余额"}
        </h2>
        <form
          className={styles.balanceForm}
          onSubmit={(event) => {
            event.preventDefault();
            onSubmit();
          }}
        >
          <p className={styles.balanceIntro}>
            请先在{" "}
            <a
              href="https://platform.openai.com/settings/organization/billing/credit-grants"
              target="_blank"
              rel="noreferrer"
            >
              官方 Credit grants 明细 ↗
            </a>{" "}
            主动核对本期 Pro 赠送的 API 额度（不含购买余额），再在此记录。
            保存只写入手填数值，不会自动启用 API。
          </p>
          <label className={styles.balanceField}>
            <span>剩余额度（美元，最多六位小数）</span>
            <input
              ref={amountRef}
              required
              type="text"
              inputMode="decimal"
              autoComplete="off"
              value={amount}
              placeholder="例如 29.00"
              aria-invalid={amount.length > 0 && !amountValid(amount)}
              onChange={(e) => onAmount(e.target.value)}
              disabled={!!busy}
            />
            <small>
              {lowered
                ? "本期只能确认或下调余额；下调后无法自行调回，请核对数字。"
                : renewing
                  ? "只计本期 Pro 赠送的额度，不含购买余额。"
                  : "本期内只能确认或下调余额；输入高于当前记录时会被拒绝，原账目保留。"}
            </small>
          </label>
          <label className={styles.balanceField}>
            <span>到期时间（{timeZoneLabel()}）</span>
            <input
              type="datetime-local"
              required
              step="1"
              value={expiry}
              aria-disabled={!renewing}
              onChange={(e) => onExpiry(e.target.value)}
              disabled={!!busy || !renewing}
            />
            <small>
              {renewing
                ? "本期赠额已到期（或尚无记录），可录入新一期到期时间。"
                : "本期尚未到期：到期时间本期内不可更改，仅随余额一起确认。"}
            </small>
          </label>
          {error && (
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
              type="submit"
              className="editorial-btn editorial-btn--primary"
              disabled={!!busy}
            >
              {busy === "calibrate" ? "正在保存…" : "保存记录"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
