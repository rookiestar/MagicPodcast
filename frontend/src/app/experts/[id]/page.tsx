"use client";

// 专家详情页（#766 #768）：出场列表按当前事实实时判定有效性，样本可回跳原文；
// 支持编辑资料、暂停/恢复、合并、拆分、移出出场与撤销最近一次变更；删除档案说明影响范围。

import "../experts.css";
import { NameSeal } from "../ExpertMedia";
import ExpertChat, {TopicConclusions} from "@/components/experts/ExpertChat";
import ExpertPublic from "@/components/experts/ExpertPublic";
import { ExpertTracking } from "@/components/experts/ExpertTracking";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { IconX } from "@tabler/icons-react";
import PageLayout from "@/components/layout/PageLayout";
import {
  expertApi,
  timelineApi,
  EXPERT_STATEMENT_KINDS,
  type ExpertAppearanceView,
  type ExpertDetail,
  type ExpertListItem,
  type ExpertMergePreview,
  type ExpertSplitPreview,
  type ExpertTimelineDetail,
  type ExpertUndoPreview,
} from "@/lib/api/expert";
import { getApiErrorMessage } from "@/lib/api/errorHandler";

const VALIDITY_LABELS: Record<string, string> = {
  valid: "可用",
  version_drifted: "已换版",
  attribution_changed: "待核对",
  excluded: "已排除",
  episode_deleted: "单集已删除",
};

function hasUnconfirmedStatements(item: ExpertTimelineDetail["extractions"][number]) {
  return !item.stale && item.status === "completed" && !!item.last_error;
}

function fragmentHref(appearance: ExpertAppearanceView, fragmentOrder: number, sourceVersion: string) {
  return `/episodes/${appearance.episode_id}?tab=transcript&artifact=transcript&source=${encodeURIComponent(
    sourceVersion || appearance.source_version,
  )}&fragment=${fragmentOrder}`;
}

function careerDate(value: string, precision: string) {
  if (!value || /^(0001|1970)-01-01/.test(value)) return "";
  return value.slice(0, precision === "year" ? 4 : precision === "month" ? 7 : 10);
}

function Chronology({timeline}:{timeline: ExpertTimelineDetail}) {
  const entries = [
    ...timeline.career.map(item => ({
      date: careerDate(item.period_start,item.precision),
      kind: "经历",
      text: [item.org,item.title].filter(Boolean).join(" · "),
      anchor: `career-${item.id}`,
    })),
    ...timeline.topics.flatMap(topic => topic.statements.map(item=>({
      date: careerDate(item.published_at,"day"),
      kind: "节目发布",
      text: topic.topic + " · " + item.statement,
      anchor: `statement-${item.id}`,
    }))),
  ].sort((a,b)=>(a.date||"9999").localeCompare(b.date||"9999"));
  return <details className="expert-chronology">
    <summary>按时间对照观点与履历</summary>
    <p className="expert-detail-stats">节目按发布日期排列，录制时间未核实。经历按原文可确认的时间列出。</p>
    <ol>
      {entries.map(item=><li key={item.anchor}>
        <span>{item.date || "日期未详"} · {item.kind}</span>
        <a href={`#${item.anchor}`}>{item.text}</a>
      </li>)}
    </ol>
  </details>;
}

function formatMS(startMS: number) {
  const totalSeconds = Math.floor(startMS / 1000);
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  return `${minutes}:${String(seconds).padStart(2, "0")}`;
}

function ExpertAppearanceRow({
  appearance,
  onRemove,
  onSplit,
  splitDisabled,
}: {
  appearance: ExpertAppearanceView;
  onRemove: (appearance: ExpertAppearanceView) => void;
  onSplit: (appearance: ExpertAppearanceView) => void;
  splitDisabled: boolean;
}) {
  const validityLabel = VALIDITY_LABELS[appearance.validity] ?? appearance.validity;
  return (
    <li className={`expert-appearance${appearance.valid ? "" : " is-invalid"}`}>
      <div className="expert-appearance-main">
        <div className="expert-appearance-head">
          <span className="expert-appearance-episode">
            {appearance.podcast_title || "未知节目"} · {appearance.episode_title || "未知单集"}
          </span>
          <span className={`expert-appearance-validity is-${appearance.validity}`}>
            {validityLabel}
          </span>
        </div>
        <div className="expert-appearance-meta">
          {appearance.person_name || `人物 ${appearance.person_id}`}
          {appearance.role === "host" ? " · 主播" : appearance.role === "guest" ? " · 嘉宾" : ""}
          {appearance.published_at ? ` · ${appearance.published_at}` : ""}
          <span className="expert-appearance-count">
            {appearance.valid ? ` · ${appearance.confirmed_speech} 段${appearance.basis==="system_verified" ? "系统核验" : "已确认"}发言` : ""}
            {appearance.valid && appearance.pending_speech > 0
              ? ` · ${appearance.pending_speech} 段待核对`
              : ""}
          </span>
        </div>
        {!appearance.valid && appearance.validity_reason && (
          <p className="expert-appearance-reason">{appearance.validity_reason}</p>
        )}
        {appearance.valid && appearance.samples && appearance.samples.length > 0 && (
          <ul className="expert-samples">
            {appearance.samples.map((sample) => (
              <li key={sample.fragment_order} className="expert-sample">
                <blockquote>「{sample.text}」</blockquote>
                <Link
                  href={fragmentHref(appearance, sample.fragment_order, sample.source_version)}
                  prefetch={false}
                  className="expert-sample-jump"
                  aria-label={`跳到原文 ${formatMS(sample.start_ms)}`}
                >
                  {formatMS(sample.start_ms)} ↗
                </Link>
              </li>
            ))}
          </ul>
        )}
        {appearance.valid && (!appearance.samples || appearance.samples.length === 0) && (
          <p className="expert-appearance-reason">
            该人物在本集暂无已确认发言；可到逐字稿「人物与发言」继续核对。
          </p>
        )}
      </div>
      <div className="expert-appearance-actions">
        <button
          type="button"
          className="editorial-quiet-action"
          onClick={() => onRemove(appearance)}
        >
          移出
        </button>
        <button
          type="button"
          className="editorial-quiet-action"
          onClick={() => onSplit(appearance)}
          disabled={splitDisabled}
        >
          拆分
        </button>
      </div>
    </li>
  );
}

