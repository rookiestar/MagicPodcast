"use client";

import { useMemo, useState } from "react";
import { formatPlaybackTime } from "@/lib/episodeDisplay";
import type { EpisodeTopic } from "./episodeReading";
import styles from "./InboxPage.module.css";
import reading from "./EpisodeReading.module.css";

interface MapProps {
  topics: EpisodeTopic[];
  durationMs: number;
  onLocate?: (startMs: number) => void;
  onReload?: () => Promise<EpisodeTopic[]>;
}

// Use intact sentences from the saved topic, including qualifications. Do not
// paraphrase or turn a question from the interviewer into a finding.
function excerpt(body: string) {
  const sentences = body.trim().split(/(?<=[。！？!?])\s*|\n+/u);
  const contrasts = sentences.filter(sentence =>
    /修正|澄清|反驳|不同意|不同看法|改口|此前|起初|原先|但[是他她仍这也]|然而|分歧|转而|后来认为/.test(sentence));
  const last = sentences.at(-1) ?? "";
  if (!contrasts.includes(last)) contrasts.push(last);
  return contrasts.join("");
}

function buildOutline(topics: EpisodeTopic[], durationMs: number) {
  const seen = new Set<string>();
  const branches = topics.flatMap(topic => {
    if (!topic?.title?.trim() || !topic.body?.trim() || !Number.isSafeInteger(topic.start_ms) ||
      topic.start_ms < 0 || (durationMs > 0 && topic.start_ms > durationMs)) return [];
    const identity = JSON.stringify([topic.start_ms, topic.title, topic.body]);
    if (seen.has(identity)) return [];
    seen.add(identity);
    return [{ ...topic, point: excerpt(topic.body), identity }];
  }).sort((a, b) => a.start_ms - b.start_ms);
  // Do not present a partial outline as a whole-episode map.
  const complete = durationMs > 0 && [0, 1, 2].every(third =>
    branches.some(branch => Math.min(2, Math.floor(3 * branch.start_ms / durationMs)) === third));
  return { branches, complete };
}

export default function EpisodeMindMap({ topics, durationMs, onLocate, onReload }: MapProps) {
  const [expanded, setExpanded] = useState(false);
  const [textOnly, setTextOnly] = useState(false);
  const [retry, setRetry] = useState<EpisodeTopic[]>();
  const [status, setStatus] = useState<"idle" | "reading" | "failed">("idle");
  const { branches, complete } = useMemo(() => buildOutline(retry ?? topics, durationMs), [topics, retry, durationMs]);
  const reload = async () => {
    if (!onReload) return;
    setStatus("reading");
    try {
      const next = await onReload();
      if (!buildOutline(next, durationMs).complete) throw new Error("Incomplete outline");
      setRetry(next);
      setStatus("idle");
    } catch {
      setStatus("failed");
    }
  };
  if (!branches.length && !onReload) return null;
  return (
    <section className={styles.minutesSection} aria-label="核心观点">
      {branches.length > 0 && <header className={reading.toolbar}>
        <h2 className={styles.minutesSummaryTitle}>核心观点</h2>
        {complete && (
          <div>
            <button type="button" onClick={() => setTextOnly(value => !value)}>
              {textOnly ? "查看导图" : "文字大纲"}
            </button>
            <button type="button" onClick={() => setExpanded(value => !value)}>
              {expanded ? "恢复字号" : "放大阅读"}
            </button>
          </div>
        )}
      </header>}
      {complete ? (
        <p className={styles.minutesAiNotice}>{textOnly ? "文字大纲" : "整集思维导图"} · MagicPodcast 根据纪要主题提炼</p>
      ) : (
        <div className={reading.toolbar}>
          <p className={styles.minutesAiNotice} role="status">
            {status === "failed" ? "暂时无法生成导图，仍可阅读已有内容。" : "主题依据不足，暂时无法绘制整集导图。"}
          </p>
          {onReload && <button type="button" disabled={status === "reading"} onClick={reload}>
            {status === "reading" ? "读取中…" : "重试导图"}
          </button>}
        </div>
      )}
      {!!branches.length && (
        <ol className={reading.outline} aria-label={complete && !textOnly ? "整集思维导图" : "观点大纲"}
          data-tree={complete && !textOnly} data-expanded={expanded}>
          {branches.map(branch => (
            <li key={branch.identity}>
              <div>
                <strong>{branch.title}</strong>
                <button type="button" onClick={() => onLocate?.(branch.start_ms)}
                  aria-label={`定位逐字稿 ${formatPlaybackTime(branch.start_ms / 1000)} · ${branch.title}`}>
                  {formatPlaybackTime(branch.start_ms / 1000)}
                </button>
              </div>
              <p>{branch.point}</p>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}
