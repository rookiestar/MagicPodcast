"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import ManagementShell from "@/components/layout/ManagementShell";
import { isLoopbackOrigin } from "@/lib/localAdmin";
import styles from "./page.module.css";

type Recording = { id: number; episodeId: number; title: string };
type Preview = Recording & {
  assetId: number;
  version: string;
  bytes: number;
  estimated: number;
  saved: number;
  cleanup?: boolean;
  reason?: string;
  failure?: string;
};
type Result = Preview & { status: "pending" | "running" | "skipped" | "done" | "failed" };
type Batch = { running: boolean; stopping?: boolean; message?: string; items: Result[] };

const size = (bytes: number) => bytes > 0 && bytes < 100000
  ? Math.ceil(bytes / 1000) + " KB" : (bytes / 1e6).toFixed(1) + " MB";
const perPage = 12;
const primary = "editorial-btn editorial-btn--primary";

function BatchReport({ batch, onStop, busy }: { batch: Batch; onStop: () => void; busy: boolean }) {
  if (!batch.items?.length) return null;
  const count = (status: Result["status"]) => batch.items.filter(row => row.status === status).length;
  const saved = batch.items.reduce((sum, row) => sum + (row.saved || 0), 0);
  const current = batch.items.filter(item => item.status === "running");
  const labels = {done: "已压缩", pending: "未处理", running: "压缩中", failed: "失败", skipped: "跳过"};
  return (
    <section className={styles.report}>
      <div className={styles.bar}>
        <h2 className="type-card-title">{batch.running ? "正在压缩" : "上次处理"} · 实际节省 {size(saved)}</h2>
        {batch.running && <button className="editorial-btn" disabled={busy || batch.stopping} onClick={onStop}>
          {batch.stopping ? "正在压缩的音频完成后停止" : "停止后续处理"}
        </button>}
      </div>
      <p role="status">成功 {count("done")} · 跳过 {count("skipped")} · 失败 {count("failed")} · 未处理 {count("pending")}</p>
      {current.map(item => <p key={item.id}>{item.title}</p>)}
      {batch.message && <p>{batch.message}</p>}
      <details>
        <summary>查看 {batch.items.length} 集明细</summary>
        {batch.items.map(item => (
          <div key={item.id} className={styles.line}>
            <span>{item.title}</span>
            <span>{labels[item.status]} {item.failure || item.reason || (item.saved ? size(item.saved) : "")}</span>
          </div>
        ))}
      </details>
    </section>
  );
}

