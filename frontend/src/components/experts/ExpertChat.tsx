"use client";

import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import styles from "./ExpertChat.module.css";

type Source = {
  public_kind?: string;
  kind: "podcast" | "public";
  url: string;
  title: string;
  quote: string;
  published_at: string;
};
type Mode = "actual" | "simulate";
type Turn = {
  personal?: boolean;
  id: string;
  question: string;
  answer: string;
  mode: Mode;
  sources: Source[];
  stale: boolean;
};
type Thread = { id: string; title: string; turns: Turn[] };
type Conclusion = {
  id: string;
  topic: string;
  text: string;
  conditions: string;
  thread_id: string;
  turn_ids: string[];
  sources: Source[];
  stale: boolean;
  confirmed_at: string;
  revision: number;
  origin_deleted: boolean;
  attribution: "personal" | "expert";
};
type Draft = Conclusion & { token: string; previous_text: string; operation: "new" | "append" | "revise" };
type Workspace = {
  threads: Thread[];
  conclusions: Conclusion[];
  preview?: Draft;
  active_thread?: string;
  notice?: string;
};
type Action = { action: string; [key: string]: unknown };
const SavedByTopic = createContext(new Map<string, ReactNode>());
export function TopicConclusions({ topic }: { topic: string }) {
  return useContext(SavedByTopic).get(topic) ?? null;
}
type Props = {
  children?: ReactNode;
  wikiTopics?: string[];
  id: number;
  name: string;
  start: { topic: string } | null;
};

async function request(id: number, action?: Action, signal?: AbortSignal): Promise<Workspace> {
  const res = await fetch(`/api/v1/experts/${id}/chat`, {
    method: action ? "POST" : "GET",
    cache: "no-store",
    signal,
    headers: { "Content-Type": "application/json" },
    body: action && JSON.stringify(action),
  });
  const result = await res.json();
  if (!res.ok || !result.success) throw new Error(result.error?.message || "请刷新后核对最新状态");
  return { ...result.data, threads: result.data.threads ?? [], conclusions: result.data.conclusions ?? [] };
}

function References({ sources = [] }: { sources: Source[] }) {
  return (["podcast", "public"] as const).map(
    (kind) =>
      sources?.some((src) => src.kind === kind) && (
        <details key={kind}>
          <summary>{kind === "podcast" ? "播客原话" : "公开资料"}</summary>
          {sources.map(
            (src, i) =>
              src.kind === kind && (
                <blockquote key={i}>
                  <a target="_blank" rel="noreferrer" href={src.url}>
                    [{i + 1}] {src.title} · {src.published_at?.slice(0, 10)} ↗
                  </a>
                  <p>{src.quote}</p>
                </blockquote>
              ),
          )}
        </details>
      ),
  );
}

const primary = "editorial-btn editorial-btn--primary";
const quiet = "editorial-quiet-action";
const secondary = "editorial-btn editorial-btn--ghost";
const input = "expert-create-input";
type Act = (a: Action) => Promise<void>;

