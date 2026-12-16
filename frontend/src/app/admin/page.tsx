"use client";

import { useEffect, useRef, useState } from "react";
import ManagementNav from "@/components/layout/ManagementNav";
import PageLayout from "@/components/layout/PageLayout";
import styles from "./page.module.css";

const names = {
  identity: "人物识别",
  synthesis: "长节目提炼",
  episode: "单集助手",
  persona: "跨集人物问答",
};
const profiles: Record<string, string> = {
  quick: "快速",
  balanced: "均衡",
  deep: "深度",
  identity: "人物识别",
  synthesis: "长节目提炼",
};
const options = Object.keys(profiles).flatMap((id) =>
  ["identity", "synthesis"].includes(id) ? [id] : [id, id + "-fast"],
);
const optionName = (id: string) =>
  profiles[id.replace(/-fast$/, "")] +
  (id.endsWith("-fast") ? " Fast" : " 标准");
type Speed = {
  Entry: keyof typeof names;
  Profile: string;
  Channel: string;
  Fast: boolean;
  Actual: string;
  Attempts: number;
};
type Entry = {
  Entry: keyof typeof names;
  Restricted: boolean;
  API: number;
  Subscription: number;
  Switched: number;
  Cost: number;
  Pending: number;
};
type Snapshot = {
  Observed: number;
  Expires: number;
  Remaining: number;
  Ceiling: number;
  Available: number;
  Pending: number;
  Held: number;
  Settled: number;
  PilotUsed: number;
  Derived: boolean;
  Manual: boolean;
  Warning: boolean;
  Frozen: boolean;
  Expired: boolean;
  Stale: boolean;
};
const date = (ms: number) =>
  new Date(ms).toLocaleString("zh-CN", {
    hour12: false,
    timeZoneName: "short",
  });
const currency = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
  maximumFractionDigits: 6,
});
const usd = (value: number) => currency.format(value / 1e6);
const checks = {
  Exclusive: "已核对赠额组织和专用项目，赠额没有其他使用方",
  NoPaid: "已关闭自动充值，无购买余额或其他付费结算途径",
  Limits: "项目与密钥均已设置 $3 强制限额（仅提醒无效）",
  PlanOnly: "Codex 仅使用订阅额度，未开启额外付费",
  AcceptRisk: "接受限额生效延迟可能产生的额外费用，允许上述入口使用 API",
};
const errors: Record<string, string> = {
  confirmation: "请逐项核对试点条件。",
  not_ready: "未能启用，请刷新账本并核对密钥、预算及停用状态。",
  unconfigured: "服务器尚未配置管理口令或项目归属。",
  forbidden: "管理口令无效，请使用 MagicPodcast 的专用管理口令。",
  invalid: "请检查美元余额和到期时间，余额最多保留六位小数。",
  unverified: "本期内不能增加余额或更改到期时间。原账目已保留。",
  ledger: "账本暂时不可用，请检查数据库状态。",
  busy: "已有管理员正在校准，请稍后查看项目账本。",
};

