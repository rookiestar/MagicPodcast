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
  optionName,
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
        setDetail(null);
        triggerRef.current?.focus();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [detail]);

  const closeDetail = () => {
    setDetail(null);
    setRestrictStep(false);
    triggerRef.current?.focus();
  };

  const rowFor = (entry: EntryName) => entries.find((row) => row.Entry === entry);
  const usageFor = (entry: EntryName) => usage.find((row) => row.Entry === entry);
  // 当前方式：已启用且该功能至少有一个已启用档位 → API 优先；否则订阅。
  const apiFirst = (entry: EntryName) =>
    pilotActive &&
    !(rowFor(entry)?.Restricted ?? false) &&
    entryProfiles[entry].some(
      (p) => profiles.includes(p) || profiles.includes(p + "-fast"),
    );

  // 统计完整性的文字形态：桌面与手机读数共用同一状态处理，
  // 缺失显示「暂无数据」、部分缺失带「部分统计」标记，不展示虚构数值。
  const tokensText = (row: UsageRow | undefined) => {
    if (!row || row.State === "none") return "0";
    if (row.State === "missing") return "暂无数据";
    return row.State === "partial"
      ? `${thousands(row.Tokens)} · 部分统计`
      : thousands(row.Tokens);
  };

  const tokensCell = (row: UsageRow | undefined) => {
    if (!row || row.State === "none") return <span className={styles.mono}>0</span>;
    if (row.State === "missing")
      return (
        <span className={styles.usageNone} aria-label="暂无数据">
          暂无数据
        </span>
      );
    return (
      <span className={styles.mono}>
        {thousands(row.Tokens)}
        {row.State === "partial" && (
          <em className={styles.usageBadge} aria-label="部分统计">
            部分统计
          </em>
        )}
      </span>
    );
  };

  const detailRow = detail ? rowFor(detail) : null;
  const detailUsage = detail ? usageFor(detail) : null;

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
          const api = apiFirst(entry);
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
                    {api ? "API 优先" : "Codex 订阅"}
                  </span>
                </span>
              </span>
              <span className={`${styles.usageChannel} ${api ? styles.good : ""}`}>
                {api ? "API 优先" : "Codex 订阅"}
              </span>
              <span className={`${styles.right} ${styles.usageTokens}`}>{tokensCell(usageFor(entry))}</span>
              <span className={`${styles.right} ${styles.usageCostCell}`}>
                <span className={styles.mono}>{usd(row?.Cost ?? 0)}</span>
                <span className={styles.usageChannelMini}>
                  {(() => {
                    const u = usageFor(entry);
                    if (!u || u.State === "none") return "0 tokens";
                    if (u.State === "missing") return "暂无数据";
                    return `${thousands(u.Tokens)} tokens${u.State === "partial" ? " · 部分统计" : ""}`;
                  })()}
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
        按同一组织与专用项目的有效 API 回执去重累计；订阅与其他供应商不在此列。
        联网研究使用订阅，精选报告使用 DeepSeek，均不消耗这笔额度。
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
                <span className={`${styles.usageChannel} ${apiFirst(detail) ? styles.good : ""}`}>
                  {apiFirst(detail) ? "API 优先" : "Codex 订阅"}
                </span>
                <span className={styles.mono}>API 成本 {usd(detailRow.Cost)}</span>
              </div>
            )}
            <p className={styles.detailLine}>
              API token 消耗　<strong className={styles.mono}>
                {detailUsage && detailUsage.State !== "none" && detailUsage.State !== "missing"
                  ? thousands(detailUsage.Tokens)
                  : detailUsage?.State === "missing"
                    ? "暂无数据"
                    : "0"}
              </strong>
            </p>
            {detailUsage?.State === "partial" && (
              <p className={styles.detailNote}>部分请求尚无回执或回执不完整，标记为部分统计。</p>
            )}
            {detailUsage?.State === "missing" && (
              <p className={styles.detailNote}>
                有调用记录但无可追溯的 token 回执；自本版本起新增请求会保存必要计数，历史缺失部分无法追溯。
              </p>
            )}
            {detailRow && detailRow.Pending > 0 && (
              <p className={styles.detailNote}>
                另有 {usd(detailRow.Pending)} 待核账费用，已计入占用，未计入上方的 API 成本。
              </p>
            )}
            {speeds
              .filter((s) => s.Entry === detail)
              .map((s) => (
                <p key={[s.Profile, s.Channel, s.Fast, s.Actual].join("-")} className={styles.detailSpeed}>
                  {optionName(s.Profile)} ·{" "}
                  {s.Channel === "API" ? "API" : "订阅"} · 请求{s.Fast ? " Fast" : " 标准"} · 实际{" "}
                  {actualSpeed(s.Actual)} · {s.Attempts} 次
                </p>
              ))}
            {!speeds.some((s) => s.Entry === detail) && (
              <p className={styles.detailNote}>暂无实测记录 · 实际速度未知。</p>
            )}
            <p className={styles.detailNote}>
              {detailRow?.Restricted
                ? "此功能已限制为仅使用订阅；订阅不可用时此功能暂停处理，此页无法解除限制。"
                : entryProfiles[detail].length > 1
                  ? "仅已启用的档位可使用 API；后台任务仅使用标准速度。"
                  : "仅已启用的档位可使用 API，联网研究仍使用订阅。"}
            </p>
            <p className={styles.detailNote}>
              统计不含订阅调用次数；成本仅含已结算 API 费用（美元），不含预留与待核账。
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
