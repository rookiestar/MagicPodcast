"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import ManagementShell from "@/components/layout/ManagementShell";
import styles from "./page.module.css";
import {
  type EntryName,
  type EntryRow,
  type Snapshot,
  type Speed,
  type UsageRow,
  defaultPercent,
  validPercent,
  amountValid,
  errors,
  names,
  usd,
} from "./model";
import { LockIcon } from "./GrantIcons";
import LockedPanel from "./LockedPanel";
import UsageOverview from "./UsageOverview";
import BalanceDialog from "./BalanceDialog";
import FeatureUsage from "./FeatureUsage";
import AdvancedSettings from "./AdvancedSettings";
import EnableDialog from "./EnableDialog";
import StatusLines, { type Alert } from "./StatusLines";
import {
  RETENTION_GRACE_MS,
  isLoopbackOrigin,
} from "@/lib/localAdmin";

export default function AdminPage() {
  const [editing, setEditing] = useState(false);
  const [percent, setPercent] = useState(defaultPercent);
  const [amount, setAmount] = useState("");
  const [expiry, setExpiry] = useState("");
  const [balanceError, setBalanceError] = useState("");
  const [approving, setApproving] = useState(false);
  const [approveError, setApproveError] = useState("");
  const [speeds, setSpeeds] = useState<Speed[]>([]);
  const [usage, setUsage] = useState<UsageRow[]>([]);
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
  const [reloadReason, setReloadReason] = useState<"unknown" | "changed" | null>(null);
  const needsReload = reloadReason !== null;
  const [unverified, setUnverified] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [now, setNow] = useState(0);
  // 切离保留（#732）：挂起视图期间账本与口令仍在内存，回来时按窗口恢复。
  const [suspended, setSuspended] = useState(false);
  const suspendedRef = useRef(false);
  const suspendedAt = useRef(0);
  const restoreVerifyRef = useRef(false);
  // 本机回环访问：管理请求直连仅绑 127.0.0.1 的本地监听，免除口令。
  // 端口由本实例经同源端点公示（多实例互不串扰，评审 P1）。
  const localAccess = isLoopbackOrigin();
  const [localPort, setLocalPort] = useState(0);
  const [localResolved, setLocalResolved] = useState(!localAccess);
  const key = useRef<HTMLInputElement>(null);
  // 口令的内存副本：切离挂起时清空可见输入框（bfcache 快照不泄露），
  // 但内存副本保留到保留窗口结束；不进入任何存储。
  const passwordRef = useRef("");
  const active = useRef<AbortController | null>(null);
  const balanceBtn = useRef<HTMLButtonElement>(null);
  const rereadBtn = useRef<HTMLButtonElement>(null);
  const enableBtn = useRef<HTMLButtonElement>(null);
  // 请求代次：锁定/切离/改口令清空账本时自增，使迟到的响应不再回填状态
  // （#703 评审：清空必须同时取消并失效在途请求）。
  const generation = useRef(0);
  // 本机监听端口已公示且可用时才启用本机模式；不可达回退为口令访问。
  const adminBase = localAccess && localPort > 0 ? `http://127.0.0.1:${localPort}` : "";

  useEffect(() => {
    // Only update local age indicators. No background reads or renewal.
    const timer = setInterval(() => setNow(Date.now()), 60000);
    return () => {
      clearInterval(timer);
      active.current?.abort();
    };
  }, []);

  // 取得本实例公示的本地管理端口（同源、未鉴权、仅端口号）。
  useEffect(() => {
    if (!localAccess) return;
    let cancelled = false;
    fetch("/api/v1/admin/grant/local-port", { cache: "no-store" })
      .then((r) => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))
      .then((data) => {
        if (cancelled) return;
        setLocalPort(typeof data?.port === "number" ? data.port : 0);
        setLocalResolved(true);
      })
      .catch(() => {
        if (cancelled) return;
        setLocalPort(0);
        setLocalResolved(true);
      });
    return () => {
      cancelled = true;
    };
  }, [localAccess]);

  // 丢弃已解锁内容与未提交授权（保留正在输入的口令，供修正后重试）。
  const clearLedger = useCallback(() => {
    generation.current += 1;
    active.current?.abort();
    setEditing(false);
    setAmount("");
    setExpiry("");
    setBalanceError("");
    setApproving(false);
    setApproveError("");
    setSpeeds([]);
    setSelected([]);
    setEntries([]);
    setUsage([]);
    setConfirmed({});
    setPilot(false);
    setStopped(false);
    setReloadReason(null);
    setUnverified(false);
    setStopError("");
    setGrant(null);
    setLoaded(false);
    setConfigured(false);
    setStatus("");
    setSuspended(false);
    suspendedRef.current = false;
  }, []);

  // 锁定：在丢弃内容之外同时清空口令本身。口令只存在于内存 ref。
  const reset = useCallback(() => {
    passwordRef.current = "";
    restoreVerifyRef.current = false;
    if (key.current) key.current.value = "";
    clearLedger();
  }, [clearLedger]);

  // 切离挂起：立即收回已解锁呈现并中止在途请求（#703 不变式），
  // 但账本与口令的内存副本保留，回到页面时按保留窗口恢复。
  // suspendedRef 是判定用镜像（避免在 setState 更新器里做副作用）。
  const suspend = useCallback(() => {
    if (suspendedRef.current) return;
    suspendedRef.current = true;
    // 在途写请求（校准/授权/停用）被中止后服务端可能已提交：
    // 恢复时必须置为结果未知并要求重新读取（评审 P2）。
    restoreVerifyRef.current = active.current !== null;
    generation.current += 1;
    active.current?.abort();
    setEditing(false);
    setAmount("");
    setExpiry("");
    setBalanceError("");
    setApproving(false);
    setApproveError("");
    setStopError("");
    setStatus("");
    // 可见输入框清空：快照与共享屏幕不泄露；内存副本仍在 passwordRef。
    if (key.current) key.current.value = "";
    suspendedAt.current = Date.now();
    setSuspended(true);
  }, []);

  const maybeRestore = useCallback(() => {
    if (!suspendedRef.current) return;
    if (Date.now() - suspendedAt.current < RETENTION_GRACE_MS) {
      // 窗口内：无缝恢复（账本与口令的内存副本未动）。
      suspendedRef.current = false;
      setSuspended(false);
      if (restoreVerifyRef.current) {
        // 挂起时有在途写请求：结果未知，核对前禁止再次提交。
        restoreVerifyRef.current = false;
        setReloadReason("unknown");
        setStatus("上一次操作的结果未知：请重新读取账本核对后再操作。");
      }
      return;
    }
    // 超窗：全量清除（含口令内存副本）。
    suspendedRef.current = false;
    reset();
  }, [reset])

  useEffect(() => {
    // 切离页面（隐藏/进入后退缓存）时挂起：锁定呈现 + 中止在途请求。
    // 回环访问豁免挂起（口令与账本保留整个浏览器会话）；
    // 本机服务不可达的回退模式与远程一致，按保留窗口处理。
    const onHidden = () => {
      if (document.visibilityState === "hidden" && !(localAccess && localPort > 0)) {
        suspend();
      }
    };
    const onVisible = () => {
      if (document.visibilityState === "visible") maybeRestore();
    };
    const onPageHide = () => {
      if (!(localAccess && localPort > 0)) suspend();
    };
    const onPageShow = () => maybeRestore();
    document.addEventListener("visibilitychange", onHidden);
    document.addEventListener("visibilitychange", onVisible);
    window.addEventListener("pagehide", onPageHide);
    window.addEventListener("pageshow", onPageShow);
    return () => {
      document.removeEventListener("visibilitychange", onHidden);
      document.removeEventListener("visibilitychange", onVisible);
      window.removeEventListener("pagehide", onPageHide);
      window.removeEventListener("pageshow", onPageShow);
    };
  }, [localAccess, localPort, suspend, maybeRestore]);

  const expired = grant && (grant.Expired || now >= grant.Expires);
  const stale =
    grant &&
    (grant.Stale || (!grant.Manual && now - grant.Observed > 43200000));
  const cutoff = grant?.Manual && grant.Expires - now <= 86550000;
  const blocked = cutoff || expired || stale || grant?.Frozen;
  // 无记录或已到期时可以录入新一期（到期时间可编辑）。
  const renewing = !grant || !!expired;
  const pilotActive =
    loaded &&
    configured &&
    !unverified &&
    pilot &&
    !blocked &&
    !needsReload &&
    !stopped &&
    (grant?.Available ?? 0) > 0;

  async function stopAPI(entry?: keyof typeof names) {
    const localMode = adminBase !== "";
    if (!localMode && !passwordRef.current && stopping !== true && !window.isSecureContext) {
      setStopError("请通过安全连接输入管理口令。");
      return;
    }
    if (!localMode && !passwordRef.current) {
      key.current?.focus();
      setStopError("请输入 MagicPodcast 管理口令。");
      return;
    }
    if (stopping) return;
    setStopping(true);
    setStopError("");
    const gen = generation.current;
    try {
      const response = await fetch(
        adminBase +
          "/api/v1/admin/grant/" +
          (entry ? "subscription/" + entry : "stop"),
        {
          method: "POST",
          cache: "no-store",
          redirect: "error",
          headers: {
            ...(passwordRef.current
              ? { "X-MagicPodcast-Admin": passwordRef.current }
              : {}),
            ...(localMode ? { "X-MagicPodcast-Local": "1" } : {}),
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

  async function request(calibrate: boolean, approve = false, confirmedCeiling?: number) {
    if (active.current || (needsReload && (calibrate || approve))) return;
    if (!adminBase && !passwordRef.current) {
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
      if (!validPercent(percent)) {
        setBalanceError("请填写 0 到 100 之间的整数比例。");
        return;
      }
      if (!amountValid(amount) || !(expires.getTime() > Date.now())) {
        setBalanceError(errors.invalid);
        return;
      }
      // 本期只能确认或下调余额：调高在提交前就被拒绝，输入保留以便修正。
      if (!renewing && grant) {
        const [whole, part = ""] = amount.split(".");
        const micro = Number(whole + (part + "000000").slice(0, 6));
        if (micro > grant.Remaining) {
          setBalanceError(errors.unverified);
          return;
        }
      }
      body = JSON.stringify({
        remaining: amount,
        confirmedCeiling,
        budgetPercent: Number(percent),
        previousObserved: grant?.Observed ?? 0,
        expires: expires.toISOString(),
      });
    }
    if (approve)
      body = JSON.stringify({
        ...confirmed,
        Profiles: selected,
        Observed: grant?.Observed,
        ConfirmedCeiling: grant?.Ceiling,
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
        adminBase +
          "/api/v1/admin/grant" +
          (approve ? "/approve" : calibrate ? "/calibrate" : ""),
        {
          method: approve || calibrate ? "POST" : "GET",
          cache: "no-store",
          redirect: "error",
          signal: controller.signal,
          body,
          headers: {
            ...(passwordRef.current
              ? { "X-MagicPodcast-Admin": passwordRef.current }
              : {}),
            ...(adminBase ? { "X-MagicPodcast-Local": "1" } : {}),
            ...(approve || calibrate
              ? { "Content-Type": "application/json" }
              : {}),
          },
        },
      );
      const data = await result.json();
      if (gen !== generation.current) return;
      if (!result.ok) {
        if (calibrate && data.error === "budget_changed") {
          setReloadReason("changed");
          closeBalance();
          return;
        }
        if (calibrate && result.status >= 500) {
          // 结果未知：先重新读取账本，不自动重发保存。
          setReloadReason("unknown");
          closeBalance();
          return;
        }
        if (result.status === 403) {
          setApproving(false);
          clearLedger();
          setStatus(errors.forbidden);
          return;
        }
        if (calibrate) {
          setUnverified(data.error === "unverified");
          setBalanceError(
            errors[data.error] ?? "未能确认结果，请核对输入后重试。",
          );
        } else if (approve) {
          // 启用失败：弹窗保留勾选与错误说明，不自动重发。
          setApproveError(errors[data.error] ?? "未能确认结果，请核对后重试。");
        } else {
          setStatus(errors[data.error] ?? "未能确认结果，请查看项目账本。");
        }
        return;
      }
      setReloadReason(null);
      setPilot(!!data.pilot);
      setConfigured(!!data.configured);
      setConfirmed({});
      if (data.stops?.Operator) setStopped(true);
      setUnverified(!!data.stops?.Calibration);
      setEntries(data.entries ?? []);
      setUsage(data.usage ?? []);
      setSelected(data.profiles ?? []);
      setSpeeds(data.speeds ?? []);
      setEditing(false);
      setApproving(false);
      setApproveError("");
      setBalanceError("");
      setAmount("");
      setExpiry("");
      if (calibrate || approve) {
        // 登记和启用成功后原入口可能消失，回到同一页的余额操作。
        requestAnimationFrame(() => balanceBtn.current?.focus());
      }
      setGrant(data.snapshot);
      setLoaded(true);
      setNow(Date.now());
      setStatus(
        approve
          ? "已启用本期试点。"
          : calibrate
            ? "预算已保存，已用金额和预留继续计入本期。"
            : data.snapshot
              ? ""
              : "",
      );
    } catch {
      // 被锁定/切离中止的请求静默丢弃，不覆盖已清空的状态。
      if (gen !== generation.current) return;
      if (adminBase) {
        // 本机监听不可达：回退为口令访问。
        setLocalPort(0);
        reset();
        setStatus("本机管理服务未响应，请改用管理口令查看。");
        return;
      }
      if (calibrate) {
        setReloadReason("unknown");
        closeBalance();
        return;
      }
      if (approve) {
        setApproveError("无法确认结果，请核对连接后重试。不会自动重试。");
        return;
      }
      setStatus("无法确认结果，请查看项目账本。不会自动重试。");
    } finally {
      if (active.current === controller) {
        active.current = null;
        setBusy(null);
      }
    }
  }

  // 打开登记/更新弹窗：无记录或已到期时录入新一期；本期不可改期。
  function openBalance() {
    if (busy || needsReload) return;
    setAmount(
      grant && !expired
        ? (grant.Remaining / 1e6).toFixed(6).replace(/\.?0+$/, "")
        : "",
    );
    setPercent(String(grant?.BudgetPercent ?? defaultPercent));
    const end = grant && !expired ? new Date(grant.Expires) : null;
    setExpiry(
      end
        ? new Date(end.getTime() - end.getTimezoneOffset() * 60000)
            .toISOString()
            .slice(0, 19)
        : "",
    );
    setBalanceError("");
    setStatus("");
    setEditing(true);
  }

  function closeBalance() {
    setEditing(false);
    setBalanceError("");
    // 焦点回到标题行的触发按钮，完成弹窗的键盘往返。
    requestAnimationFrame(() => (rereadBtn.current ?? balanceBtn.current)?.focus());
  }

  const secondaryAlerts: Alert[] = [];
  if (unverified && !needsReload)
    secondaryAlerts.push({
      tone: "warn",
      text: "上次保存未通过：本期内只能确认或下调余额，不能增加余额或更改到期时间。原账目已保留，请修正输入后重试。",
    });
  if (grant?.Pending)
    secondaryAlerts.push({
      tone: "warn",
      text: `待核账预留 ${usd(grant.Pending)}，已计入预算占用。请勿重复提交原请求。`,
    });
  if (grant?.Held)
    secondaryAlerts.push({
      tone: "info",
      text: `在途预留 ${usd(grant.Held)} 尚未结算，保留至结算完成。`,
    });
  if (grant?.Warning)
    secondaryAlerts.push({ tone: "warn", text: "本期预算占用已达 80% 或以上。" });
  const restrictedCount = entries.filter((row) => row.Restricted).length;
  if (restrictedCount)
    secondaryAlerts.push({
      tone: "info",
      text: `${restrictedCount} 项功能已限制为仅订阅。`,
    });

  // 限制与待核账可同时存在。只有能够确认运行方式时才显示启用入口。
  const reasons: string[] = [];
  if (stopped) reasons.push("API 已紧急停用：全部入口的新 API 请求被阻止，已发出的请求仍会正常结算。");
  if (grant?.Frozen) reasons.push("账本已冻结，暂停新增 API 支出。");
  if (expired) reasons.push("赠额已到期，已改用 Codex 订阅。");
  else if (cutoff) reasons.push("额度即将到期，已改用 Codex 订阅。");
  if (stale) reasons.push("上次核对已超过 12 小时，请更新余额。");
  if (grant && !grant.Available && !blocked)
    reasons.push(grant.Ceiling === 0 ? "本期预算为零，使用 Codex 订阅。" : "本期预算已用完或已预留，改用 Codex 订阅。");
  if (loaded && !configured) reasons.push("服务端尚未就绪，请核对项目密钥与订阅服务。");
  if (reloadReason === "changed") reasons.push("预算或授权已变更，本次没有保存。请重新读取账本后再调整。");
  if (reloadReason === "unknown") reasons.push("无法确认上次保存或读取的结果。请重新读取账本核对后再操作；不会自动重试。");
  const enableEligible = !!grant && grant.Available > 0 && !pilot && !reasons.length && !unverified;
  if (!pilot && !unverified && !reasons.length) {
    reasons.push("尚未启用 API，目前使用 Codex 订阅。");
  }
  const warning = reasons.length ? { text: reasons.join(" "), reread: needsReload, enable: enableEligible } : null;

  const titleActions = loaded && !suspended ? (
    <div className={styles.titleActions}>
      <button
        type="button"
        className="editorial-quiet-action"
        aria-label="锁定" title="锁定"
        onClick={(event) => {
          if (event.isTrusted) reset();
        }}
      >
        <LockIcon />
        <span className={styles.lockLabel}>锁定</span>
      </button>
      {grant && (
        <button
          ref={balanceBtn}
          type="button"
          className="editorial-btn editorial-btn--primary"
          aria-haspopup="dialog"
          aria-expanded={editing}
          disabled={!!busy || needsReload}
          onClick={(event) => {
            if (!event.isTrusted) return;
            openBalance();
          }}
        >
          更新余额
        </button>
      )}
    </div>
  ) : undefined;

  return (
    <ManagementShell current="/admin" title="AI 用量与额度" actions={titleActions}>
      <main className={styles.panel}>
        {/* 口令输入常驻 DOM：解锁后仅视觉隐藏，保证后续操作仍能携带内存中的口令 */}
        <LockedPanel
          locked={!loaded || suspended}
          busy={busy}
          keyRef={key}
          status={status}
          localAccess={localAccess && localPort > 0}
          localResolving={localAccess && !localResolved}
          onUnlock={() => {
            void request(false);
          }}
          onKeyChange={(value) => {
            passwordRef.current = value;
            clearLedger();
          }}
        />
        {loaded && !suspended && !grant && (
          <section className={styles.lockbox} aria-label="首次登记 OpenAI API 额度">
            <h2 className={styles.lockboxTitle}>首次登记 OpenAI API 额度</h2>
            <p className={styles.lockboxLead}>
              让单集助手等功能优先使用 OpenAI API
              额度，额度不足时自动改用 Codex 订阅。
            </p>
            <p className={styles.lockboxSub}>
              请先核对 OpenAI 账户中剩余的赠送额度和到期时间，只计本期 Pro
              赠送的额度。登记后仍需单独启用 API。
            </p>
            <div className={styles.lockboxAction}>
              <button
                ref={balanceBtn}
                type="button"
                className="editorial-btn editorial-btn--primary"
                disabled={!!busy || needsReload}
                onClick={(event) => {
                  if (!event.isTrusted) return;
                  openBalance();
                }}
              >
                登记余额
              </button>
            </div>
            {needsReload && (
              <div role="alert" className={styles.warnBar}>
                <span>{warning?.text}</span>
                <button
                  ref={rereadBtn}
                  type="button"
                  className="editorial-btn"
                  disabled={!!busy}
                  onClick={(event) => {
                    if (!event.isTrusted) return;
                    void request(false);
                  }}
                >
                  重新读取账本
                </button>
              </div>
            )}
          </section>
        )}
        {loaded && !suspended && grant && (
          <>
            {status && (
              <p role="status" className={styles.notice}>
                {status}
              </p>
            )}
            {warning && (
              <div role="alert" className={styles.warnBar}>
                <span>{warning.text}</span>
                {warning.reread && (
                  <button
                    ref={rereadBtn}
                    type="button"
                    className="editorial-btn"
                    disabled={!!busy}
                    onClick={(event) => {
                      if (!event.isTrusted) return;
                      void request(false);
                    }}
                  >
                    重新读取账本
                  </button>
                )}
                {warning.enable && (
                  <button
                    ref={enableBtn}
                    type="button"
                    className="editorial-btn editorial-btn--primary"
                    aria-haspopup="dialog"
                    aria-expanded={approving}
                    disabled={!!busy}
                    onClick={(event) => {
                      if (!event.isTrusted) return;
                      setApproveError("");
                      setApproving(true);
                    }}
                  >
                    启用 API
                  </button>
                )}
              </div>
            )}
            <UsageOverview grant={grant} expired={!!expired} apiActive={!!pilotActive} />
            <StatusLines status="" stopError={stopError} alerts={secondaryAlerts} />
            <FeatureUsage
              entries={entries}
              usage={usage}
              speeds={speeds}
              profiles={selected}
              pilotActive={!!pilotActive}
              stopped={stopped}
              stopping={stopping}
              busy={busy}
              onRestrict={(entry: EntryName) => {
                void stopAPI(entry);
              }}
            />
            <AdvancedSettings
              grant={grant}
              stopped={stopped}
              stopping={stopping}
              stopError={stopError}
              selected={selected}
              pilot={pilot}
              onConfirmStop={() => {
                void stopAPI();
              }}
            />
            <p className={styles.footNote}>
              API 余额不会自动同步。保存记录不会自动启用 API。
            </p>
          </>
        )}
      </main>
      <BalanceDialog
        open={editing && loaded}
        renewing={renewing}
        grant={grant}
        busy={busy}
        amount={amount}
        pilot={pilot}
        percent={percent}
        onPercent={setPercent}
        expiry={expiry}
        error={balanceError}
        onAmount={setAmount}
        onExpiry={setExpiry}
        onClose={closeBalance}
        onSubmit={(confirmedCeiling) => {
          void request(true, false, confirmedCeiling);
        }}
      />
      {loaded && !suspended && grant && (
        <EnableDialog
          open={approving}
          grant={grant}
          busy={busy}
          confirmed={confirmed}
          selected={selected}
          error={approveError}
          onConfirm={setConfirmed}
          onSelect={setSelected}
          onClose={() => {
            setApproving(false);
            setApproveError("");
            enableBtn.current?.focus();
          }}
          onApprove={() => {
            void request(false, true);
          }}
        />
      )}
    </ManagementShell>
  );
}
