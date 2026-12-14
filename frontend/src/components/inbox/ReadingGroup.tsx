"use client";

import { useMemo, useState, type ReactNode } from "react";
import { formatPlaybackTime } from "@/lib/episodeDisplay";
import type { TranscriptSegment } from "@/types/processing";
import styles from "./TranscriptPeople.module.css";

export function readingRange(group: TranscriptSegment[]) {
  if (!group.length) return "";
  const start = formatPlaybackTime(group[0].start_ms / 1000);
  const end = formatPlaybackTime(group[group.length - 1].start_ms / 1000);
  return start === end ? start : `${start} – ${end}`;
}

type PreviewProps = {
  group: TranscriptSegment[];
  nameFor: (segment: TranscriptSegment) => string;
  locate: (order: number) => void;
};

export function ReadingPreview({ group, nameFor, locate }: PreviewProps) {
  const [open, setOpen] = useState(false);
  return <details className={styles.readingPreview} onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>预览 {group.length} 条发言 · {readingRange(group)}</summary>
    {open && group.map(segment => <div key={segment.order} className={styles.fragment}>
      <small>{formatPlaybackTime(segment.start_ms / 1000)} · {nameFor(segment)}</small>
      <p>{segment.text}</p>
      <button type="button" onClick={() => locate(segment.order)}>定位 / 试听</button>
    </div>)}
  </details>;
}

export default function ReadingGroup({ group, nameFor, locate, label, disabled, split, edit, separate, children }: PreviewProps & {
  label: string;
  disabled: boolean;
  split: Record<string, boolean> | undefined;
  edit: (segment: TranscriptSegment) => void;
  separate: (source: TranscriptSegment[], restore: boolean) => void;
  children: ReactNode;
}) {
  const sources = useMemo(() => {
    const map = new Map<string, TranscriptSegment[]>();
    for (const segment of group) {
      if (!map.has(segment.speaker)) map.set(segment.speaker, []);
      map.get(segment.speaker)!.push(segment);
    }
    return [...map.values()];
  }, [group]);
  const pending = group.filter(segment => nameFor(segment) === label);
  const review = group.filter(segment => segment.needs_review);
  const names = [...new Set(group.map(nameFor).filter(name => name !== label))];
  return <section aria-label={label} className={styles.match}>
    <div className={styles.matchHeader}>
      <strong className={styles.matchTitle}>{label}{!!names.length && ` · ${names.join("、")}`}</strong>
      <button type="button" className={styles.editAction} disabled={disabled}
        onClick={() => edit(pending[0] ?? group[0])}>{pending.length ? "填写姓名" : "修改归属"}</button>
    </div>
    <p>{pending.length ? `${pending.length} 条发言待确认` : "已确认全部发言"}</p>
    <ReadingPreview group={group} nameFor={nameFor} locate={locate} />
    {!!review.length && <details>
      <summary>{review.length} 条发言需要核对</summary>
      {review.map(segment => <p key={segment.order}>
        <button type="button" onClick={() => locate(segment.order)}>核对 {formatPlaybackTime(segment.start_ms / 1000)}</button> {segment.text}
      </p>)}
    </details>}
    {(sources.length > 1 || split?.[group[0].speaker]) && <details>
      <summary>调整说话人分组</summary>
      <p>若有不同的人说话，可以按时间范围拆开。已确认的姓名会保留。</p>
      {sources.map(source => {
        const restore = !!split?.[source[0].speaker];
        return <div className={styles.fragment} key={source[0].speaker}>
          <ReadingPreview group={source} nameFor={nameFor} locate={locate} />
          <button type="button" disabled={disabled}
            onClick={() => separate(source, restore)}>{restore ? "撤销拆分" : "拆为独立说话人"}</button>
        </div>;
      })}
    </details>}
    {children}
  </section>;
}
