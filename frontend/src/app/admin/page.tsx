"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import ManagementShell from "@/components/layout/ManagementShell";
import styles from "./page.module.css";
import {
  type EntryName,
  type EntryRow,
  type Snapshot,
  type Speed,
  TRIAL_LIMIT,
  amountValid,
  errors,
  names,
  optionName,
  usd,
} from "./model";
import { LockIcon, PencilIcon, ChevronIcon } from "./GrantIcons";
import LockedPanel from "./LockedPanel";
import MetricsSplit from "./MetricsSplit";
import StatusLines from "./StatusLines";
import LedgerDetails from "./LedgerDetails";
import CalibrationSection from "./CalibrationSection";
import PilotApproval from "./PilotApproval";
import EntryList from "./EntryList";
import EmergencyControl from "./EmergencyControl";

export default function AdminPage() {
  const [editing, setEditing] = useState(false);
  const [amount, setAmount] = useState("");
  const [expiry, setExpiry] = useState("");
  const [speeds, setSpeeds] = useState<Speed[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [entries, setEntries] = useState<EntryRow[]>([]);
  const [grant, setGrant] = useState<Snapshot | null>(null);
  const [status, setStatus] = useState("");
  const [confirmed, setConfirmed] = useState<Record<string, boolean>>({});
  const [configured, setConfigured] = useState(false);
  const [pilot, setPilot] = useState(false);
  const [busy, setBusy] = useState<"read" | "approve" | "calibrate" | null>(
    null,
  );
  const [stopped, setStopped] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [stopError, setStopError] = useState("");
  const [unknown, setUnknown] = useState(false);
  const [unverified, setUnverified] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [now, setNow] = useState(0);
  const key = useRef<HTMLInputElement>(null);
  const active = useRef<AbortController | null>(null);
  // 请求代次：锁定/切离/改口令清空账本时自增，使迟到的响应不再回填状态
  // （#703 评审：清空必须同时取消并失效在途请求）。
  const generation = useRef(0);
  const calibrationRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    // Only update local age indicators. No background reads or renewal.
    const timer = setInterval(() => setNow(Date.now()), 60000);
    return () => {
      clearInterval(timer);
      active.current?.abort();
    };
  }, []);

  // 丢弃已解锁内容与未提交授权（保留正在输入的口令，供修正后重试）。
  const clearLedger = useCallback(() => {
    generation.current += 1;
    active.current?.abort();
    setEditing(false);
    setAmount("");
    setExpiry("");
    setSpeeds([]);
    setSelected([]);
    setEntries([]);
    setConfirmed({});
    setPilot(false);
    setStopped(false);
    setUnknown(false);
    setUnverified(false);
    setStopError("");
    setGrant(null);
    setLoaded(false);
    setConfigured(false);
    setStatus("");
  }, []);

  // 锁定：在丢弃内容之外同时清空口令本身。口令只存在于内存 ref。
  const reset = useCallback(() => {
    if (key.current) key.current.value = "";
    clearLedger();
  }, [clearLedger]);

  useEffect(() => {
    // 切离页面（隐藏/关闭/进入后退缓存）时立即清除口令与账本展示，
    // 保证后退与恢复后不泄露已解锁内容。
    const onHidden = () => {
      if (document.visibilityState === "hidden") reset();
    };
    document.addEventListener("visibilitychange", onHidden);
    window.addEventListener("pagehide", reset);
    return () => {
      document.removeEventListener("visibilitychange", onHidden);
      window.removeEventListener("pagehide", reset);
    };
  }, [reset]);

  const expired = grant && (grant.Expired || now >= grant.Expires);
  const stale =
    grant &&
    (grant.Stale || (!grant.Manual && now - grant.Observed > 43200000));
  const cutoff = grant?.Manual && grant.Expires - now <= 86550000;
  const blocked = cutoff || expired || stale || grant?.Frozen;
  const pilotActive =
    loaded &&
    pilot &&
    !blocked &&
    !stopped &&
    grant?.Available &&
    grant.PilotUsed < TRIAL_LIMIT;

  async function stopAPI(entry?: keyof typeof names) {
    if (!key.current?.value || stopping || !window.isSecureContext) {
      setStopError("请通过安全连接输入管理口令。");
      return;
    }
    setStopping(true);
    setStopError("");
    const gen = generation.current;
    try {
      const response = await fetch(
        "/api/v1/admin/grant/" + (entry ? "subscription/" + entry : "stop"),
        {
          method: "POST",
          cache: "no-store",
          redirect: "error",
          headers: {
            "X-MagicPodcast-Admin": key.current.value,
          },
        },
      );
      const data = await response.json();
      if (gen !== generation.current) return;
      if (!response.ok || data.stopped !== true) {
        setStopError(errors[data.error] ?? "未能确认停用，请查看账本。");
        return;
      }
      if (entry)
        setEntries((prev) =>
          prev.map((row) =>
            row.Entry === entry ? { ...row, Restricted: true } : row,
          ),
        );
      else setStopped(true);
    } catch {
      if (gen === generation.current) setStopError("未能确认停用，请查看账本。");
    } finally {
      setStopping(false);
    }
  }

  async function request(calibrate: boolean, approve = false) {
    if (active.current || (unknown && (calibrate || approve))) return;
    if (!key.current?.value) {
      key.current?.focus();
      setStatus("请输入 MagicPodcast 管理口令。");
      return;
    }
    if (!window.isSecureContext) {
      setStatus("请通过 HTTPS 或本机回环地址访问管理页。");
      return;
    }
    let body;
    if (calibrate) {
      const expires = new Date(expiry);
      if (!amountValid(amount) || !(expires.getTime() > Date.now())) {
        setStatus(errors.invalid);
        return;
      }
      body = JSON.stringify({
        remaining: amount,
        expires: expires.toISOString(),
      });
    }
    if (approve)
      body = JSON.stringify({
        ...confirmed,
        Profiles: selected,
        Observed: grant?.Observed,
      });
    const controller = new AbortController();
    const gen = generation.current;
    active.current = controller;
    setBusy(approve ? "approve" : calibrate ? "calibrate" : "read");
    setStatus(
      approve
        ? "正在核对试点条件…"
        : calibrate
          ? "正在保存手填记录…"
          : "正在读取项目账本…",
    );
    try {
      const result = await fetch(
        "/api/v1/admin/grant" +
          (approve ? "/approve" : calibrate ? "/calibrate" : ""),
        {
          method: approve || calibrate ? "POST" : "GET",
          cache: "no-store",
          redirect: "error",
          signal: controller.signal,
          body,
          headers: {
            "X-MagicPodcast-Admin": key.current.value,
            ...(approve || calibrate
              ? { "Content-Type": "application/json" }
              : {}),
          },
        },
      );
      const data = await result.json();
      if (gen !== generation.current) return;
      if (!result.ok) {
        if (calibrate && result.status >= 500) {
          setUnknown(true);
          setStatus("无法确认校准结果，请先核对账本。");
          return;
        }
        if (calibrate) setUnverified(data.error === "unverified");
        if (result.status === 403) clearLedger();
        setStatus(errors[data.error] ?? "未能确认结果，请查看项目账本。");
        return;
      }
      setUnknown(false);
      setPilot(!!data.pilot);
      setConfigured(!!data.configured);
      setConfirmed({});
      if (data.stops?.Operator) setStopped(true);
      setUnverified(!!data.stops?.Calibration);
      setEntries(data.entries ?? []);
      setSelected(data.profiles ?? []);
      setSpeeds(data.speeds ?? []);
      setEditing(false);
      setAmount("");
      setExpiry("");
      setGrant(data.snapshot);
      setLoaded(true);
      setNow(Date.now());
      setStatus(
        approve
          ? "已启用本期试点。"
          : calibrate
            ? "手填记录已保存到项目账本。"
            : data.snapshot
              ? "已读取项目账本。"
              : "账本尚无校准记录，可使用手动校准录入本期账目。",
      );
    } catch {
      // 被锁定/切离中止的请求静默丢弃，不覆盖已清空的状态。
      if (gen !== generation.current) return;
      if (calibrate) setUnknown(true);
      setStatus("无法确认结果，请查看项目账本。不会自动重试。");
    } finally {
      if (active.current === controller) {
        active.current = null;
        setBusy(null);
      }
    }
  }
  const pilotStatus = !loaded
    ? "试点状态待查看"
    : pilot &&
        !blocked &&
        !stopped &&
        grant?.Available &&
        grant.PilotUsed < 3000000
      ? "API 优先 · 订阅兜底"
      : "API 试点已暂停";

  const alerts: { tone: "alert" | "warn" | "info"; text: string }[] = [];
  if (unknown) alerts.push({tone: "warn", text: "校准结果待核对。当前显示上次读取的余额，请重新读取账本后再操作。"});
  else if (unverified)
    alerts.push({
      tone: "warn",
      text: "上次校准未通过：本期内只能确认或下调余额，不能增加余额或更改到期时间。原账目已保留，请修正输入后重试。",
    });
  if (grant?.Pending)
    alerts.push({
      tone: "warn",
      text: `待核账费用 ${usd(grant.Pending)} 继续占用预算，结果未知请先核账，不会自动重发。`,
    });
  if (grant?.Warning && !blocked)
    alerts.push({ tone: "warn", text: "本期预算占用已达 80% 或以上。" });
  if (grant?.Held)
    alerts.push({
      tone: "info",
      text: `在途预留 ${usd(grant.Held)} 尚未结算，保留至结算完成。`,
    });
  if (blocked)
    alerts.push({
      tone: "alert",
      text:
        (expired
          ? "赠额已到期"
          : cutoff
            ? "距到期不足 24 小时及单次请求预留时间"
            : stale
              ? "校准已超过 12 小时"
              : "账本已冻结") + "，暂停新增支出。",
    });
  if (stopped)
    alerts.push({
      tone: "alert",
      text: "API 已紧急停用：影响全部入口的新 API 请求；在途费用仍会保留并正常结算；校准、刷新、换期都不会解除停用。",
    });
  const restrictedCount = entries.filter((row) => row.Restricted).length;
  if (restrictedCount)
    alerts.push({
      tone: "info",
      text: `${restrictedCount} 个入口已限制为仅订阅：订阅不可用时该入口停止处理，此页无法解除限制。`,
    });
  if (loaded && !configured)
    alerts.push({
      tone: "alert",
      text: "服务端尚未就绪，请核对专用项目密钥与订阅服务。",
    });

  function toggleCalibration() {
    if (busy || unknown) return false;
    const next = !editing;
    setEditing(next);
    setAmount("");
    const end = grant && !expired ? new Date(grant.Expires) : null;
    setExpiry(
      end
        ? new Date(
            end.getTime() - end.getTimezoneOffset() * 60000,
          )
            .toISOString()
            .slice(0, 19)
        : "",
    );
    setStatus("");
    return next;
  }
  const titleActions = loaded ? (
    <div className={styles.titleActions}>

      <button
        type="button"
        className="editorial-btn editorial-btn--ghost"
        onClick={(event) => {
          if (event.isTrusted) reset();
        }}
      >
        <LockIcon />
        锁定
      </button>
      <button
        type="button"
        className="editorial-btn editorial-btn--primary"
        aria-expanded={editing}
        aria-controls="manual-calibration"
        disabled={!!busy || unknown}
        onClick={(event) => {
          if (!event.isTrusted) return;
          const next = toggleCalibration();
          if (next)
            requestAnimationFrame(() =>
              calibrationRef.current?.scrollIntoView({
                behavior: "smooth",
                block: "nearest",
              }),
            );
        }}
      >
        <PencilIcon />
        {editing ? "收起校准" : "手动校准"}
      </button>
    </div>
  ) : undefined;
  return (
    <ManagementShell
      current="/admin"
      title="OpenAI 赠额"
      meta={loaded ? pilotStatus : undefined}
      actions={titleActions}
    >
      <main className={styles.panel}>
        {/* 口令输入常驻 DOM：解锁后仅视觉隐藏，保证后续操作仍能携带内存中的口令 */}
        <LockedPanel
          locked={!loaded}
          busy={busy}
          keyRef={key}
          status={status}
          onUnlock={() => {
            void request(false);
          }}
          onKeyChange={clearLedger}
        />
        {loaded && (
          <>
            <MetricsSplit
              grant={grant}
              blocked={!!blocked}
              expired={!!expired}
            />
            <StatusLines
              status={status}
              stopError={stopError}
              alerts={alerts}
            />
            {unknown && <button type="button" className="editorial-btn editorial-btn--primary" disabled={!!busy} onClick={() => void request(false)}>重新读取账本</button>}
            <details className={styles.details}>
              <summary>校准与费用明细<ChevronIcon className={styles.chevron} /></summary>
            <LedgerDetails
              grant={grant}
              blocked={!!blocked}
              expired={!!expired}
            />
            </details>
            <CalibrationSection
              needsReview={unknown}
              open={editing}
              grant={grant}
              expired={!!expired}
              busy={busy}
              amount={amount}
              expiry={expiry}
              sectionRef={calibrationRef}
              onAmount={setAmount}
              onExpiry={setExpiry}
              onSubmit={() => {
                void request(true);
              }}
            />
            <section className={styles.channels} aria-label="通道控制">
              <div className={styles.channelsHead}>
                <h3 className="type-card-title">通道控制</h3>
                <span
                  className={
                    stopped
                      ? styles.pillDanger
                      : pilotActive
                        ? styles.pillOk
                        : styles.pill
                  }
                >
                  <i className={styles.dot} aria-hidden="true" />
                  {stopped
                    ? "API 已停用"
                    : pilotActive
                      ? "API 优先 · 订阅兜底"
                      : !pilot
                        ? "试点未开启"
                        : "预算不足，使用订阅"}
                </span>
              </div>
              <p>
                人物识别、长节目提炼、单集助手与跨集人物问答共用 $3
                试点累计限额。余额不足或临近到期时，使用同档订阅。
              </p>
              {grant && !expired && (
                <>
                  <div
                    className={styles.meter}
                    role="img"
                    aria-label={`试点累计占用 ${Math.min(100, (grant.PilotUsed / TRIAL_LIMIT) * 100).toFixed(0)}%，四入口共用 3 美元限额`}
                  >
                    <i
                      className={
                        grant.PilotUsed * 5 >= TRIAL_LIMIT * 4
                          ? styles.meterWarn
                          : styles.meterOk
                      }
                      style={{
                        width: `${Math.min(100, (grant.PilotUsed / TRIAL_LIMIT) * 100)}%`,
                      }}
                    />
                  </div>
                  <div className={styles.meterCaption}>
                    <span>
                      试点累计占用{" "}
                      <strong>{grant.PilotUsed / 1e6} / 3.00 美元</strong>
                    </span>
                    {!stopped && !blocked && !pilot && (
                      <span className={styles.meterHint}>
                        启用入口见下方试点授权
                      </span>
                    )}
                  </div>
                </>
              )}
              {loaded && pilot && (
                <p className={styles.pilotLine}>
                  本期已选组合 ·{" "}
                  {selected.length ? selected.map(optionName).join("、") : "—"}
                  （后台任务仅使用标准速度）
                </p>
              )}
              {!unknown && <PilotApproval
                confirmed={confirmed}
                selected={selected}
                busy={busy}
                stopping={stopping}
                editing={editing}
                grant={grant}
                blocked={!!blocked}
                stopped={stopped}
                pilot={pilot}
                configured={configured}
                expired={!!expired}
                onConfirm={setConfirmed}
                onSelect={setSelected}
                onApprove={() => {
                  void request(false, true);
                }}
              />}
              <EntryList
                entries={entries}
                speeds={speeds}
                stopped={stopped}
                stopping={stopping}
                busy={busy}
                loaded={loaded}
                onRestrict={(entry: EntryName) => {
                  void stopAPI(entry);
                }}
              />
            </section>
            <p className={styles.footNote}>
              只保存你填写的余额和到期时间。校准不会访问 OpenAI
              官方账单、不会自动续期、不会重置支出、不会恢复停用，也不会开启试点。
              管理口令只保存在本页内存中，不进入地址栏、日志或本地存储。
            </p>
          </>
        )}
        <EmergencyControl
          stopped={stopped}
          stopping={stopping}
          stopError={stopError}
          onConfirm={() => void stopAPI()}
        />
      </main>
    </ManagementShell>
  );
}