export default function AudioPage() {
  const [base, setBase] = useState<string>();
  const [items, setItems] = useState<Recording[]>();
  const [details, setDetails] = useState<Record<number, Preview>>({});
  const [failed, setFailed] = useState<Record<number, boolean>>({});
  const [pollFailed, setPollFailed] = useState(false);
  const [selected, setSelected] = useState<Preview[]>([]);
  const [page, setPage] = useState(0);
  const [enabled, setEnabled] = useState(false);
  const [batch, setBatch] = useState<Batch>();
  const [busy, setBusy] = useState(false);
  const [confirmation, setConfirmation] = useState<Preview[]>();
  const confirm = confirmation === selected && !selected.some(row => failed[row.id]);
  function setConfirm(open: boolean) {
    setConfirmation(open ? selected : undefined);
  }
  const [message, setMessage] = useState("");
  const password = useRef<HTMLInputElement>(null);
  const lifetime = useRef<AbortController | null>(null);
  const locked = !!batch?.running || busy || confirm;
  const rows = items?.slice(page * perPage, (page + 1) * perPage) ?? [];
  const eligible = rows.map(row => details[row.id]).filter(row => row?.estimated > 0 && !failed[row.id] && !row.reason && !row.failure);
  const all = eligible.length > 0 && eligible.every(row => selected.some(item => item.id === row.id));
  const estimate = selected.reduce((sum, row) => sum + row.estimated, 0);

  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    async function resolveAdmin() {
      let origin = "";
      if (isLoopbackOrigin()) {
        try {
          const res = await fetch("/api/v1/admin/grant/local-port", {
            cache: "no-store",
            signal: AbortSignal.any([controller.signal, AbortSignal.timeout(5000)]),
          });
          const { port } = await res.json();
          if (Number.isInteger(port) && port > 0 && port <= 65535) origin = "http://127.0.0.1:" + port;
        } catch {
          // A missing local listener falls back to authenticated same-origin access.
        }
      }
      if (!controller.signal.aborted) setBase(origin);
    }
    void resolveAdmin();
    return () => controller.abort();
  }, []);

  const request = useCallback(async function read<T>(path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    if (base === undefined || !lifetime.current) throw new Error("管理入口尚未就绪。");
    if (!base && !isLoopbackOrigin() && location.protocol !== "https:") {
      throw new Error("请通过 HTTPS 或本机回环地址访问。");
    }
    const headers: Record<string, string> = base
      ? { "X-MagicPodcast-Local": "1" }
      : { "X-MagicPodcast-Admin": password.current?.value ?? "" };
    if (body !== undefined) headers["Content-Type"] = "application/json";
    const signals = [lifetime.current.signal, AbortSignal.timeout(30000)];
    if (signal) signals.push(signal);
    const res = await fetch(base + "/api/v1/admin/playback" + path, {
      method: body === undefined ? "GET" : "POST", headers, cache: "no-store", redirect: "error",
      body: JSON.stringify(body), signal: AbortSignal.any(signals),
    });
    if (res.status === 403) throw new Error("请检查管理口令后重试。");
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || "暂时无法处理，请稍后重试。");
    return data;
  }, [base]);

  async function action(task: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    setMessage("");
    try {
      await task();
    } catch (err) {
      setConfirm(false);
      if (base && !items && err instanceof TypeError) {
        setBase("");
        setMessage("本机管理服务未响应，请用管理口令刷新列表。");
      } else {
        setMessage(err instanceof Error && err.name === "Error" ? err.message : "连接中断，请刷新核对结果。");
      }
    } finally {
      setBusy(false);
    }
  }

  function refresh() {
    void action(async () => {
      const [list, setting, latest] = await Promise.all([
        request<Recording[]>(""), request<{enabled: boolean}>("/auto"), request<Batch>("/batch"),
      ]);
      setItems(list);
      const titles = new Map(list.map(row => [row.id, row.title]));
      setPage(prev => Math.min(prev, Math.max(0, Math.ceil(list.length / perPage) - 1)));
      setSelected(prev => prev.filter(row => titles.get(row.id) === row.title));
      setPollFailed(false);
      setEnabled(setting.enabled);
      setBatch(latest);
      setConfirm(false);
    });
  }

  const readPreview = useCallback(async (row: Recording, signal?: AbortSignal) => {
    try {
      const item = await request<Preview>("/" + row.id, undefined, signal);
      if (signal?.aborted) return;
      setDetails(prev => ({...prev, [row.id]: {...item, title: row.title}}));
      setFailed(prev => ({...prev, [row.id]: false}));
      setSelected(prev => {
        const entry = prev.find(value => value.id === row.id);
        if (!entry || (entry.assetId === item.assetId && entry.version === item.version &&
          entry.estimated === item.estimated && !item.reason && !item.failure)) return prev;
        return prev.filter(value => value.id !== row.id);
      });
    } catch {
      if (!signal?.aborted) setFailed(prev => ({...prev, [row.id]: true}));
    }
  }, [request]);

  // Only probe the visible page, one file at a time. The list itself is metadata only.
  useEffect(() => {
    if (!items || batch?.running) return;
    const controller = new AbortController();
    async function preview(list: Recording[]) {
      for (const row of list) {
        if (controller.signal.aborted) return;
        await readPreview(row, controller.signal);
      }
    }
    void preview(items.slice(page * perPage, (page + 1) * perPage));
    return () => controller.abort();
  }, [batch?.running, items, page, readPreview]);

  useEffect(() => {
    if (!batch?.running || busy || pollFailed) return;
    const controller = new AbortController();
    const timer = setTimeout(async () => {
      try {
        const latest = await request<Batch>("/batch", undefined, controller.signal);
        if (!controller.signal.aborted) setBatch(latest);
      } catch {
        if (!controller.signal.aborted) setPollFailed(true);
      }
    }, 1500);
    return () => { clearTimeout(timer); controller.abort(); };
  }, [batch, busy, pollFailed, request]);

  function choose(group: Preview[], checked: boolean) {
    setSelected(prev => {
      const rest = prev.filter(row => !group.some(item => item.id === row.id));
      return checked ? [...rest, ...group] : rest;
    });
  }

  function submit() {
    void action(async () => {
      const next = await request<Batch>("/batch", {items: selected.map(({id, assetId, version}) => ({id, assetId, version}))});
      setBatch(next);
      setPollFailed(false);
      setFailed({});
      setConfirm(false);
      setSelected([]);
      setDetails({});
      if (!next.running) setItems(prev => prev?.slice());
    });
  }

  return (
    <ManagementShell current="/audio" title="转写音频">
      <div className={styles.panel + " type-body"}>
        <form onSubmit={event => { event.preventDefault(); refresh(); }} className={styles.bar}>
          {base === "" && (isLoopbackOrigin() || location.protocol === "https:") && (
            <input ref={password} className="type-reading" type="password" aria-label="管理口令" placeholder="管理口令" autoComplete="off" required />
          )}
          <button className="editorial-btn" disabled={busy || confirm || base === undefined}>
            {items ? "刷新" : "查看转写音频"}
          </button>
        </form>
        {!items && (busy || base === undefined) && <p role="status">正在读取转写音频…</p>}
        {message && <p role="alert">{message}</p>}
        {items && <>
          <section className={styles.settings}>
            <div className={styles.bar}>
              <h2 className="type-card-title">转写前自动压缩</h2>
              <button role="switch" aria-label="转写前自动压缩" aria-checked={enabled} disabled={busy || confirm}
                className={styles.toggle} onClick={() => void action(async () => {
                  const value = await request<{enabled: boolean}>("/auto", {enabled: !enabled});
                  setEnabled(value.enabled);
                })}>{enabled ? "已开启" : "已关闭"}<span /></button>
            </div>
            <p>新转写先压缩为 48 kbps 单声道，再上传。音质和识别准确率可能略有下降。转写成功后删除本机原件，回听和重新转写使用压缩文件。</p>
          </section>
          {batch && <BatchReport batch={batch} busy={busy} onStop={() => void action(async () => {
            setBatch(await request<Batch>("/batch/stop", {}));
          })} />}
          {batch?.running && pollFailed && <p role="alert">进度读取中断。
            <button className="editorial-quiet-action" disabled={busy} onClick={() => void action(async () => {
              setBatch(await request<Batch>("/batch"));
              setPollFailed(false);
            })}>重试读取进度</button>
          </p>}
          <section className={styles.history}>
            <div className={styles.bar}>
              <h2 className="type-card-title">历史音频 · {items.length} 集</h2>
              {!!items.length && <button className="editorial-quiet-action" disabled={locked || !eligible.length}
                onClick={() => choose(eligible, !all)}>{all ? "取消本页选择" : "选择本页可压缩项"}</button>}
            </div>
            {!items.length && <p>暂无已完成转写的音频。</p>}
            {rows.map(row => {
              const item = details[row.id];
              const checked = selected.some(value => row.id === value.id);
              return (
                <div className={styles.row} key={row.id}>
                  <label className={styles.check}>
                    <input type="checkbox" aria-label={row.title} checked={checked}
                      disabled={locked || (!checked && (failed[row.id] || !item?.estimated || !!item.reason || !!item.failure))}
                      onChange={event => choose([item], event.target.checked)} />
                  </label>
                  <Link className="type-reading" prefetch={false} href={"/episodes/" + row.episodeId}>{row.title}</Link>
                  <small className="type-secondary">
                    {item?.bytes > 0 && size(item.bytes) + " · "}
                    {item ? item.reason || item.failure || (item.cleanup ? "清理保留的原件 · 预计省 " : "预计省 ") + size(item.estimated)
                      : batch?.running ? "等待批次完成" : !failed[row.id] && "正在读取…"}
                    {failed[row.id] && <span> 读取失败
                      <button className="editorial-quiet-action" disabled={locked}
                        onClick={() => void action(() => readPreview(row))}>重试读取</button>
                    </span>}
                  </small>
                </div>
              );
            })}
            {items.length > perPage && <div className={styles.bar}>
              <button className="editorial-quiet-action" disabled={locked || !page} onClick={() => setPage(page - 1)}>上一页</button>
              {page + 1} / {Math.ceil(items.length / perPage)}
              <button className="editorial-quiet-action" disabled={locked || (page + 1) * perPage >= items.length} onClick={() => setPage(page + 1)}>下一页</button>
            </div>}
          </section>
          {!!selected.length && <section className={styles.selection}>
            <strong>已选 {selected.length} 集 · 预计节省 {size(estimate)}</strong>
            {selected.some(row => failed[row.id]) ? (
              <p role="alert">所选音频读取失败，请重试或取消勾选。
                <button className="editorial-quiet-action" disabled={busy} onClick={() => {
                  setConfirm(false);
                  setSelected(prev => prev.filter(row => !failed[row.id]));
                }}>移除读取失败项</button>
              </p>
            ) : confirm ? <>
              <p>逐集校验后删除本机原件，无法无损还原。已有逐字稿和纪要保持不变。</p>
              <div className={styles.bar}>
                <button className="editorial-btn" disabled={busy} onClick={() => setConfirm(false)}>返回选择</button>
                <button className={primary} disabled={busy} onClick={submit}>确认压缩并替换</button>
              </div>
            </> : <button className={primary} disabled={locked} onClick={() => setConfirm(true)}>压缩所选</button>}
          </section>}
        </>}
      </div>
    </ManagementShell>
  );
}