function ModalShell({
  title,
  onClose,
  children,
  footer,
}: {
  title: string;
  onClose: () => void;
  children: React.ReactNode;
  footer?: React.ReactNode;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    dialogRef.current?.querySelector<HTMLInputElement>("input, button")?.focus();
    return () => previous?.focus();
  }, []);
  return (
    <div className="editorial-modal-backdrop fixed inset-0 z-[60] flex items-center justify-center p-4">
      <div
        className="editorial-modal shadow-2xl w-full max-w-lg overflow-hidden flex flex-col"
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="expert-modal-title"
        onKeyDown={(event) => {
          if (event.key === "Escape") {
            event.preventDefault();
            event.stopPropagation();
            onClose();
            return;
          }
          if (event.key === "Tab") {
            const controls = Array.from(
              event.currentTarget.querySelectorAll<HTMLElement>(
                'button:not([disabled]), input:not([disabled]), [tabindex="0"]',
              ),
            ).filter((element) => element.getClientRects().length);
            const first = controls[0];
            const last = controls.at(-1);
            if (event.shiftKey && document.activeElement === first) {
              event.preventDefault();
              last?.focus();
            } else if (!event.shiftKey && document.activeElement === last) {
              event.preventDefault();
              first?.focus();
            }
          }
        }}
      >
        <div className="editorial-modal-header">
          <div className="editorial-modal-heading">
            <span className="editorial-modal-kicker">专家库</span>
            <small id="expert-modal-title">{title}</small>
          </div>
          <button type="button" className="editorial-modal-close" aria-label="关闭" onClick={onClose}>
            <IconX aria-hidden="true" stroke={1.8} />
          </button>
        </div>
        <div className="expert-modal-body">{children}</div>
        {footer && <div className="editorial-modal-footer">{footer}</div>}
      </div>
    </div>
  );
}

type DialogState =
  | { kind: "none" }
  | { kind: "edit" }
  | { kind: "remove"; appearance: ExpertAppearanceView }
  | { kind: "split"; appearances: ExpertAppearanceView[] }
  | { kind: "merge" }
  | { kind: "undo" }
  | { kind: "delete" };

export default function ExpertDetailPage() {
  const params = useParams<{ id: string }>();
  const expertID = Number(params?.id);
  return <ExpertProfile key={expertID} expertID={expertID}/>;
}