export default function AdminPage() {
  const [editing, setEditing] = useState(false);
  const [amount, setAmount] = useState("");
  const [expiry, setExpiry] = useState("");
  const [speeds, setSpeeds] = useState<Speed[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [entries, setEntries] = useState<Entry[]>([]);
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
  const [unverified, setUnverified] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [now, setNow] = useState(0);
  const key = useRef<HTMLInputElement>(null);
  const active = useRef<AbortController | null>(null);
  useEffect(() => {
    // Only update local age indicators. No background reads or renewal.
    const timer = setInterval(() => setNow(Date.now()), 60000);
    return () => {
      clearInterval(timer);
      active.current?.abort();
    };
  }, []);
  const expired = grant && (grant.Expired || now >= grant.Expires);
  const stale =
    grant &&
    (grant.Stale || (!grant.Manual && now - grant.Observed > 43200000));
  const cutoff = grant?.Manual && grant.Expires - now <= 86550000;
  const blocked = cutoff || expired || stale || grant?.Frozen;
  async function stopAPI(entry?: keyof typeof names) {
    if (!key.current?.value || stopping || !window.isSecureContext) {
      setStopError("请通过安全连接输入管理口令。");
      return;
    }
    setStopping(true);
    setStopError("");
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
      setStopError("未能确认停用，请查看账本。");
    } finally {
      setStopping(false);
    }
  }
  async function request(calibrate: boolean, approve = false) {
    if (active.current) return;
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
      if (
        !/^(0|[1-9][0-9]{0,7})(\.[0-9]{1,6})?$/.test(amount) ||
        !(expires.getTime() > Date.now())
      ) {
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
      if (!result.ok) {
        if (calibrate) setUnverified(true);
        if (result.status === 403) {
          setGrant(null);
          setEntries([]);
          setSelected([]);
          setSpeeds([]);
          setLoaded(false);
        }
        setStatus(errors[data.error] ?? "未能确认结果，请查看项目账本。");
        return;
      }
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
              : "账本尚无校准记录。",
      );
    } catch {
      if (calibrate) setUnverified(true);
      setStatus("无法确认结果，请查看项目账本。不会自动重试。");
    } finally {
      active.current = null;
      setBusy(null);
    }
  }
  return (
    <PageLayout
      rootClassName="editorial-page-shell rhythm-page-shell"
      toolbar={{
        title: "管理",
        sticky: false,
        className: "editorial-page-toolbar",
      }}
    >
      <ManagementNav current="/admin" />
      <main className={styles.panel}>
        <header>
          <h2 className="editorial-section-title">OpenAI 赠额</h2>
          <span>
            {!loaded
              ? "试点状态待查看"
              : pilot &&
                  !blocked &&
                  !stopped &&
                  grant?.Available &&
                  grant.PilotUsed < 3000000
                ? "API 优先 · 订阅兜底"
                : "API 试点已暂停"}
          </span>
        </header>
        <div className={styles.controls}>
          <label htmlFor="grant-key">MagicPodcast 管理口令</label>
          <div>
            <input
              ref={key}
              id="grant-key"
              autoComplete="off"
              type="password"
              placeholder="请勿输入 OpenAI 密钥"
              disabled={!!busy || stopping}
              onChange={() => {
                setEditing(false);
                setAmount("");
                setExpiry("");
                setLoaded(false);
                setEntries([]);
                setSelected([]);
                setSpeeds([]);
                setConfirmed({});
                setPilot(false);
                setStopped(false);
                setUnverified(false);
                setStopError("");
                setGrant(null);
                setStatus("");
              }}
            />
            <button
              className="editorial-btn"
              type="button"
              disabled={!!busy}
              onClick={() => request(false)}
            >
              查看账本
            </button>
          </div>
        </div>
        <div className={styles.row}>
          <div>
            <p>上次核对的 Pro 赠额余额</p>
            <strong>
              {grant ? usd(grant.Remaining) : loaded ? "未校准" : "待查看"}
            </strong>
          </div>
          <button
            className="editorial-btn editorial-btn--primary"
            type="button"
            disabled={!!busy}
            onClick={(event) => {
              if (!event.isTrusted) return;
              setEditing(!editing);
              setAmount("");
              const end = grant && !expired ? new Date(grant.Expires) : null;
              setExpiry(
                end
                  ? new Date(end.getTime() - end.getTimezoneOffset() * 60000)
                      .toISOString()
                      .slice(0, 19)
                  : "",
              );
              setStatus("");
            }}
          >
            {editing ? "取消" : "手动校准"}
          </button>
        </div>
        {editing && (
          <form
            className={styles.manual}
            onSubmit={(event) => {
              event.preventDefault();
              void request(true);
            }}
          >
            <p>
              请对照{" "}
              <a
                href="https://platform.openai.com/settings/organization/billing/credit-grants"
                target="_blank"
                rel="noreferrer"
              >
                官方赠额明细 ↗
              </a>{" "}
              填写，只计本期 Pro 赠额。
            </p>
            <label>
              剩余额度（美元）
              <input
                required
                type="text"
                inputMode="decimal"
                autoComplete="off"
                value={amount}
                placeholder="0.00"
                onChange={(e) => setAmount(e.target.value)}
                disabled={!!busy}
              />
            </label>
            <label>
              到期时间（{Intl.DateTimeFormat().resolvedOptions().timeZone}）
              <input
                type="datetime-local"
                required
                step="1"
                value={expiry}
                onChange={(e) => setExpiry(e.target.value)}
                disabled={!!busy || (!!grant && !expired)}
              />
            </label>
            <p>
              请先确认时区。本期内只能下调或确认余额，到期后才能录入新一期。
            </p>
            <button
              className="editorial-btn editorial-btn--primary"
              disabled={!!busy}
              type="submit"
            >
              {busy === "calibrate" ? "保存中…" : "保存校准"}
            </button>
          </form>
        )}
        <p role="status" className={styles.alert}>
          {status}
        </p>
        {unverified && (
          <p className={styles.alert}>上次校准未通过，历史记录仅供核对。</p>
        )}
        {grant?.Warning && !blocked && (
          <p className={styles.alert}>本期预算占用已达 80% 或以上。</p>
        )}
        {!!grant?.Pending && (
          <p className={styles.alert}>待核账费用继续占用预算。</p>
        )}
        {blocked && (
          <p className={styles.alert}>
            {expired
              ? "赠额已到期"
              : cutoff
                ? "距到期不足 24 小时及单次请求预留时间"
                : stale
                  ? "校准已超过 12 小时"
                  : "账本已冻结"}
            ，暂停新增支出。
          </p>
        )}
        <dl>
          <div>
            <dt>到期时间</dt>
            <dd>{grant ? date(grant.Expires) : "未知"}</dd>
          </div>
          <div>
            <dt>上次成功校准</dt>
            <dd>{grant ? date(grant.Observed) : "—"}</dd>
          </div>
          <div>
            <dt>数据来源</dt>
            <dd>
              {grant
                ? grant.Manual
                  ? "手动填写 · 未经官方核验"
                  : grant.Derived
                    ? "官方赠额 · 发放减已用"
                    : "官方赠额 · 单笔剩余"
                : "—"}
            </dd>
          </div>
          {grant && (
            <>
              <div>
                <dt>本期项目上限</dt>
                <dd>{usd(grant.Ceiling)}</dd>
              </div>
              <div>
                <dt>项目预算余量（估算）</dt>
                <dd>{usd(blocked ? 0 : grant.Available)}</dd>
              </div>
              {!expired && (
                <>
                  <div>
                    <dt>已结算 / 在途 / 待核账</dt>
                    <dd>
                      {[grant.Settled, grant.Held, grant.Pending]
                        .map(usd)
                        .join(" / ")}
                    </dd>
                  </div>
                  <div>
                    <dt>试点累计占用</dt>
                    <dd>{usd(grant.PilotUsed)} / $3.00</dd>
                  </div>
                </>
              )}
            </>
          )}
        </dl>
        <div className={styles.row}>
          <div>
            <h3>通道控制</h3>
            <p>
              人物识别、长节目提炼、单集及跨集人物问答共用
              $3。余额不足或临近到期时使用同档订阅。
            </p>
            {loaded && !configured && (
              <p>服务端尚未就绪，请核对专用项目密钥与订阅服务。</p>
            )}
          </div>
          <button
            type="button"
            className="editorial-btn"
            disabled={stopped || stopping}
            onClick={(event) => {
              if (event.isTrusted) void stopAPI();
            }}
          >
            {stopped
              ? "API 已紧急停用"
              : stopping
                ? "正在停用…"
                : "紧急停用 API"}
          </button>
        </div>
        {loaded &&
          configured &&
          grant?.Manual &&
          !stopped &&
          !blocked &&
          !pilot &&
          grant.Available > 0 &&
          grant.PilotUsed < 3000000 && (
            <div className={styles.approval}>
              <h3>启用本期试点</h3>
              <p>
                请逐项确认。系统无法自动核实官方账户设置。仅勾选已经通过 API
                和订阅实测的组合。未勾选的档位保留旧方案。
              </p>
              {Object.entries(checks).map(([id, label]) => (
                <label key={id}>
                  <input
                    type="checkbox"
                    checked={!!confirmed[id]}
                    disabled={!!busy || stopping}
                    onChange={(e) =>
                      setConfirmed({ ...confirmed, [id]: e.target.checked })
                    }
                  />
                  {label}
                </label>
              ))}
              <h4>已通过双通道验证的档位</h4>
              <p>
                先选标准，再选 Fast。后台任务仅用标准速度。启用后本期不可追加。
              </p>
              {options.map((id) => (
                <label key={id}>
                  <input
                    type="checkbox"
                    checked={selected.includes(id)}
                    disabled={
                      !!busy ||
                      stopping ||
                      (id.endsWith("-fast") &&
                        !selected.includes(id.slice(0, -5)))
                    }
                    onChange={(e) =>
                      setSelected(
                        e.target.checked
                          ? [...selected, id]
                          : selected.filter(
                              (v) => v !== id && v !== id + "-fast",
                            ),
                      )
                    }
                  />
                  {optionName(id)}
                </label>
              ))}
              <button
                className="editorial-btn"
                type="button"
                disabled={
                  !selected.length ||
                  !!busy ||
                  stopping ||
                  editing ||
                  !!grant.Pending ||
                  !!grant.Held ||
                  !Object.keys(checks).every((k) => confirmed[k])
                }
                onClick={(e) => {
                  if (e.isTrusted) void request(false, true);
                }}
              >
                启用 $3 试点
              </button>
            </div>
          )}
        {loaded && pilot && (
          <p>本期已选组合 · {selected.map(optionName).join("、")}</p>
        )}
        {stopped && (
          <p className={styles.alert}>
            已禁止新 API 请求。在途费用仍会结算，校准不会解除停用。
          </p>
        )}
        {stopError && (
          <p role="alert" className={styles.alert}>
            {stopError}
          </p>
        )}
        {!!entries.length && (
          <details className={styles.details}>
            <summary>各入口累计用量与限制</summary>
            <p>
              仅统计新通道。研究用订阅，回答可用
              API。订阅未返回实际速度。限制为仅订阅后，订阅不可用时停止处理。此页无法解除限制。
            </p>
            {entries.map((row) => (
              <div key={row.Entry} className={styles.row}>
                <div>
                  <strong className={styles.entry}>{names[row.Entry]}</strong>
                  <p>
                    API {row.API} 次 · 订阅 {row.Subscription} 次 · 切换{" "}
                    {row.Switched} 次
                  </p>
                  <p>
                    已结算 {usd(row.Cost)} · 待核账 {usd(row.Pending)}
                  </p>
                  {speeds
                    .filter((s) => s.Entry === row.Entry)
                    .map((s) => (
                      <p
                        key={[s.Profile, s.Channel, s.Fast, s.Actual].join("-")}
                      >
                        {profiles[s.Profile] ?? "未知档位"} ·{" "}
                        {s.Channel === "API" ? "API" : "订阅"} · 请求{" "}
                        {s.Fast ? "Fast" : "标准"} · 实际
                        {s.Actual === "Standard"
                          ? "标准"
                          : s.Actual === "Fast"
                            ? " Fast"
                            : "未知"}{" "}
                        · {s.Attempts} 次
                      </p>
                    ))}
                </div>
                <button
                  type="button"
                  className="editorial-btn"
                  disabled={row.Restricted || stopped || stopping || !!busy}
                  aria-label={
                    names[row.Entry] +
                    (row.Restricted ? "已限制为仅订阅" : "限制为仅订阅")
                  }
                  onClick={(event) => {
                    if (event.isTrusted) void stopAPI(row.Entry);
                  }}
                >
                  {row.Restricted ? "已限制为仅订阅" : "限制为仅订阅"}
                </button>
              </div>
            ))}
          </details>
        )}
        <p>
          只保存你填写的余额和到期时间。校准不会访问
          OpenAI、重置支出或开启试点。
        </p>
      </main>
    </PageLayout>
  );
}
