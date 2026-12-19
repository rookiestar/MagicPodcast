"use client";

import styles from "./page.module.css";

export type Alert = { tone: "alert" | "warn" | "info"; text: string };

// 状态行与警示。全部平铺展示，不折叠：
// 待核账、预算预警、冻结/临期/过期、紧急停用、入口限制等一目了然。
export default function StatusLines({
  status,
  stopError,
  alerts,
}: {
  status: string;
  stopError: string;
  alerts: Alert[];
}) {
  return (
    <div className={styles.statusLines}>
      <p role="status" className={styles.statusLine}>
        {status}
      </p>
      {stopError && (
        <p role="alert" className={styles.alertLine}>
          {stopError}
        </p>
      )}
      {alerts.map((item) => (
        <p
          key={item.text}
          className={
            item.tone === "alert"
              ? styles.alertLine
              : item.tone === "warn"
                ? styles.warnLine
                : styles.infoLine
          }
        >
          {item.text}
        </p>
      ))}
    </div>
  );
}