function ExpertProfile({expertID}: {expertID:number}) {
  const router = useRouter();
  const headingRef = useRef<HTMLHeadingElement>(null);
  const [pane,setPane]=useState<"read"|"review">("read")
  const [detail, setDetail] = useState<ExpertDetail | null>(null);
  const [conversation, setConversation] = useState<{topic:string} | null>(null);
  const [withdrawn, setWithdrawn] = useState<number | null>(null);
  const [timeline, setTimeline] = useState<ExpertTimelineDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [dialog, setDialog] = useState<DialogState>({ kind: "none" });
  const [notice, setNotice] = useState<string | null>(null);

  // 编辑资料
  const [editName, setEditName] = useState("");
  const [editAffiliation, setEditAffiliation] = useState("");
  const [editNote, setEditNote] = useState("");
  const [editAliases, setEditAliases] = useState("");

  // 移出原因
  const [removeReason, setRemoveReason] = useState("");

  // 拆分
  const [splitMode, setSplitMode] = useState<"new" | "existing">("new");
  const [splitNewName, setSplitNewName] = useState("");
  const [splitTargetID, setSplitTargetID] = useState<number | null>(null);
  const [splitCandidates, setSplitCandidates] = useState<ExpertListItem[]>([]);
  const [splitPreview, setSplitPreview] = useState<ExpertSplitPreview | null>(null);

  // 合并
  const [mergeSourceID, setMergeSourceID] = useState<number | null>(null);
  const [mergeCandidates, setMergeCandidates] = useState<ExpertListItem[]>([]);
  const [mergePreview, setMergePreview] = useState<ExpertMergePreview | null>(null);

  // 撤销
  const [undoPreview, setUndoPreview] = useState<ExpertUndoPreview | null>(null);

  const hasDetail = !!detail;
  // 位置只记录在当前历史项，直接访问同一档案时从头阅读。
  useEffect(() => {
    if (!hasDetail) return;
    const saved = window.history.state?.expertReading;
    if (saved?.id !== expertID) return;
    if (saved.pane !== pane) {
      setPane(saved.pane);
      return;
    }
    const { expertReading, ...state } = window.history.state;
    window.history.replaceState(state, "");
    const link = document.getElementById(expertReading.anchor);
    link?.focus({ preventScroll: true });
    window.scrollTo(0, link ? window.scrollY + link.getBoundingClientRect().top - saved.top : saved.y);
  }, [expertID, hasDetail, pane]);
  useEffect(() => {
    if (hasDetail && document.activeElement === document.body && !window.location.hash) {
      headingRef.current?.focus({ preventScroll: true });
    }
  }, [hasDetail]);

  const requestVersion = useRef(0);
  const reload = useCallback(async () => {
    if (!expertID) return;
    const version = ++requestVersion.current;
    try {
      const [data, tl] = await Promise.all([expertApi.get(expertID), timelineApi.get(expertID)]);
      if (version !== requestVersion.current) return;
      setDetail(data);
      setTimeline(tl);
      window.dispatchEvent(new CustomEvent("expert-public-changed", { detail: expertID }));
      setError(null);
      return tl;
    } catch (cause) {
      if (version === requestVersion.current) setError(getApiErrorMessage(cause));
    }
  }, [expertID]);

  useEffect(() => {
    const version = requestVersion;
    void reload();
    return () => { version.current++ };
  }, [reload]);

  useEffect(() => {
    if (!detail || busy) return;
    // 暂停只停止主动追踪。改判发言或从单集返回时仍须重新读取当前证据。
    const refresh = () => {
      if (document.visibilityState === "visible") void reload();
    };
    const onCorrection = (event: Event) => {
      const episodeID = (event as CustomEvent<number>).detail;
      if (detail.appearances.some((row) => row.episode_id === episodeID)) void reload();
    };
    const timer = detail.status === "paused" ? undefined : window.setInterval(refresh, 30000);
    window.addEventListener("focus", refresh);
    document.addEventListener("visibilitychange", refresh);
    window.addEventListener("episode-people-changed", onCorrection);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", refresh);
      document.removeEventListener("visibilitychange", refresh);
      window.removeEventListener("episode-people-changed", onCorrection);
    };
  }, [detail, busy, reload]);

  const openDialog = useCallback((next: DialogState) => {
    setNotice(null);
    setDialog(next);
    if (!detail) return;
    if (next.kind === "edit") {
      setEditName(detail.display_name);
      setEditAffiliation(detail.affiliation);
      setEditNote(detail.disambiguation_note);
      setEditAliases(detail.aliases.join("、"));
    }
    if (next.kind === "remove") setRemoveReason("");
    if (next.kind === "split") {
      setSplitMode("new");
      setSplitNewName("");
      setSplitTargetID(null);
      setSplitPreview(null);
      expertApi
        .list({ limit: 200 })
        .then((data) =>
          setSplitCandidates(data.items.filter((item) => item.id !== detail.id)),
        )
        .catch(() => setSplitCandidates([]));
    }
    if (next.kind === "merge") {
      setMergeSourceID(null);
      setMergePreview(null);
      expertApi
        .list({ limit: 200 })
        .then((data) => setMergeCandidates(data.items.filter((item) => item.id !== detail.id)))
        .catch(() => setMergeCandidates([]));
    }
    if (next.kind === "undo") setUndoPreview(null);
  }, [detail]);

  useEffect(() => {
    if (dialog.kind !== "undo" || !expertID) return;
    let current = true;
    setUndoPreview(null);
    expertApi
      .undoPreview(expertID)
      .then((preview) => {
        if (current) setUndoPreview(preview);
      })
      .catch((cause) => {
        if (!current) return;
        setDialog({ kind: "none" });
        setNotice(getApiErrorMessage(cause) || "无法读取撤销范围，请重试。");
      });
    return () => {
      current = false;
    };
  }, [dialog, expertID]);

  const run = useCallback(
    async (action: () => Promise<unknown>, successMessage: string) => {
      setBusy(true);
      setNotice(null);
      try {
        await action();
        await reload();
        setDialog({ kind: "none" });
        setNotice(successMessage);
      } catch (cause) {
        setNotice(getApiErrorMessage(cause));
      } finally {
        setBusy(false);
      }
    },
    [reload],
  );

  // 单条观点撤销/恢复。
  const toggleStatement = useCallback(
    async (statementID: number, withdraw: boolean) => {
      setBusy(true);
      setNotice(null);
      try {
        let reason = "";
        if (withdraw) {
          const input = window.prompt("撤销原因（可选）");
          if (input === null) return;
          reason = input;
        }
        const next = withdraw
          ? await timelineApi.withdraw(expertID, statementID, reason)
          : await timelineApi.restore(expertID, statementID);
        requestVersion.current++;
        setTimeline(next);
        window.dispatchEvent(new CustomEvent("expert-public-changed",{detail:expertID}));
        setWithdrawn(withdraw ? statementID : null);
        setNotice(withdraw ? "已撤销该观点" : "已恢复该观点");
      } catch (cause) {
        setNotice(getApiErrorMessage(cause));
      } finally {
        setBusy(false);
      }
    },
    [expertID],
  );

  // 整理指定出场 / 重建全部受影响出场。
  const extractEpisode = useCallback(
    async (episodeID: number) => {
      setBusy(true);
      setNotice(null);
      try {
        await timelineApi.extract(expertID, episodeID);
        const refreshed = await reload();
        const partial = refreshed?.extractions.some(
          (item) => item.episode_id === episodeID && hasUnconfirmedStatements(item),
        );
        if (refreshed) setNotice(partial ? "已整理可核实的观点，详情见整理状态" : "整理完成");
      } catch (cause) {
        setNotice(getApiErrorMessage(cause));
        await reload().catch(() => {});
      } finally {
        setBusy(false);
      }
    },
    [expertID, reload],
  );

  const rebuildTimeline = useCallback(async () => {
    setBusy(true);
    setNotice(null);
    try {
      const next = await timelineApi.rebuild(expertID);
      setTimeline(next);
      setNotice(
        next.extractions.some(hasUnconfirmedStatements)
          ? "已整理可核实的观点，详情见整理状态"
          : "已按有效原文重新整理",
      );
    } catch (cause) {
      setNotice(getApiErrorMessage(cause));
      await reload().catch(() => {});
    } finally {
      setBusy(false);
    }
  }, [expertID, reload]);

  const confirmUndo = async () => {
    const operation = undoPreview?.operation;
    if (busy || !operation || undoPreview?.blocked) return;
    setBusy(true);
    setNotice(null);
    try {
      await expertApi.undo(expertID, operation.id);
      setDialog({ kind: "none" });
      if (operation.kind === "create") {
        router.push("/experts");
        return;
      }
      await reload();
      setNotice("已撤销");
    } catch (cause) {
      setDialog({ kind: "none" });
      setNotice(getApiErrorMessage(cause) || "撤销结果未确认，请重新预览。");
      await reload().catch(() => {});
    } finally {
      setBusy(false);
    }
  };

  const loadSplitPreview = useCallback(async () => {
    if (!detail) return;
    const target = dialog.kind === "split" ? dialog.appearances.map((row) => row.id) : [];
    const payload =
      splitMode === "existing" && splitTargetID
        ? { appearance_ids: target, target_expert_id: splitTargetID }
        : { appearance_ids: target, new_expert: { display_name: splitNewName.trim() || undefined } };
    try {
      setSplitPreview(await expertApi.splitPreview(detail.id, payload));
    } catch (cause) {
      setNotice(getApiErrorMessage(cause));
    }
  }, [detail, dialog, splitMode, splitNewName, splitTargetID]);

  const loadMergePreview = useCallback(async () => {
    if (!detail || !mergeSourceID) return;
    try {
      setMergePreview(await expertApi.mergePreview(detail.id, mergeSourceID));
    } catch (cause) {
      setNotice(getApiErrorMessage(cause));
    }
  }, [detail, mergeSourceID]);

  const backHref = useMemo(() => {
    if (typeof window === "undefined") return "/experts";
    try {
      const from=JSON.parse(sessionStorage.getItem("expert-list-origin") ?? "null");
      if (from?.id === expertID) {
        const params=new URLSearchParams();
        if (from.query) params.set("q",from.query)
        if (from.topic) params.set("topic",from.topic)
        if (params.size) return "/experts?"+params.toString()
      }
    } catch { /* 可从直接链接打开的档案返回专家库。 */ }
    return "/experts"
  },[expertID]);

  if (error && !detail) {
    return (
      <PageLayout rootClassName="editorial-page-shell" className="expert-page">
        <div className="expert-state" role="alert">
          <p>{error}</p>
          <button className="editorial-quiet-action" onClick={() => void reload()}>重试</button>
          <Link href={backHref} prefetch={false} className="editorial-btn editorial-btn--ghost">
            返回专家库
          </Link>
        </div>
      </PageLayout>
    );
  }

  if (!detail) {
    return (
      <PageLayout rootClassName="editorial-page-shell" className="expert-page">
        <div className="expert-detail-skeleton" aria-hidden="true">
          <div className="expert-detail-head is-skeleton" style={{ minHeight: 96 }} />
          <div className="expert-appearance is-skeleton" style={{ minHeight: 72 }} />
          <div className="expert-appearance is-skeleton" style={{ minHeight: 72 }} />
        </div>
      </PageLayout>
    );
  }

  return (
    <PageLayout rootClassName="editorial-page-shell" className="expert-page">
      <div
        onClickCapture={(event) => {
          if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
          const link = event.target instanceof Element ? event.target.closest("a") : null;
          if (!link?.pathname.startsWith("/episodes/")) return;
          const expertReading = { id: expertID, pane, anchor:link.id, top: link.getBoundingClientRect().top, y:window.scrollY };
          window.history.replaceState({...window.history.state,expertReading}, "");
        }}
        className="expert-shell wiki-story" style={{maxWidth: "960px", marginInline:"auto",width:"100%"}}>
        <nav className="expert-detail-nav" aria-label="返回">
          <Link
            href={backHref}
            prefetch={false}
            className="editorial-quiet-action expert-back-link"
          >
            ← 专家库
          </Link>
        </nav>

        {error && (
          <div role="alert" className="expert-notice">
            刷新失败，以下为上次阅读内容。观点、履历与出场需重新核对，已暂停引用和追问。{error}
            <button className="editorial-quiet-action" onClick={() => void reload()}>重试</button>
          </div>
        )}
        <header className="expert-detail-head">
          <div className="expert-detail-title-row">
            <NameSeal name={detail.display_name} id={detail.id}/>
            <h1 ref={headingRef} tabIndex={-1} className="expert-detail-title type-page-title">{detail.display_name}</h1>
            {detail.status === "paused" && <span className="expert-card-badge">已暂停追踪</span>}
          </div>
          {detail.affiliation && (
            <p className="expert-detail-affiliation">{detail.affiliation}</p>
          )}
          {(detail.aliases?.length ?? 0) > 0 && (
            <p className="expert-detail-aliases">
              {(detail.aliases ?? []).map((alias) => (
                <span key={alias} className="expert-card-alias">
                  {alias}
                </span>
              ))}
            </p>
          )}
          {detail.disambiguation_note && (
            <p className="expert-detail-note">{detail.disambiguation_note}</p>
          )}
          <p className="expert-detail-stats">
            关联 {detail.stats.episode_count} 集 · 可用 {detail.stats.valid_count} · 待核对{" "}
            {detail.stats.needs_review_count + (detail.stats.pending_count ?? 0)}
          </p>
          <Link
            className="editorial-btn editorial-btn--ghost"
            prefetch={false}
            href={`/experts/new?target=${detail.id}`}
          >
            补充单集
          </Link>
          <details className="expert-management">
            <summary className="editorial-quiet-action">更多操作</summary>
            <div className="expert-detail-actions">
              <button
                type="button"
                className="editorial-btn editorial-btn--primary"
                onClick={() => openDialog({ kind: "edit" })}
              >
                编辑资料
              </button>
              <button
                type="button"
                className="editorial-btn editorial-btn--ghost"
                onClick={() =>
                  void run(
                    () =>
                      expertApi.setStatus(
                        detail.id,
                        detail.status === "paused" ? "active" : "paused",
                      ),
                    detail.status === "paused" ? "已恢复追踪" : "已暂停追踪",
                  )
                }
                disabled={busy}
              >
                {detail.status === "paused" ? "恢复追踪" : "暂停追踪"}
              </button>
              <button
                type="button"
                className="editorial-quiet-action"
                onClick={() => openDialog({ kind: "merge" })}
                disabled={busy}
              >
                合并其他档案
              </button>
              <button
                type="button"
                className="editorial-quiet-action"
                onClick={() => openDialog({ kind: "undo" })}
                disabled={busy}
              >
                撤销变更
              </button>
              <button
                type="button"
                className="editorial-quiet-action expert-danger-action"
                onClick={() => openDialog({ kind: "delete" })}
                disabled={busy}
              >
                删除档案
              </button>
            </div>
          </details>
        </header>

        {notice && (
          <p className="expert-notice" role="status">
            {notice}
            {!error && withdrawn !== null && <button type="button" className="editorial-quiet-action" onClick={()=>void toggleStatement(withdrawn, false)}>恢复该观点</button>}
          </p>
        )}

        <div ref={(node) => { node?.toggleAttribute("inert", !!error); }} style={error ? { opacity: 0.7 } : undefined}>
        <nav className="wiki-tabs" aria-label="档案阅读">
          <button aria-pressed={pane==="read"} onClick={()=>setPane("read")}>观点与原话 · {timeline?.topics.reduce((total, topic) => total + topic.statements.length, 0) ?? 0}</button>
          <button aria-pressed={pane==="review"} onClick={()=>setPane("review")}>待核对 · {detail.stats.needs_review_count+(detail.stats.pending_count??0)}</button>
        </nav>
        <div hidden={pane!=="read"}>
        <ExpertChat key={expertID} id={expertID} name={detail.display_name} start={conversation} wikiTopics={timeline?.topics.map(t=>t.topic)}>
        <section aria-label="观点与时间线" className="expert-timeline" data-testid="expert-timeline">
          <div className="expert-section-head">
            <h2 className="expert-section-title">观点与时间线</h2>
            <button type="button" className="editorial-btn editorial-btn--primary" onClick={()=>setConversation({topic:""})}>和 TA 对话</button>
            {timeline && timeline.needs_recompute > 0 && (
              <button
                type="button"
                className="editorial-btn editorial-btn--ghost"
                disabled={busy}
                onClick={() => void rebuildTimeline()}
              >
                重建受影响内容（{timeline.needs_recompute}）
              </button>
            )}
          </div>
          {timeline && timeline.topics.length === 0 && (
            <p className="expert-empty-hint">
              还没有整理出的观点。对下方出场点「整理」，将从该集已确认发言提炼带出处的观点、条件与否定。
            </p>
          )}
          {timeline?.topics.map((topic) => (
            <div key={topic.topic} className="expert-topic">
              <div className="expert-section-head">
                <h3 className="expert-topic-title">{topic.topic}</h3>
                <button type="button" className="editorial-quiet-action" onClick={()=>setConversation({topic:topic.topic})}>就此追问 ↗</button>
              </div>
              <ol className="expert-statements">
                {topic.statements.map((statement) => (
                  <li key={statement.id} id={`statement-${statement.id}`} className={`expert-statement is-${statement.kind}`}>
                    <div className="expert-statement-head">
                      <span className={`expert-kind-badge is-${statement.kind}`}>
                        {EXPERT_STATEMENT_KINDS[statement.kind] ?? statement.kind}
                      </span>
                      {statement.published_at && !/^(0001|1970)-01-01/.test(statement.published_at) && (
                        <span className="expert-statement-time">发布于 {statement.published_at.slice(0, 10)}</span>
                      )}
                      {statement.relation_label && (
                        <span className="expert-relation-badge">{statement.relation_label}</span>
                      )}
                      {detail.appearances.some(a=>a.episode_id===statement.episode_id && a.person_id===statement.person_id && a.basis==="system_verified") && <span className="expert-relation-badge">系统核验</span>}
                      <span className="expert-statement-source">
                        {timeline.extractions.find(item => item.episode_id===statement.episode_id)?.episode_title || "节目原文"} · 片段 {statement.fragment_orders.join("、")}
                      </span>
                    </div>
                    {timeline.career.filter(event => {
                      const start = careerDate(event.period_start, event.precision);
                      const end = careerDate(event.period_end, event.precision);
                      const published = statement.published_at ?? "";
                      return start && end && start <= published && end >= published.slice(0, end.length);
                    }).map(event => <p className="expert-career-period" key={event.id}>发布时的履历 · {event.org} {event.title}</p>)}
                    {error && <strong>待重新核对 · 暂停引用</strong>}
                    <p className="expert-statement-text">{statement.statement}</p>
                    {statement.conditions && (
                      <p className="expert-statement-conditions">适用条件：{statement.conditions}</p>
                    )}
                    {statement.quote && !error && (
                      <blockquote className="expert-statement-quote">
                        「{statement.quote}」
                        <Link
                          id={`return-statement-${statement.id}`} href={`/episodes/${statement.episode_id}?tab=transcript&artifact=transcript&source=${encodeURIComponent(statement.source_version)}&fragment=${statement.fragment_orders[0] ?? 0}`}
                          prefetch={false}
                          className="expert-sample-jump"
                        >
                          回看原话 · {formatMS(statement.start_ms)} ↗
                        </Link>
                      </blockquote>
                    )}
                    <div className="expert-statement-actions">
                      <button
                        type="button"
                        className="editorial-quiet-action"
                        disabled={busy}
                        onClick={() => void toggleStatement(statement.id, true)}
                      >
                        撤销
                      </button>
                    </div>
                  </li>
                ))}
              </ol>
              <TopicConclusions topic={topic.topic}/>
            </div>
          ))}

          {timeline && timeline.career.length > 0 && (
            <div className="expert-career">
              <h3 className="expert-topic-title">履历</h3>
              <ul className="expert-career-list">
                {timeline.career.map((event) => (
                  <li key={event.id} id={`career-${event.id}`} className="expert-career-item">
                    <span className="expert-career-title">
                      {event.title}
                      {event.org ? ` · ${event.org}` : ""}
                    </span>
                    <span className="expert-career-period">
                      {careerDate(event.period_start, event.precision) || "发生时间未详"}
                      {careerDate(event.period_end, event.precision) && ` – ${careerDate(event.period_end,event.precision)}`}
                    </span>
                    {event.source_note && !error && (
                      <span className="expert-career-note">{event.source_note}
                        {event.source_version && event.fragment_order != null && <Link prefetch={false} id={`return-event-${event.id}`} href={`/episodes/${event.episode_id}?tab=transcript&artifact=transcript&source=${encodeURIComponent(event.source_version)}&fragment=${event.fragment_order}`}> 核对原话 ↗</Link>}
                      </span>
                    )}
                  </li>
                ))}
              </ul>
            </div>
          )}

          {timeline && timeline.extractions.length > 0 && (
            <div className="expert-extractions">
              <h3 className="expert-topic-title">整理状态</h3>
              <ul className="expert-extraction-list">
                {timeline.extractions.map((item) => (
                  <li key={`${item.episode_id}:${item.person_id}`} className="expert-extraction-item">
                    <span>
                      {item.podcast_title} · {item.episode_title}
                    </span>
                    <span className={`expert-extraction-status is-${hasUnconfirmedStatements(item) ? "partial" : item.status}${item.stale ? " is-stale" : ""}`}>
                      {item.stale ? "需重算" : hasUnconfirmedStatements(item) ? "部分整理" : item.status === "completed" ? "已整理" : item.status === "failed" ? "失败" : item.status === "paused" ? "额度暂停" : item.status === "running" ? "整理中" : item.status === "stale" ? "需重算" : "待整理"}
                    </span>
                    {item.last_error && (
                      <span
                        className={hasUnconfirmedStatements(item) ? "expert-extraction-warning" : "expert-extraction-error"}
                        role={hasUnconfirmedStatements(item) ? "status" : "alert"}
                      >
                        {item.last_error}
                      </span>
                    )}
                    <button
                      type="button"
                      className="editorial-quiet-action"
                      disabled={busy || item.status === "running" || (!item.stale && item.status === "completed")}
                      onClick={() => void extractEpisode(item.episode_id)}
                    >
                      {item.stale ? "重算" : item.status === "completed" ? "已完成" : "整理"}
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {timeline && (timeline.career.length>0 || timeline.extractions.length>1) && <Chronology timeline={timeline}/>}
        </section>

        </ExpertChat>
        <ExpertPublic key={detail.updated_at} expertID={expertID}/>
        </div>
        <div hidden={pane!=="review"}>
        <ExpertTracking key={`tracking-${expertID}`} expertId={expertID} onChange={reload}/>
        </div>
        <section aria-label="出场列表" className="expert-appearances">
          <h2 className="expert-section-title">出场</h2>
          {pane==="read"&&detail.appearances.length === 0 && (
            <p className="expert-empty-hint">还没有关联的出场。可从单集「人物与发言」继续添加。</p>
          )}
          <ul>
            {detail.appearances.filter(a=>pane==="review"?!a.valid:a.valid).map((appearance) => (
              <ExpertAppearanceRow
                key={appearance.id}
                appearance={appearance}
                splitDisabled={detail.stats.episode_count <= 1}
                onRemove={(row) => openDialog({ kind: "remove", appearance: row })}
                onSplit={(row) => openDialog({ kind: "split", appearances: [row] })}
              />
            ))}
          </ul>
        </section>
        </div>
      </div>

      {dialog.kind === "edit" && (
        <ModalShell title="编辑资料" onClose={() => setDialog({ kind: "none" })}>
          <div className="expert-create-fields">
            <label className="expert-create-field">
              <span>展示名</span>
              <input
                type="text"
                value={editName}
                maxLength={200}
                onChange={(event) => setEditName(event.target.value)}
                className="expert-create-input"
              />
            </label>
            <label className="expert-create-field">
              <span>机构 / 职务</span>
              <input
                type="text"
                value={editAffiliation}
                maxLength={255}
                onChange={(event) => setEditAffiliation(event.target.value)}
                className="expert-create-input"
              />
            </label>
            <label className="expert-create-field">
              <span>别名（顿号或逗号分隔）</span>
              <input
                type="text"
                value={editAliases}
                onChange={(event) => setEditAliases(event.target.value)}
                className="expert-create-input"
              />
            </label>
            <label className="expert-create-field">
              <span>消歧说明</span>
              <textarea
                value={editNote}
                rows={2}
                onChange={(event) => setEditNote(event.target.value)}
                className="expert-create-input"
              />
            </label>
          </div>
          <div className="expert-modal-footer-inline">
            <button
              type="button"
              className="editorial-btn editorial-btn--primary"
              disabled={busy || !editName.trim()}
              onClick={() =>
                void run(
                  () =>
                    expertApi.update(detail.id, {
                      display_name: editName.trim(),
                      affiliation: editAffiliation.trim(),
                      disambiguation_note: editNote.trim(),
                      aliases: editAliases
                        .split(/[，,、\s]+/)
                        .map((alias) => alias.trim())
                        .filter(Boolean),
                    }),
                  "已保存",
                )
              }
            >
              保存
            </button>
          </div>
        </ModalShell>
      )}

      {dialog.kind === "remove" && (
        <ModalShell
          title="移出该出场"
          onClose={() => setDialog({ kind: "none" })}
          footer={
            <>
              <button
                type="button"
                className="editorial-btn editorial-btn--ghost"
                onClick={() => setDialog({ kind: "none" })}
              >
                取消
              </button>
              <button
                type="button"
                className="editorial-btn editorial-btn--danger"
                disabled={busy}
                onClick={() =>
                  void run(
                    () =>
                      expertApi.removeAppearance(
                        detail.id,
                        dialog.appearance.id,
                        removeReason.trim(),
                      ),
                    "已移出该出场；可用「撤销变更」恢复",
                  )
                }
              >
                移出
              </button>
            </>
          }
        >
          <p className="expert-modal-text">
            将把「{dialog.appearance.podcast_title} · {dialog.appearance.episode_title}」从本档案移出。
            原单集的人物确认与发言归属不受影响，其他出场保留。
          </p>
          <label className="expert-create-field">
            <span>原因（可选）</span>
            <input
              type="text"
              value={removeReason}
              maxLength={255}
              onChange={(event) => setRemoveReason(event.target.value)}
              className="expert-create-input"
              placeholder="例如：认错人了"
            />
          </label>
        </ModalShell>
      )}

      {dialog.kind === "split" && (
        <ModalShell
          title="拆分出场到另一档案"
          onClose={() => setDialog({ kind: "none" })}
          footer={
            <>
              <button
                type="button"
                className="editorial-btn editorial-btn--ghost"
                onClick={() => setDialog({ kind: "none" })}
              >
                取消
              </button>
              <button
                type="button"
                className="editorial-btn editorial-btn--primary"
                disabled={busy || !splitPreview}
                onClick={() =>
                  void run(
                    () =>
                      expertApi.split(detail.id,
                        splitMode === "existing" && splitTargetID
                          ? {
                              appearance_ids: dialog.appearances.map((row) => row.id),
                              target_expert_id: splitTargetID,
                            }
                          : {
                              appearance_ids: dialog.appearances.map((row) => row.id),
                              new_expert: {
                                display_name: splitNewName.trim() || undefined,
                              },
                            }),
                    "已拆分；可用「撤销变更」恢复",
                  )
                }
              >
                {splitPreview ? "确认拆分" : "先生成预览"}
              </button>
            </>
          }
        >
          <p className="expert-modal-text">
            将移动 {dialog.appearances.length} 个出场：{dialog.appearances.map((row) => row.episode_title).join("、")}
          </p>
          <div className="expert-radio-row" role="radiogroup" aria-label="拆分目标">
            <label>
              <input
                type="radio"
                name="split-mode"
                checked={splitMode === "new"}
                onChange={() => {
                  setSplitMode("new");
                  setSplitPreview(null);
                }}
              />
              新建档案
            </label>
            <label>
              <input
                type="radio"
                name="split-mode"
                checked={splitMode === "existing"}
                onChange={() => {
                  setSplitMode("existing");
                  setSplitPreview(null);
                }}
              />
              移到已有档案
            </label>
          </div>
          {splitMode === "new" ? (
            <label className="expert-create-field">
              <span>新档案展示名</span>
              <input
                type="text"
                value={splitNewName}
                maxLength={200}
                onChange={(event) => {
                  setSplitNewName(event.target.value);
                  setSplitPreview(null);
                }}
                className="expert-create-input"
                placeholder={dialog.appearances[0]?.person_name}
              />
            </label>
          ) : (
            <label className="expert-create-field">
              <span>目标档案</span>
              <select
                value={splitTargetID ?? ""}
                onChange={(event) => {
                  setSplitTargetID(event.target.value ? Number(event.target.value) : null);
                  setSplitPreview(null);
                }}
                className="expert-create-input"
              >
                <option value="">选择档案…</option>
                {splitCandidates.map((candidate) => (
                  <option key={candidate.id} value={candidate.id}>
                    {candidate.display_name}
                    {candidate.affiliation ? `（${candidate.affiliation}）` : ""}
                  </option>
                ))}
              </select>
            </label>
          )}
          <button
            type="button"
            className="editorial-btn editorial-btn--ghost"
            disabled={busy || (splitMode === "existing" ? !splitTargetID : false)}
            onClick={() => void loadSplitPreview()}
          >
            预览变更
          </button>
          {splitPreview && (
            <div className="expert-preview-box">
              <p>
                将移动 {splitPreview.move.length} 个出场
                {splitPreview.create_target ? "，并新建档案" : ""}
                {splitPreview.target ? `到「${splitPreview.target.display_name}」` : ""}。
              </p>
            </div>
          )}
        </ModalShell>
      )}

      {dialog.kind === "merge" && (
        <ModalShell
          title="合并其他档案到本档案"
          onClose={() => setDialog({ kind: "none" })}
          footer={
            <>
              <button
                type="button"
                className="editorial-btn editorial-btn--ghost"
                onClick={() => setDialog({ kind: "none" })}
              >
                取消
              </button>
              <button
                type="button"
                className="editorial-btn editorial-btn--primary"
                disabled={busy || !mergePreview}
                onClick={() =>
                  void run(
                    () => expertApi.merge(detail.id, mergeSourceID as number),
                    "已合并；可用「撤销变更」恢复",
                  )
                }
              >
                {mergePreview ? "确认合并" : "先生成预览"}
              </button>
            </>
          }
        >
          <p className="expert-modal-text">
            选择要并入的档案。合并后其出场与本档案去重合并，别名并集，原档案停用（可撤销）。
          </p>
          <label className="expert-create-field">
            <span>来源档案</span>
            <select
              value={mergeSourceID ?? ""}
              onChange={(event) => {
                setMergeSourceID(event.target.value ? Number(event.target.value) : null);
                setMergePreview(null);
              }}
              className="expert-create-input"
            >
              <option value="">选择档案…</option>
              {mergeCandidates.map((candidate) => (
                <option key={candidate.id} value={candidate.id}>
                  {candidate.display_name}
                  {candidate.affiliation ? `（${candidate.affiliation}）` : ""} · {candidate.episode_count} 集
                </option>
              ))}
            </select>
          </label>
          <button
            type="button"
            className="editorial-btn editorial-btn--ghost"
            disabled={!mergeSourceID || busy}
            onClick={() => void loadMergePreview()}
          >
            预览变更
          </button>
          {mergePreview && (
            <div className="expert-preview-box">
              <p>
                将从「{mergePreview.source.display_name}」移动 {mergePreview.move.length} 个出场
                {mergePreview.duplicated.length > 0
                  ? `，丢弃 ${mergePreview.duplicated.length} 个重复`
                  : ""}
                ；合并后别名：{(mergePreview.aliases ?? []).join("、") || "（无）"}
                {mergePreview.name_conflict ? "；来源展示名将并入别名" : ""}。
              </p>
            </div>
          )}
        </ModalShell>
      )}

      {dialog.kind === "undo" && (
        <ModalShell
          title="撤销最近一次变更"
          onClose={() => setDialog({ kind: "none" })}
          footer={
            <>
              <button
                type="button"
                className="editorial-btn editorial-btn--ghost"
                onClick={() => setDialog({ kind: "none" })}
              >
                取消
              </button>
              <button
                type="button"
                className="editorial-btn editorial-btn--primary"
                disabled={busy || !undoPreview?.operation || undoPreview.blocked}
                onClick={() => void confirmUndo()}
              >
                确认撤销
              </button>
            </>
          }
        >
          {!undoPreview && <p className="expert-modal-text">正在读取最近一次变更…</p>}
          {undoPreview && !undoPreview.operation && (
            <p className="expert-modal-text">没有可撤销的变更。</p>
          )}
          {undoPreview?.operation && (
            <div className="expert-preview-box">
              <p className="expert-modal-text">将撤销：{undoPreview.operation.summary}</p>
              {undoPreview.effect && <p className="expert-modal-text">{undoPreview.effect}</p>}
            </div>
          )}
        </ModalShell>
      )}

      {dialog.kind === "delete" && (
        <ModalShell
          title="删除档案"
          onClose={() => setDialog({ kind: "none" })}
          footer={
            <>
              <button
                type="button"
                className="editorial-btn editorial-btn--ghost"
                onClick={() => setDialog({ kind: "none" })}
              >
                取消
              </button>
              <button
                type="button"
                className="editorial-btn editorial-btn--danger"
                disabled={busy}
                onClick={() =>
                  void run(async () => {
                    await expertApi.delete(detail.id);
                    router.push("/experts");
                  }, "档案已删除")
                }
              >
                删除档案
              </button>
            </>
          }
        >
          <p className="expert-modal-text">
            将删除档案「{detail.display_name}」及其 {detail.stats.episode_count} 个出场关联，同时清除该档案的私人对话与结论。
          </p>
          <p className="expert-modal-text">
            原节目、单集、人物确认与发言归属全部保留，不受影响；单集 @ 与普通人物功能不变。
          </p>
        </ModalShell>
      )}
    </PageLayout>
  );
}
