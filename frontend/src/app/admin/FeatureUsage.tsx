"use client";

import {
  IconFileText,
  IconMessageCircle,
  IconMessages,
  IconUsers,
} from "@tabler/icons-react";
import { containDialogTab } from "@/lib/dialogTab";
import { useEffect, useRef, useState } from "react";
import styles from "./page.module.css";
import {
  entryProfiles,
  names,
  options,
  profiles as profilesById,
  optionName,
  listCost,
  thousands,
  usageOrder,
  usd,
  type EntryName,
  type EntryRow,
  type Speed,
  type UsageRow,
} from "./model";
import { ChevronIcon } from "./GrantIcons";

// 功能用量（#712 T2）：固定四个功能，对照真实 API token 消耗与已结算
// API 成本。桌面四列（功能/当前方式/API token 消耗/API 成本）数值右对齐；
// 手机左侧名称与方式、右侧成本与 token 数。整行打开详情；订阅调用次数
// 不在本页统计。详情内提供「限制为仅订阅」（与紧急停用分开确认，
// 同一弹层内切换确认步骤，不嵌套弹窗）。

const entryIcons: Record<EntryName, typeof IconUsers> = {
  episode: IconMessageCircle,
  synthesis: IconFileText,
  identity: IconUsers,
  persona: IconMessages,
};

const actualSpeed = (actual: string) =>
  actual === "Standard" ? "标准" : actual === "Fast" ? "Fast" : "未知";

