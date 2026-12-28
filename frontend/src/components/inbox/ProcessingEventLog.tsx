import type { EpisodeAudioAsset, ProcessingRunDetail, ProcessingRunEvent } from "@/types/processing";
import styles from "./InboxPage.module.css";

export const stepLabels: Record<string, string> = {
  part_combining: "开始汇总整集内容",
  audio_compression_disabled: "自动压缩已关闭 · 已跳过",
  audio_compression_unknown: "转写前自动压缩开关读取失败 · 未压缩",
  audio_compression_unsupported: "当前音频来源不支持自动压缩 · 已跳过",
  audio_compression_queued_before_enable: "自动压缩已开启 · 已跳过，任务在开启前已排队",
  audio_compression_unavailable: "自动压缩已开启 · 音频已变化或不可用，未压缩",
  audio_compression_already_compressed: "自动压缩已开启 · 跳过压缩，音频已压缩",
  audio_compression_started: "自动压缩已开启 · 开始检查音频",
  audio_compression_low_bitrate: "自动压缩已开启 · 已跳过，原音频码率已较低",
  audio_compression_estimated_savings: "自动压缩已开启 · 跳过压缩，预计节省不足 20%",
  audio_compression_actual_savings: "自动压缩已开启 · 实际节省不足 20%，保留原音频",
  audio_compression_failed: "自动压缩已开启 · 压缩失败",
  audio_prepare: "准备与校验音频",
  transcription: "飞书妙记转写",
  minutes_enrichment: "等待飞书智能纪要",
  episode_notes: "生成单集纪要",
  artifact_publish: "发布转写内容",
  drive_upload_ready: "准备上传音频",
  drive_upload_intent: "开始上传音频",
  drive_uploaded: "音频已上传",
  minutes_upload_ready: "准备创建妙记",
  minutes_upload_intent: "开始创建妙记",
  minutes_created: "妙记已创建",
  minutes_enrichment_waiting: "等待智能纪要补全",
  transcript_stored: "逐字稿已保存",
};

const logTime = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit",
  second: "2-digit", hour12: false,
});

const eventLabels: Record<string, string> = {
  created: "已创建", retry_created: "已创建重试任务", started: "开始",
  waiting: "等待结果", completed: "已完成", step_completed: "已完成",
  failed: "失败", cancelled: "已取消", retry_scheduled: "等待重试",
};

function isAudioRetry(row: ProcessingRunEvent) {
  return row.step === "audio_prepare" && row.kind === "retry_scheduled";
}

function rowsFor(detail: ProcessingRunDetail | null, audio: EpisodeAudioAsset | null) {
  const rows = [...(detail?.events ?? [])];
  const run = detail?.run;
  // Runs predating the journal still have authoritative lifecycle timestamps.
  function add(kind: string, at?: string, step = "") {
    if (at) rows.push({ id: -rows.length - 1, occurred_at: at, step, kind });
  }
  if (run && !rows.some(event => ["created", "retry_created"].includes(event.kind))) {
    add(run.previous_run_id ? "retry_created" : "created", run.created_at);
    if (!rows.some(event => event.kind === "started" && event.attempt === 1)) add("started", run.started_at);
    if (!rows.some(event => event.kind === run.status)) add(run.status, run.cancelled_at || run.finished_at);
  }
  if (!run && audio) {
    add("created", audio.queued_at, "音频准备");
    add("started", audio.downloading_at, "下载音频");
    add("completed", audio.ready_at, "音频准备");
    add("failed", audio.failed_at, "音频准备");
  }
  // The API already orders sub-millisecond events by their full timestamps.
  // Stable sort keeps that precision when merging older lifecycle records.
  let attempt = rows.filter(isAudioRetry).length;
  return rows
    .sort((a, b) => Date.parse(b.occurred_at) - Date.parse(a.occurred_at))
    .map(row => isAudioRetry(row) ? { ...row, attempt: attempt-- } : row);
}

function eventText(row: ProcessingRunEvent) {
  const compressed = /^audio_compression_completed:(\d+):(\d+)$/.exec(row.step);
  if (compressed) {
    const mb = (bytes: string) => (Number(bytes) / 1_000_000).toFixed(2);
    return `自动压缩已开启 · 压缩成功，${mb(compressed[1])} MB → ${mb(compressed[2])} MB`;
  }
  const part = /^part_(\d+)_of_(\d+)$/.exec(row.step);
  if (part) return `开始处理第 ${part[1]}/${part[2]} 段`;
  const name = stepLabels[row.step] || row.step || "转写任务";
  if (row.kind === "milestone") return name;
  if (isAudioRetry(row)) {
    return `音频下载 · 第 ${row.attempt} 次失败`;
  }
  if (row.kind === "started" && (row.attempt ?? 0) > 1) {
    return `${name} · 第 ${row.attempt} 次尝试`;
  }
  return `${name} · ${eventLabels[row.kind] || row.kind}`;
}

export default function ProcessingEventLog({ detail, audio }: {
  detail: ProcessingRunDetail | null;
  audio: EpisodeAudioAsset | null;
}) {
  const rows = rowsFor(detail, audio);
  if (!rows.length) return <p className={styles.processingHint}>暂无步骤记录</p>;
  return (
    <ol className={styles.processingEventList} aria-label="运行步骤，最新在前">
      {rows.map(row => {
        const date = new Date(row.occurred_at);
        return (
          <li key={row.id} data-kind={row.kind}>
            <time dateTime={row.occurred_at} title={date.toLocaleString("zh-CN")}>
              {logTime.format(date)}
            </time>
            <span>
              {eventText(row)}
              {row.error_code && <small>{row.error_code}</small>}
            </span>
          </li>
        );
      })}
    </ol>
  );
}
