"use client";

import { type RefObject } from "react";
import styles from "./page.module.css";
import { amountValid, timeZoneLabel, type Snapshot } from "./model";
import { ChevronIcon } from "./GrantIcons";

// 手动校准：默认折叠，仅在用户主动展开后填写。
// 官方明细只通过用户主动点击的外链打开；保存只写入手填记录。
export default function CalibrationSection({
  open,
  grant,
  expired,
  busy,
  amount,
  expiry,
  sectionRef,
  onAmount,
  onExpiry,
  onToggle,
  onSubmit,
}: {
  open: boolean;
  grant: Snapshot | null;
  expired: boolean;
  busy: "read" | "approve" | "calibrate" | null;
  amount: string;
  expiry: string;
  sectionRef: RefObject<HTMLDivElement | null>;
  onAmount: (value: string) => void;
  onExpiry: (value: string) => void;
  onToggle: () => void;
  onSubmit: () => void;
}) {
  const renewing = !grant || !!expired;
  return (
    <div ref={sectionRef} className={styles.calibration}>
      <details open={open} className={styles.details}>
        <summary
          onClick={(event) => {
            // 受控展开：交给 onToggle 同步 header 按钮文案。
            event.preventDefault();
            if (event.isTrusted) onToggle();
          }}
        >
          <span className={styles.summaryTitle}>手动校准</span>
          <ChevronIcon className={styles.chevron} />
        </summary>
        <form
          className={styles.manual}
          onSubmit={(event) => {
            event.preventDefault();
            onSubmit();
          }}
        >
          <p>
            请对照{" "}
            <a
              href="https://platform.openai.com/settings/organization/billing/credit-grants"
              target="_blank"
              rel="noreferrer"
            >
              官方赠额明细 ↗
            </a>{" "}
            主动打开核对后填写，只计本期 Pro 赠额。保存仅记录手填数值：
            不会读取官方账单、不会自动续期、不会重置占用、不会恢复停用，也不会开启试点。
          </p>
          <label>
            剩余额度（美元，最多六位小数）
            <input
              required
              type="text"
              inputMode="decimal"
              autoComplete="off"
              value={amount}
              placeholder="0.00"
              aria-invalid={amount.length > 0 && !amountValid(amount)}
              onChange={(e) => onAmount(e.target.value)}
              disabled={!!busy}
            />
            <small>
              本期内只能确认或下调余额；输入高于当前记录时会被拒绝，原账目保留，可修正后重试。
            </small>
          </label>
          <label>
            到期时间（{timeZoneLabel()}）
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
                : "本期尚未到期：到期时间与余额一起核对，本期内不可改期，也不可调高余额。"}
            </small>
          </label>
          <button
            className="editorial-btn editorial-btn--primary"
            disabled={!!busy}
            type="submit"
          >
            {busy === "calibrate" ? "保存中…" : "保存校准"}
          </button>
        </form>
      </details>
    </div>
  );
}