function Preview({ draft, name, thread, act }: { draft: Draft; name: string; thread?: Thread; act: Act }) {
  const [topic, setTopic] = useState(draft.topic);
  const [text, setText] = useState(draft.text);
  const [conditions, setConditions] = useState(draft.conditions);
  const [attribution, setAttribution] = useState(draft.attribution);
  const dirty =
    topic !== draft.topic ||
    text !== draft.text ||
    conditions !== draft.conditions ||
    attribution !== draft.attribution;
  const preview = (copy = false) =>
    act({
      action: "preview",
      thread_id: draft.thread_id,
      turn_ids: draft.turn_ids,
      topic,
      text,
      conditions,
      attribution,
      ...(copy || draft.operation === "new"
        ? { operation: "new" }
        : { operation: "revise", conclusion_id: draft.id, revision: draft.revision - 1 }),
    });
  return (
    <section aria-label="写入预览" className={styles.preview}>
      <h3>
        写入预览 · {name} / {{ new: "新增", append: "补充", revise: "修订" }[draft.operation]}
      </h3>
      <label>
        目标议题
        <input className={input} value={topic} onChange={(e) => setTopic(e.target.value)} />
      </label>
      {draft.previous_text && (
        <blockquote>
          修改前<p>{draft.previous_text}</p>
        </blockquote>
      )}
      <label>
        归属
        <select
          className={input}
          value={attribution}
          onChange={(e) => {
            setAttribution(e.target.value as Draft["attribution"]);
            if (e.target.value === "expert") {
              setConditions("");
              setText("");
            }
          }}
        >
          <option value="personal">我的对话结论</option>
          {draft.sources?.length > 0 && <option value="expert">TA 的原话摘录</option>}
        </select>
      </label>
      {attribution === "expert" ? (
        <label>
          从参考原文中完整摘录
          <select className={input} value={text} onChange={(e) => setText(e.target.value)}>
            <option value="">选择本人原话</option>
            {draft.sources
              .filter((s) => s.public_kind !== "institution")
              .map((s, i) => (
                <option key={i} value={s.quote}>
                  {s.quote}
                </option>
              ))}
          </select>
          <p>{text}</p>
        </label>
      ) : (
        <>
          <label>
            拟写入的结论
            <textarea rows={4} className={input} value={text} onChange={(e) => setText(e.target.value)} />
          </label>
          <label>
            适用条件
            <input className={input} value={conditions} onChange={(e) => setConditions(e.target.value)} />
          </label>
        </>
      )}
      <div>
        对话出处 ·{" "}
        {draft.origin_deleted
          ? "原会话已删除"
          : thread?.turns
              .filter((t) => draft.turn_ids.includes(t.id))
              .map((t) => (
                <a key={t.id} href={`#turn-${t.id}`}>
                  {t.question} ↑{" "}
                </a>
              ))}
      </div>
      <References sources={draft.sources} />
      <div className={styles.row}>
        {dirty ? (
          <button className={primary} disabled={!topic.trim() || !text.trim()} onClick={() => void preview()}>
            重新预览
          </button>
        ) : (
          <button className={primary} onClick={() => void act({ action: "confirm", token: draft.token })}>
            确认写入
          </button>
        )}
        {draft.operation !== "new" && !draft.origin_deleted && (
          <button className={secondary} onClick={() => void preview(true)}>
            另存预览
          </button>
        )}
        <button className={quiet} onClick={() => void act({ action: "cancel", token: draft.token })}>
          取消写入
        </button>
      </div>
    </section>
  );
}

