"use client";

import { type RefObject } from "react";
import styles from "./page.module.css";
import { KeyIcon, ShieldLockIcon } from "./GrantIcons";

// 未解锁初始态：只呈现口令输入与「查看账本」主入口。
// 不展示任何账本数值、未知占位或试点状态。
export default function LockedPanel({
  busy,
  keyRef,
  status,
  onUnlock,
  onKeyChange,
  locked,
}: {
  busy: "read" | "approve" | "calibrate" | null;
  keyRef: RefObject<HTMLInputElement | null>;
  status: string;
  onUnlock: () => void;
  onKeyChange: () => void;
  locked: boolean;
}) {
  return (
    <section
      className={styles.surface}
      aria-label="查看项目账本"
      // 解锁后保留在 DOM（口令仍存于该输入的内存值），仅视觉隐藏。
      hidden={!locked}
    >
      <div className={styles.surfaceHead}>
        <ShieldLockIcon className={styles.headIcon} />
        <h3 className="type-card-title">查看项目账本</h3>
      </div>
      <p className={styles.surfaceLead}>
        使用 MagicPodcast 管理口令查看赠额和通道状态。口令不会进入地址栏、日志或本地存储。
      </p>
      <div className={styles.lockedRow}>
        <label className={styles.lockedField}>
          <span>管理口令</span>
          <input
            ref={keyRef}
            id="grant-key"
            autoComplete="off"
            type="password"
            required
            placeholder="请勿输入 OpenAI 密钥"
            disabled={!!busy}
            onChange={onKeyChange}
          />
        </label>
        <button
          className="editorial-btn editorial-btn--primary"
          type="button"
          disabled={!!busy}
          onClick={(event) => {
            if (event.isTrusted) onUnlock();
          }}
        >
          <KeyIcon />
          {busy === "read" ? "正在读取…" : "查看账本"}
        </button>
      </div>
      <small className={styles.surfaceNote}>
        无需输入 OpenAI 密钥；本页不会接收任何 OpenAI 密钥。切换设备或离开页面后需重新输入。
      </small>
      {locked && (
        <p role="status" className={styles.alert}>
          {status}
        </p>
      )}
    </section>
  );
}