export default function FeatureUsage({
  entries,
  usage,
  speeds,
  profiles,
  pilotActive,
  stopped,
  stopping,
  busy,
  onRestrict,
}: {
  entries: EntryRow[];
  usage: UsageRow[];
  speeds: Speed[];
  profiles: string[];
  pilotActive: boolean;
  stopped: boolean;
  stopping: boolean;
  busy: "read" | "approve" | "calibrate" | null;
  onRestrict: (entry: EntryName) => void;
}) {
  const [detail, setDetail] = useState<EntryName | null>(null);
  const [restrictStep, setRestrictStep] = useState(false);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!detail) return;
    cancelRef.current?.focus();
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.stopPropagation();
        setRestrictStep(false);
        setDetail(null);
        triggerRef.current?.focus();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [detail, restrictStep]);

  const closeDetail = () => {
    setDetail(null);
    setRestrictStep(false);
    triggerRef.current?.focus();
  };

  const rowFor = (entry: EntryName) => entries.find((row) => row.Entry === entry);
  const usageFor = (entry: EntryName) => usage.find((row) => row.Entry === entry);
  const modeFor = (entry: EntryName) => {
    const relevant = options.filter((id) => entryProfiles[entry].includes(id.replace(/-fast$/, "")));
    const active = pilotActive && rowFor(entry)?.Restricted === false
      ? relevant.filter((id) => profiles.includes(id))
      : [];
    return {
      active,
      label: !active.length
        ? "Codex 订阅"
        : active.length === relevant.length ? "API 优先" : "部分档位 API 优先",
    };
  };

  const tokensCell = (row: UsageRow | undefined, mobile = false) => {
    if (!row || row.State === "missing") return <span className={styles.usageNone}>暂无数据</span>;
    return (
      <span className={mobile ? undefined : styles.mono}>
        {thousands(row.Tokens)}{mobile && " tokens"}
        {row.State === "partial" && (
          <em className={styles.usageBadge}>部分统计</em>
        )}
      </span>
    );
  };

  const detailRow = detail ? rowFor(detail) : null;
  const detailUsage = detail ? usageFor(detail) : undefined;
  const mode = detail ? modeFor(detail) : null;
  const detailSpeeds = speeds.filter((s) => s.Entry === detail);

  return (
    <section className={styles.featureUsage} aria-label="功能用量">
      <div className={styles.sectionHead}>
        <h2>功能用量</h2>
        <small>本项目累计 · 美元</small>
      </div>
      <div className={styles.usageTable}>
        <div className={styles.usageHead} aria-hidden="true">
          <span>功能</span>
          <span>当前方式</span>
          <span className={styles.right}>API token 消耗</span>
          <span className={styles.right}>API 成本</span>
          <span />
        </div>
        {usageOrder.map((entry) => {
          const row = rowFor(entry);
          const Icon = entryIcons[entry];
          const { label, active } = modeFor(entry);
          const api = active.length > 0;
          return (
            <button
              key={entry}
              type="button"
              ref={detail === entry ? triggerRef : undefined}
              className={styles.usageRow}
              aria-haspopup="dialog"
              aria-expanded={detail === entry}
              onClick={(event) => {
                if (!event.isTrusted) return;
                setRestrictStep(false);
                setDetail(entry);
              }}
            >
              <span className={styles.usageName}>
                <span className={`${styles.usageIcon} ${api ? styles.usageIconOk : ""}`}>
                  <Icon size={19} stroke={1.85} aria-hidden="true" />
                </span>
                <span className={styles.usageNameText}>
                  <b>{names[entry]}</b>
                  <span className={`${styles.usageChannelMini} ${api ? styles.good : ""}`}>
                    {label}
                  </span>
                </span>
              </span>
              <span className={`${styles.usageChannel} ${api ? styles.good : ""}`}>
                {label}
              </span>
              <span className={`${styles.right} ${styles.usageTokens}`}>{tokensCell(usageFor(entry))}</span>
              <span className={`${styles.right} ${styles.usageCostCell}`}>
                <span className={styles.mono}>{row ? listCost(row.Cost) : "暂无数据"}</span>
                <span className={styles.usageChannelMini}>
                  {tokensCell(usageFor(entry), true)}
                </span>
              </span>
              <span className={styles.usageArrow}>
                <ChevronIcon className={styles.chevronRight} />
              </span>
            </button>
          );
        })}
      </div>
      <p className={styles.usageFoot}>
        仅统计本项目的 OpenAI API 用量。联网研究与 DeepSeek 精选报告不消耗这笔额度。
      </p>

      {detail && (
        <div
          className={styles.dialogBackdrop}
          onClick={(event) => {
            if (event.target === event.currentTarget) closeDetail();
          }}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label={`${names[detail]}调用详情`}
            className={styles.balanceDialog}
            onKeyDown={containDialogTab}
          >
            <h2 className={styles.dialogTitle}>{names[detail]}</h2>
            {detailRow && (
              <div className={styles.detailStatus}>
                <span className={mode?.active.length ? styles.good : undefined}>
                  {mode?.label}
                </span>
                <span className={styles.mono}>API 成本 {usd(detailRow.Cost)}</span>
              </div>
            )}
            <p className={styles.detailLine}>
              API token 消耗　<strong className={styles.mono}>
                {!detailUsage || detailUsage.State === "missing" ? "暂无数据" : thousands(detailUsage.Tokens)}
              </strong>
            </p>
            {detailUsage?.State === "partial" && (
              <p className={styles.detailNote}>部分请求尚无回执或回执不完整，标记为部分统计。</p>
            )}
            {(!detailUsage || detailUsage.State === "missing") && (
              <p className={styles.detailNote}>
                缺少完整的 token 回执，无法确认消耗量。新增请求会保存必要计数。
              </p>
            )}
            {detailRow && detailRow.Pending > 0 && (
              <p className={styles.detailNote}>
                另有 {usd(detailRow.Pending)} 待核账费用，已计入占用，未计入上方的 API 成本。
              </p>
            )}
            {detailRow && <p className={styles.detailLine}>切换次数 · {detailRow.Switched} 次</p>}
            {!!mode?.active.length && (
              <p className={styles.detailNote}>API 档位 · {mode.active.map(optionName).join("、")}</p>
            )}
            {detailSpeeds.length ? (
              <details className={styles.speedDetails}>
                <summary>档位与速度明细</summary>
                {detailSpeeds.map((s) => (
                  <p key={[s.Profile, s.Channel, s.Fast, s.Actual].join("-")} className={styles.detailSpeed}>
                    {profilesById[s.Profile] ?? "未知档位"} ·{" "}
                    {s.Channel === "API" ? "API" : "订阅"} · 请求{s.Fast ? " Fast" : " 标准"} · 实际{" "}
                    {actualSpeed(s.Actual)}
                    {s.Channel === "API" && ` · ${s.Attempts} 次`}
                  </p>
                ))}
              </details>
            ) : (
              <p className={styles.detailNote}>暂无实测记录 · 实际速度未知。</p>
            )}
            <p className={styles.detailNote}>
              {detailRow?.Restricted
                ? "此功能已限制为仅使用订阅；订阅不可用时此功能暂停处理，此页无法解除限制。"
                : entryProfiles[detail].length > 1
                  ? "仅已启用的档位可使用 API，联网研究仍使用订阅。"
                  : "后台任务仅使用标准速度。"}
            </p>
            <p className={styles.detailNote}>
              API 成本仅含已结算费用，未计入预留和待核账金额。
            </p>
            {!restrictStep ? (
              <div className={styles.dialogActions}>
                <button
                  ref={cancelRef}
                  type="button"
                  className="editorial-btn"
                  onClick={(event) => {
                    if (event.isTrusted) closeDetail();
                  }}
                >
                  关闭
                </button>
                {detailRow && !detailRow.Restricted && !stopped && (
                  <button
                    type="button"
                    className="editorial-btn editorial-btn--danger"
                    disabled={stopping || !!busy}
                    onClick={(event) => {
                      if (!event.isTrusted) return;
                      setRestrictStep(true);
                    }}
                  >
                    限制为仅订阅
                  </button>
                )}
              </div>
            ) : (
              <div>
                <p role="alert" className={styles.balanceError}>
                  只影响「{names[detail]}
                  」。订阅不可用时，此功能将暂停处理。此页无法解除限制。
                </p>
                <div className={styles.dialogActions}>
                  <button
                    ref={cancelRef}
                    type="button"
                    className="editorial-btn"
                    onClick={(event) => {
                      if (!event.isTrusted) return;
                      setRestrictStep(false);
                    }}
                  >
                    取消
                  </button>
                  <button
                    type="button"
                    className="editorial-btn editorial-btn--danger"
                    disabled={stopping || !!busy}
                    onClick={(event) => {
                      if (!event.isTrusted) return;
                      setRestrictStep(false);
                      closeDetail();
                      onRestrict(detail);
                    }}
                  >
                    确认限制
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </section>
  );
}