export default function ExpertChat({ id, name, start, children, wikiTopics = [] }: Props) {
  const [data, setData] = useState<Workspace>();
  const [active, setActive] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [mode, setMode] = useState<Mode>("actual");
  const [question, setQuestion] = useState("");
  const [topic, setTopic] = useState("");
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  const panel = useRef<HTMLElement>(null);
  const box = useRef<HTMLTextAreaElement>(null);
  const locked = useRef(false);
  const pendingRefresh = useRef(false);
  const reading = useRef<AbortController | null>(null);
  const newThread = useRef(false);

  useEffect(() => {
    const refresh = (event: Event) => {
      if (event instanceof CustomEvent && event.detail !== id) return;
      if (locked.current) {
        // Revalidate once after the action. An earlier read can miss its commit.
        pendingRefresh.current = true;
        return;
      }
      reading.current?.abort();
      setReload((n) => n + 1);
    };
    window.addEventListener("expert-public-changed", refresh);
    window.addEventListener("focus", refresh);
    return () => {
      window.removeEventListener("expert-public-changed", refresh);
      window.removeEventListener("focus", refresh);
    };
  }, [id]);

  useEffect(() => {
    if (locked.current) return;
    const controller = new AbortController();
    reading.current = controller;
    request(id, undefined, controller.signal)
      .then((next) => {
        if (controller.signal.aborted || locked.current) return;
        setData(next);
        setActive(
          (previous) =>
            next.preview?.thread_id ||
            (newThread.current
              ? ""
              : previous && next.threads.some((t) => t.id === previous)
                ? previous
                : next.active_thread || next.threads[0]?.id || ""),
        );
        if (next.preview) setOpen(true);
        setError("");
      })
      .catch(() => {
        if (!controller.signal.aborted) setError("无法读取私人对话，请重新加载。");
      });
    return () => {
      controller.abort();
      reading.current = null;
    };
  }, [id, reload]);

  useEffect(() => {
    if (!start) return;
    setOpen(true);
    setTopic(start.topic);
    requestAnimationFrame(() => {
      panel.current?.scrollIntoView({ block: "start" });
      box.current?.focus({ preventScroll: true });
    });
  }, [start]);

  const thread = data?.threads.find((t) => t.id === active);
  const draft = data?.preview;
  const act: Act = async (action) => {
    if (locked.current) return;
    locked.current = true;
    reading.current?.abort();
    setBusy(true);
    setError("");
    try {
      const next = await request(id, action);
      if (!pendingRefresh.current) setData(next);
      setDeleting(false);
      setSelected([]);
      if (action.action === "ask") {
        newThread.current = false;
        setQuestion("");
      }
      if (action.action === "delete_thread") setActive("");
      else if (next.active_thread || next.preview)
        setActive(next.preview?.thread_id || next.active_thread || "");
      if (next.preview || action.action === "ask") {
        setOpen(true);
        requestAnimationFrame(() =>
          panel.current
            ?.querySelector(next.preview ? '[aria-label="写入预览"]' : "article:last-of-type")
            ?.scrollIntoView({ block: "nearest" }),
        );
      }
    } catch (e) {
      setError(
        e instanceof Error && !(e instanceof TypeError) ? e.message : "连接中断，请重新加载核对结果。",
      );
    } finally {
      setBusy(false);
      locked.current = false;
      if (pendingRefresh.current) {
        pendingRefresh.current = false;
        setReload((n) => n + 1);
      }
    }
  };
  const switchThread = (value: string) => {
    newThread.current = !value;
    setActive(value);
    setDeleting(false);
    setTopic("");
    setQuestion("");
    setMode("actual");
    setSelected([]);
    setOpen(true);
  };
  const conclusions = data?.conclusions ?? [];
  const topics = Array.from(new Set(conclusions.map((c) => c.topic)));
  const saved = new Map<string, ReactNode>();
  for (const title of topics) {
    saved.set(
      title,
      <section className={styles.chat} key={title}>
        <fieldset disabled={busy} className={styles.saved}>
          {!wikiTopics.includes(title) && <h3 className="expert-topic-title">{title}</h3>}
          {conclusions
            .filter((c) => c.topic === title)
            .map((c) => (
              <article key={c.id}>
                <strong>{c.attribution === "personal" ? "我的对话结论" : "TA 的原话摘录"}</strong>
                <small> · {new Date(c.confirmed_at).toLocaleString("zh-CN")} 确认</small>
                {c.stale && <p role="status">依据已变化，待复核</p>}
                <p>{c.text}</p>
                {c.conditions && <p>适用条件 · {c.conditions}</p>}
                <References sources={c.sources} />
                {c.origin_deleted && <small>原会话已删除</small>}
                {!draft && (
                  <div className={styles.row}>
                    {!c.origin_deleted && (
                      <button
                        className={quiet}
                        onClick={() => {
                          switchThread(c.thread_id);
                          setSelected(c.turn_ids);
                          requestAnimationFrame(() =>
                            document
                              .getElementById(`turn-${c.turn_ids[0]}`)
                              ?.scrollIntoView({ block: "center" }),
                          );
                        }}
                      >
                        回看对话 · {c.turn_ids.length} 轮
                      </button>
                    )}
                    {!c.stale && !(c.origin_deleted && c.attribution === "expert") && (
                      <button
                        className={quiet}
                        onClick={() =>
                          void act({
                            action: "preview",
                            operation: "revise",
                            thread_id: c.thread_id,
                            turn_ids: c.turn_ids,
                            conclusion_id: c.id,
                            revision: c.revision,
                            text: c.text,
                            topic: c.topic,
                            conditions: c.conditions,
                            attribution: c.attribution,
                          })
                        }
                      >
                        修订
                      </button>
                    )}
                    <button
                      className={quiet}
                      onClick={() => void act({ action: "undo", conclusion_id: c.id, revision: c.revision })}
                    >
                      撤销上次写入
                    </button>
                    <button
                      className={quiet}
                      onClick={() => {
                        if (window.confirm("删除这条结论和修订记录？"))
                          void act({
                            action: "delete_conclusion",
                            conclusion_id: c.id,
                            revision: c.revision,
                          });
                      }}
                    >
                      删除结论
                    </button>
                  </div>
                )}
              </article>
            ))}
        </fieldset>
      </section>,
    );
  }
  return (
    <>
      <section ref={panel} className={styles.chat} aria-label="私人对话">
        {open && (
          <div className="expert-section-head">
            <h2 className="expert-section-title">与 {name} 对话</h2>
            {!draft && (
              <button className={quiet} onClick={() => setOpen(false)}>
                收起对话
              </button>
            )}
          </div>
        )}
        {error && (
          <div role="alert">
            {error}{" "}
            <button className={quiet} onClick={() => setReload((n) => n + 1)}>
              重新加载
            </button>
          </div>
        )}
        {busy && <p role="status">正在核对资料，请稍候…</p>}
        {data?.notice && <p role="status">{data.notice}</p>}
        {data && (
          <fieldset disabled={busy}>
            {open && (
              <>
                <small>仅当前浏览器可读取。清除 Cookie 后将失去访问权限。</small>
                <div className={styles.row}>
                  <select
                    disabled={!!draft}
                    aria-label="对话记录"
                    className={input}
                    value={active}
                    onChange={(e) => switchThread(e.target.value)}
                  >
                    <option value="">新对话</option>
                    {data.threads.map((t) => (
                      <option key={t.id} value={t.id}>
                        {t.title}
                      </option>
                    ))}
                  </select>
                  {thread && !draft && (
                    <button className={quiet} onClick={() => setDeleting(true)}>
                      删除对话
                    </button>
                  )}
                </div>
                {deleting && (
                  <div className={styles.preview}>
                    <p>删除后无法恢复对话。要保留已确认的文字和出处说明吗？</p>
                    <div className={styles.row}>
                      {[true, false].map((keep) => (
                        <button
                          key={String(keep)}
                          className={secondary}
                          onClick={() =>
                            void act({ action: "delete_thread", thread_id: active, keep_conclusions: keep })
                          }
                        >
                          {keep ? "保留结论并删除对话" : "连同结论一起删除"}
                        </button>
                      ))}
                      <button className={quiet} onClick={() => setDeleting(false)}>
                        取消删除
                      </button>
                    </div>
                  </div>
                )}
                {thread?.turns.map((t) => (
                  <article id={`turn-${t.id}`} key={t.id}>
                    <strong>{t.question}</strong>
                    <p>
                      <small>
                        {t.personal
                          ? "我的对话结论"
                          : t.mode === "actual"
                            ? "本人表达 · 资料核对"
                            : "AI 模拟推演 · 非本人回答"}
                      </small>
                    </p>
                    <p>{t.answer}</p>
                    <References sources={t.sources} />
                    {!draft && !t.stale && !t.personal && (
                      <label className={styles.pick}>
                        <input
                          type="checkbox"
                          checked={selected.includes(t.id)}
                          onChange={(e) =>
                            setSelected(
                              e.target.checked ? [...selected, t.id] : selected.filter((i) => i !== t.id),
                            )
                          }
                        />{" "}
                        选取这轮对话
                      </label>
                    )}
                  </article>
                ))}
                {draft ? (
                  <Preview key={draft.token} draft={draft} name={name} thread={thread} act={act} />
                ) : (
                  <>
                    {selected.length > 0 && (
                      <div className={styles.row}>
                        <button
                          className={secondary}
                          onClick={() =>
                            void act({ action: "preview", topic, thread_id: active, turn_ids: selected })
                          }
                        >
                          预览结论（{selected.length} 轮）
                        </button>
                        {conclusions
                          .filter((c) => c.thread_id === active && !c.stale && c.attribution === "personal")
                          .map((c) => (
                            <button
                              className={quiet}
                              key={c.id}
                              onClick={() =>
                                void act({
                                  action: "preview",
                                  operation: "append",
                                  thread_id: active,
                                  turn_ids: selected,
                                  conclusion_id: c.id,
                                  revision: c.revision,
                                })
                              }
                            >
                              补充到「{c.topic}」
                            </button>
                          ))}
                      </div>
                    )}
                    <div className={styles.row}>
                      {(["actual", "simulate"] as const).map((m) => (
                        <button
                          key={m}
                          aria-pressed={m === mode}
                          className={m === mode ? secondary : quiet}
                          onClick={() => setMode(m)}
                        >
                          {m === "actual" ? "核对本人表达" : "AI 模拟推演"}
                        </button>
                      ))}
                      {topic && (
                        <button className={quiet} onClick={() => setTopic("")}>
                          议题 · {topic} ×
                        </button>
                      )}
                    </div>
                    <textarea
                      className={input}
                      aria-label="向专家提问"
                      ref={box}
                      rows={3}
                      value={question}
                      onChange={(e) => setQuestion(e.target.value)}
                      placeholder={
                        mode === "actual" ? "TA 在不同时间如何谈这个问题？" : "基于已有观点推演，回答仅供参考"
                      }
                    />
                    <div className={styles.row}>
                      <button
                        disabled={!question.trim()}
                        className={primary}
                        onClick={() => void act({ action: "ask", mode, question, topic, thread_id: active })}
                      >
                        发送
                      </button>
                      <small>说「把第二点记下来」或选取消息，经你确认后才写入。</small>
                    </div>
                  </>
                )}
              </>
            )}
            {topics.filter((title) => !wikiTopics.includes(title)).map((title) => saved.get(title))}
          </fieldset>
        )}
      </section>
      <SavedByTopic.Provider value={saved}>{children}</SavedByTopic.Provider>
    </>
  );
}
