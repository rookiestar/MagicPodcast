"use client";

import { useEffect, useRef } from "react";
import { containDialogTab } from "@/lib/dialogTab";
import styles from "./page.module.css";
import { validPercent, usd, amountValid, timeZoneLabel, type Snapshot } from "./model";

// 登记与更新共用一个弹窗（方案 A #710）：主动打开官方 Credit grants
// 核对后，只记录本期 Pro 赠送的余额。本期只能确认或下调，不能改期；
// 已过期（或尚无记录）才可录入新一期。保存不启用、不恢复、不重置占用。
export default function BalanceDialog({
  open,
  renewing,
  grant,
  busy,
  amount,
  pilot,
  percent,
  onPercent,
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
  pilot: boolean;
  percent: string;
  onPercent: (value: string) => void;
  expiry: string;
  error: string;
  onAmount: (value: string) => void;
  onExpiry: (value: string) => void;
  onClose: () => void;
  onSubmit: (confirmedCeiling?: number) => void;
}) {
  const cancelRef = useRef<HTMLButtonElement>(null);
  const amountRef = useRef<HTMLInputElement>(null);

  // 初始聚焦只在弹窗打开时执行一次：父组件的重渲染（如每分钟的
  // 时间戳刷新）不得把焦点从正在编辑的字段抢回（评审 P2 修复）。
  useEffect(() => {
    if (!open) return;
    amountRef.current?.focus();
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

  const initial = renewing
    ? (amountValid(amount) ? Math.round(Number(amount) * 1e6) : null)
    : grant?.Initial;
  // Split before multiplying to keep microdollars exact for large balances.
  const ratio = Number(percent);
  const limit = initial != null && validPercent(percent)
    ? Math.floor(initial / 100) * ratio + Math.floor(((initial % 100) * ratio) / 100)
    : null;
  const raising = open && !renewing && pilot && grant && limit !== null && limit > grant.Ceiling;
  const lowered =
    !renewing && grant && amountValid(amount) && Math.round(Number(amount) * 1e6) < grant.Remaining;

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
            if (raising && !new FormData(event.currentTarget).has("limits")) return;
            onSubmit(raising ? limit : undefined);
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
            核对本期 Pro 赠额。只调比例时可直接保存，已启用的 API 随新预算生效。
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
              placeholder="例如 100.00"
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
            <span>本期可用比例（%）</span>
            <input
              required
              type="text"
              aria-label="本期可用比例（%）"
              aria-describedby="budget-preview"
              inputMode="numeric"
              autoComplete="off"
              value={percent}
              aria-invalid={!validPercent(percent)}
              disabled={!!busy}
              onChange={(event) => onPercent(event.target.value)}
            />
            <small id="budget-preview" aria-live="polite">
              {!validPercent(percent) ? "请输入 0 到 100 之间的整数。" :
                limit !== null && initial != null
                  ? `支出上限 ${usd(limit)} · 预留缓冲 ${usd(initial - limit)}`
                  : "默认 99%，可填 0 到 100 的整数。"}
            </small>
            <small>
              按{limit !== null && initial != null ? `期初额度 ${usd(initial)}` : "期初额度"}计算，下期沿用。
              {ratio === 0 && validPercent(percent) && "0% 暂停新的 API 请求。"}
              {ratio === 100 && "100% 不留缓冲。"}
              {!renewing && grant && limit !== null && limit <= grant.Settled + grant.Pending + grant.Held && ratio > 0 &&
                "已用和预留已达到新上限，将暂停新增 API 请求。"}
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
          {raising && (
            <label key={limit} className={styles.checkRow}>
              <input type="checkbox" name="limits" required disabled={!!busy} />
              <span>已核对项目和密钥限额，确认将本期支出上限调至 {usd(limit)}。</span>
            </label>
          )}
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
              disabled={!!busy || !validPercent(percent)}
            >
              {busy === "calibrate" ? "正在保存…" : "保存记录"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
