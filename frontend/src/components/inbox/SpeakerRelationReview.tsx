"use client";

import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import type { PersonReviewMatch, SpeakerRelationCandidate } from "@/types/episodeCopilot";
import type { TranscriptSegment } from "@/types/processing";
import styles from "./TranscriptPeople.module.css";

const states: Record<string, string> = {
  direct: "直接证据", inferred: "综合建议 · 待确认", conflict: "存在冲突 · 请选择",
  insufficient: "姓名待确认", not_assessed: "本次未给出判断", invalid_evidence: "证据待核对",
};

export default function SpeakerRelationReview({ match, label = match.speaker_label, aliases, candidates, group, disabled, adjusted, currentName, panelBodyRef, onChange, onLocate }: {
  match: PersonReviewMatch;
  label?: string;
  aliases?: ReadonlyMap<string, string>;
  candidates: SpeakerRelationCandidate[];
  group: TranscriptSegment[];
  disabled: boolean;
  adjusted: boolean;
  currentName: (segment: TranscriptSegment) => string;
  panelBodyRef: RefObject<HTMLDivElement>;
  onChange: (patch: Partial<PersonReviewMatch>) => void;
  onLocate: (order: number) => void;
}) {
  const [editing, setEditing] = useState(false);
  // 范围展开只是界面状态，与人物识别草稿数据分离；收起不重置任何修改。
  const [rangeOpen, setRangeOpen] = useState(false);
  const cardRef = useRef<HTMLElement>(null);
  const rangeSummaryRef = useRef<HTMLElement>(null);
  const pendingCollapse = useRef(false);
  const relation = match.relation!;
  // Only annotate generated explanations. Keep source quotes and the
  // evidence returned with draft decisions byte-for-byte intact.
  const explain = (reason: string) => {
    if (!aliases || !reason) return reason;
    for (const [source, alias] of [...aliases].sort(([a], [b]) => b.length - a.length)) {
      reason = reason.replaceAll(source, alias);
    }
    return reason;
  };
  const evidenceCandidates = relation.candidates;
  const hasChoice = !!match.choice && !!match.display_name.trim();
  const chosenSuggestion = evidenceCandidates.find(candidate => candidate.id === match.choice);
  const manualChoice = hasChoice && (!chosenSuggestion || chosenSuggestion.display_name !== match.display_name.trim());
  const changed = group.some(segment => match.orders.includes(segment.order) && currentName(segment) !== (aliases?.get(segment.speaker) || segment.reading_speaker || segment.speaker) && currentName(segment) !== match.display_name);
  const collapseRange = () => {
    if (!rangeOpen) return;
    pendingCollapse.current = true;
    setRangeOpen(false);
  };
  // 收起后先在弹窗内容区内把当前卡片定位回可见顶部，再把焦点交回范围展开入口；
  // focus({ preventScroll }) 避免浏览器焦点滚动与显式定位互相拉扯。
  useLayoutEffect(() => {
    if (!pendingCollapse.current) return;
    pendingCollapse.current = false;
    const card = cardRef.current;
    const summary = rangeSummaryRef.current;
    const container = panelBodyRef.current;
    if (card && container) {
      const offset = card.getBoundingClientRect().top - container.getBoundingClientRect().top;
      container.scrollTop += offset;
    }
    summary?.focus({ preventScroll: true });
  }, [rangeOpen, panelBodyRef]);
  return <section ref={cardRef} className={styles.match} aria-label={`核对 ${label}`}>
    <div className={styles.matchHeader}>
      <label className={styles.matchTitle}>
        <input type="checkbox" aria-label={`应用 ${label}`} checked={match.selected}
          disabled={disabled || !hasChoice || !match.orders.length}
          onChange={event => onChange({ selected: event.target.checked })} />
        {label}<span>→</span>{hasChoice ? match.display_name : "未匹配"}
      </label>
      <button type="button" className={styles.editAction} disabled={disabled} aria-expanded={editing}
        onClick={() => setEditing(!editing)}>{editing ? "收起编辑" : hasChoice ? "更换人物" : "选择人物"}</button>
    </div>
    <p>{match.orders.length} 段{match.orders.length === group.length ? " · 全部发言" : " · 人工调整范围"} · {match.applied ? (adjusted ? "当前归属已调整" : "已应用") : manualChoice ? "人工选择 · 待确认" : hasChoice && relation.state === "conflict" ? "候选已选择 · 待确认" : states[relation.state] || "待确认"}</p>
    {editing && <div className={styles.fields}>
      <label>人物
        <select aria-label={`${label} 人物`} value={match.choice || ""} disabled={disabled}
          onChange={event => {
            const choice = event.target.value;
            const candidate = candidates.find(person => person.id === choice);
            onChange({ choice, display_name: candidate?.display_name || (choice === "manual" ? "" : match.speaker_label),
              role: candidate?.role || "unknown", selected: false, role_edited: false, person_id: undefined });
          }}>
          <option value="">暂不匹配</option>
          {candidates.map(person => <option key={person.id} value={person.id}>{person.display_name}{candidates.some(other => other.id !== person.id && other.display_name === person.display_name) ? `（${person.identity_note || person.id}）` : ""}</option>)}
          <option value="manual">填写其他姓名</option>
        </select>
      </label>
      {match.choice && <>
        <label>姓名<input aria-label={`${label} 姓名`} value={match.display_name} disabled={disabled}
          onChange={event => onChange({ display_name: event.target.value })} /></label>
        <label>角色<select aria-label={`${label} 角色`} value={match.role} disabled={disabled}
          onChange={event => onChange({ role: event.target.value, role_edited: true })}>
          <option value="unknown">未确认</option><option value="host">主持人</option><option value="guest">嘉宾</option>
        </select></label>
      </>}
    </div>}
    <details>
      <summary>{manualChoice ? "查看原始建议依据" : "查看依据"}</summary>
      {relation.reason && <p>{explain(relation.reason)}</p>}
      {evidenceCandidates.map(candidate => <div key={candidate.id}>
        <strong>{candidate.display_name}</strong>
        <p>{explain(candidate.reason)}</p>
        {[...(candidate.evidence || []).map(e => ({...e, counter: false})), ...(candidate.counter_evidence || []).map(e => ({...e, counter: true}))].map((evidence, index) => <div className={styles.evidencePreview} key={`${candidate.id}:${index}`}>
          <small>{evidence.counter ? "待解决的矛盾" : "支持依据"} · {evidence.source === "transcript" ? `片段 ${evidence.fragment}` : "节目资料"}</small>
          <blockquote>{evidence.quote}</blockquote>
          {evidence.source === "transcript" && evidence.fragment > 0 && <button type="button" aria-label={`查看原文片段 ${evidence.fragment}`} onClick={() => onLocate(evidence.fragment)}>查看原文</button>}
        </div>)}
      </div>)}
    </details>
    {changed && <p className={styles.exception}>应用将覆盖所选片段的现有姓名；可展开范围保留人工例外。</p>}
    <details open={rangeOpen}>
      <summary ref={rangeSummaryRef} onClick={event => {
        // 受控 details：接管原生切换，保证 open 属性与界面状态一致。
        event.preventDefault();
        if (rangeOpen) collapseRange();
        else setRangeOpen(true);
      }}>调整范围 · {match.orders.length} / {group.length} 段</summary>
      <div className={styles.rangeBar}>
        <span className={styles.rangeIdentity}>{label}<span aria-hidden="true">→</span>{hasChoice ? match.display_name : "未匹配"}</span>
        <span className={styles.rangeCount}>已选 {match.orders.length} / {group.length} 段</span>
        <button type="button" onClick={collapseRange}>收起范围</button>
      </div>
      {group.map(segment => <div className={styles.fragment} key={segment.order}>
        <label><input type="checkbox" aria-label={`选择片段 ${segment.order}`} disabled={disabled} checked={match.orders.includes(segment.order)}
          onChange={event => onChange({ orders: event.target.checked ? [...match.orders, segment.order].sort((a,b) => a-b) : match.orders.filter(order => order !== segment.order) })} />{segment.text}</label>
        <small>当前：{currentName(segment)} → {match.orders.includes(segment.order) && hasChoice ? match.display_name : "保持原状"}</small>
        <button type="button" onClick={() => onLocate(segment.order)}>定位 / 试听</button>
      </div>)}
    </details>
  </section>;
}
