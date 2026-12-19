"use client";

import { IconArrowsExchange, IconCalendar, IconWallet } from "@tabler/icons-react";
import styles from "./page.module.css";
import {
  dayLabel,
  stampLabel,
  timeLabel,
  timeZoneLabel,
  usd,
  type Snapshot,
} from "./model";

// 额度总览（方案 A #710）：桌面左侧 OpenAI API 额度、右侧到期时间，
// 手机上下排列。总览只呈现手填记录的余额与到期时间，
// 不含试用额度、上限、剩余或进度条。
export default function UsageOverview({
  grant,
  expired,
  apiActive,
}: {
  grant: Snapshot;
  expired: boolean;
  apiActive: boolean;
}) {
  const source = grant.Manual
    ? "手动记录"
    : grant.Derived
      ? "官方记录 · 发放减已用"
      : "官方记录 · 单笔剩余";
  return (
    <section className={styles.hero} aria-label="OpenAI API 额度与到期时间">
      <div className={styles.heroGrid}>
        <div className={styles.heroCell}>
          <h2 className={styles.heroLabel}>
            <IconWallet size={19} stroke={1.85} aria-hidden="true" />
            OpenAI API 额度
            <em className={styles.heroSource}>{source}</em>
          </h2>
          <p className={styles.heroNum}>{usd(grant.Remaining)}</p>
          <p className={styles.heroMeta}>{stampLabel(grant.Observed)} 更新</p>
        </div>
        <div className={styles.heroCell}>
          <h2 className={styles.heroLabel}>
            <IconCalendar size={19} stroke={1.85} aria-hidden="true" />
            到期时间
          </h2>
          <p className={styles.heroNum}>
            {dayLabel(grant.Expires)}
            <span className={styles.heroNumSmall}>
              {timeLabel(grant.Expires)} · {timeZoneLabel()}
            </span>
          </p>
          <p className={styles.heroMeta}>
            {expired ? (
              <strong className={styles.heroExpired}>赠额已到期</strong>
            ) : (
              "手动登记，不会自动同步"
            )}
          </p>
        </div>
      </div>
      {apiActive && (
        <p className={styles.heroCallout}>
          <IconArrowsExchange size={17} stroke={1.85} aria-hidden="true" />
          额度不足或临近到期时，自动改用 Codex 订阅；订阅也不可用时，
          相关任务按现有暂停规则处理。
        </p>
      )}
    </section>
  );
}
