"use client";

import { type RefObject } from "react";
import styles from "./page.module.css";
import { KeyIcon, ShieldLockIcon } from "./GrantIcons";

// ShieldLockIcon 复用通用头部图标样式（无独立样式类时的内联兜底）

// 锁定初始态（#710/#732）：呈现用途说明与查看入口。
// 本机回环访问无需口令直接查看；远程来源输入管理口令。
// 不展示任何金额、授权状态或旧数据；解锁后卡片整体让位于总览。
export default function LockedPanel({
  busy,
  keyRef,
  status,
  onUnlock,
  onKeyChange,
  locked,
  localAccess,
  localResolving,
}: {
  busy: "read" | "approve" | "calibrate" | null;
  keyRef: RefObject<HTMLInputElement | null>;
  status: string;
  onUnlock: () => void;
  onKeyChange: (value: string) => void;
  locked: boolean;
  localAccess: boolean;
  localResolving: boolean;
}) {
  return (
    <section
      className={styles.lockbox}
      aria-label="查看 AI 用量与额度"
      // 解锁后保留在 DOM（口令仍驻内存供后续操作），仅视觉隐藏。
      hidden={!locked}
    >
      <h2 className={styles.lockboxTitle}>查看 AI 用量与额度</h2>
      <p className={styles.lockboxLead}>
        让单集助手、长节目提炼、人物识别与跨集人物问答优先使用 OpenAI API
        额度；额度不足或临近到期时，自动改用 Codex 订阅。
      </p>
      {localAccess ? (
        <>
          <p className={styles.lockboxSub}>
            本机访问：由仅绑定 127.0.0.1 的本机管理服务响应，无需管理口令。
            远程访问不受影响，仍需口令。
          </p>
          <div className={styles.lockboxAction}>
            <button
              className="editorial-btn editorial-btn--primary"
              type="button"
              disabled={!!busy || localResolving}
              onClick={(event) => {
                if (event.isTrusted) onUnlock();
              }}
            >
              <ShieldLockIcon />
              {localResolving
                ? "正在连接本机管理服务…"
                : busy === "read"
                  ? "正在读取…"
                  : "查看用量"}
            </button>
          </div>
        </>
      ) : (
        <>
          <p className={styles.lockboxSub}>
            输入 MagicPodcast 管理口令查看数据。无需提供 OpenAI
            密钥，页面也不会代填或保存密钥。
          </p>
          {/* 标准登录表单形态：浏览器密码管理器（iCloud 钥匙串等）可
              保存并自动填充，免去每次手输（#732 后续）。应用本身仍只
              把口令留在内存。 */}
          <form
            className={styles.lockboxRow}
            method="post"
            onSubmit={(event) => event.preventDefault()}
          >
            <label className={styles.lockboxField}>
              <span>管理口令</span>
              <input
                ref={keyRef}
                id="grant-key"
                name="password"
                autoComplete="current-password"
                type="password"
                required
                placeholder="请勿输入 OpenAI 密钥"
                disabled={!!busy}
                onChange={(e) => onKeyChange(e.target.value)}
              />
            </label>
            <button
              className="editorial-btn editorial-btn--primary"
              type="submit"
              disabled={!!busy}
              onClick={(event) => {
                if (event.isTrusted) onUnlock();
              }}
            >
              <KeyIcon />
              {busy === "read" ? "正在读取…" : "查看用量"}
            </button>
          </form>
          <small className={styles.lockboxNote}>
            口令只保存在本页内存中，不进入地址栏、日志或本地存储；可让浏览器密码管理器记住以自动填充。
          </small>
        </>
      )}
      {locked && status && (
        <p role="status" className={styles.lockboxStatus}>
          {status}
        </p>
      )}
    </section>
  );
}
