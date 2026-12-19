"use client";

import styles from "./page.module.css";
import {
  entryOrder,
  names,
  profiles,
  usd,
  type EntryName,
  type EntryRow,
  type Speed,
} from "./model";
import { ChevronIcon } from "./GrantIcons";

const actualSpeed = (actual: string) =>
  actual === "Standard" ? "标准" : actual === "Fast" ? "Fast" : "未知";

// 四个入口（人物识别/长节目提炼/单集助手/跨集人物问答）分别显示
// 通道、次数、费用、切换、请求速度与实际速度；未知如实显示「未知」。
// 「限制为仅订阅」只影响选中入口，与紧急停用（全部 API）视觉与文案区分。
export default function EntryList({
  entries,
  speeds,
  stopped,
  stopping,
  busy,
  loaded,
  onRestrict,
}: {
  entries: EntryRow[];
  speeds: Speed[];
  stopped: boolean;
  stopping: boolean;
  busy: "read" | "approve" | "calibrate" | null;
  loaded: boolean;
  onRestrict: (entry: EntryName) => void;
}) {
  const rows = entryOrder
    .map((name) => entries.find((row) => row.Entry === name))
    .filter((row): row is EntryRow => !!row);
  if (!rows.length || !loaded) return null;
  return (
    <div className={styles.entryList}>
      {rows.map((row) => (
        <details key={row.Entry} className={styles.entryItem}>
          <summary>
            <span className={styles.entryName}>{names[row.Entry]}</span>
            <span className={styles.entryCounts}>
              {row.Restricted && <em className={styles.entryBadge}>仅订阅</em>}
              API {row.API} 次 · 订阅 {row.Subscription} 次
            </span>
            <ChevronIcon className={styles.chevron} />
          </summary>
          <div className={styles.entryBody}>
            <p>
              切换 {row.Switched} 次 · 已结算 {usd(row.Cost)} · 待核账{" "}
              {usd(row.Pending)}
            </p>
            {speeds
              .filter((s) => s.Entry === row.Entry)
              .map((s) => (
                <p
                  key={[s.Profile, s.Channel, s.Fast, s.Actual].join("-")}
                  className={styles.speedLine}
                >
                  {profiles[s.Profile] ?? "未知档位"} ·{" "}
                  {s.Channel === "API" ? "API" : "订阅"} · 请求
                  {s.Fast ? " Fast" : " 标准"} · 实际 {actualSpeed(s.Actual)} ·{" "}
                  {s.Attempts} 次
                </p>
              ))}
            {!speeds.some((s) => s.Entry === row.Entry) && (
              <p className={styles.speedLine}>暂无实测记录 · 速度未知</p>
            )}
            <div className={styles.entryAction}>
              <button
                type="button"
                className="editorial-btn"
                disabled={row.Restricted || stopped || stopping || !!busy}
                aria-label={
                  names[row.Entry] +
                  (row.Restricted ? "已限制为仅订阅" : "限制为仅订阅")
                }
                onClick={(event) => {
                  if (event.isTrusted) onRestrict(row.Entry);
                }}
              >
                {row.Restricted ? "已限制为仅订阅" : "限制为仅订阅"}
              </button>
              <small>
                只影响{names[row.Entry]}
                ：订阅不可用时该入口停止处理，此页无法解除限制。
              </small>
            </div>
          </div>
        </details>
      ))}
      <p className={styles.entryFoot}>
        仅统计新通道；研究用订阅的回答可用 API，订阅不返回实际速度（如实显示未知）。
      </p>
    </div>
  );
}
