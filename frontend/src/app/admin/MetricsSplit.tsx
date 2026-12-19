"use client";

import styles from "./page.module.css";
import { date, timeZoneLabel, usd, type Snapshot } from "./model";

// 解锁后核心区：桌面并列、手机纵排的两块大数字。
// 左：上次核对的 Pro 赠额余额；右：项目预算余量（估算）。
export default function MetricsSplit({
  grant,
  blocked,
  expired,
}: {
  grant: Snapshot | null;
  blocked: boolean;
  expired: boolean;
}) {
  const source = grant
    ? grant.Manual
      ? "手动填写 · 未经官方核验"
      : grant.Derived
        ? "官方赠额 · 发放减已用"
        : "官方赠额 · 单笔剩余"
    : "";
  return (
    <section className={styles.metrics} aria-label="赠额与预算余量">
      <div className={styles.metric}>
        <small>上次核对的 Pro 赠额余额</small>
        <strong className={styles.big}>
          {grant ? usd(grant.Remaining) : "未校准"}
        </strong>
        {grant ? (
          <small>
            {date(grant.Expires)} 到期 ·{" "}
            {expired ? "已过期" : `本机时区 ${timeZoneLabel()}`}
          </small>
        ) : (
          <small>暂无校准记录，可在下方手动校准录入本期账目</small>
        )}
      </div>
      <div className={styles.metric}>
        <small>项目预算余量（估算）</small>
        <strong className={styles.big}>
          {grant ? usd(blocked ? 0 : grant.Available) : "—"}
        </strong>
        {grant ? (
          <small>
            与 $3 试点累计限额分开核算
            {blocked ? " · 已暂停新增支出" : ""}
          </small>
        ) : (
          <small>校准后按项目上限与占用自动估算</small>
        )}
      </div>
      {grant && (
        <small className={styles.sourceNote}>数据来源：{source}</small>
      )}
    </section>
  );
}
