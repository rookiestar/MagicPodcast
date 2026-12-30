import {
  IconAlertCircle,
  IconChevronRight,
  IconCircleCheck,
  IconClock,
} from "@tabler/icons-react";

import { formatDateTime, isValidDisplayDate } from "@/lib/timeUtils";
import type { Job } from "@/types";
import styles from "./JobExecutionDetails.module.css";

type Execution = NonNullable<Job["executions"]>[number];
type Attempt = NonNullable<Job["feed_attempts"]>[number];

const outcomes = {
  failed: { label: "抓取失败", tone: "failure", order: 0 },
  unattempted: { label: "未尝试", tone: "warning", order: 1 },
  alternative: { label: "备用来源成功", tone: "warning", order: 2 },
  success: { label: "抓取成功", tone: "success", order: 3 },
  pending: { label: "待抓取", tone: "neutral", order: 4 },
  running: { label: "抓取中", tone: "neutral", order: 4 },
  skipped: { label: "已跳过", tone: "neutral", order: 4 },
  unknown: { label: "状态待确认", tone: "neutral", order: 4 },
} as const;

type Outcome = keyof typeof outcomes;
type PodcastResult = { outcome: Outcome; syncFailed: boolean };

const categoryLabels: Readonly<Record<string, string>> = {
  access_denied: "访问被拒绝",
  user_agent_denied: "访问被拒绝",
  user_agent_blocked: "同一来源的访问受限",
  network_error: "网络连接失败",
  queue_timeout: "本次等待来源超时",
  timeout: "抓取超时",
  cancelled: "抓取中断",
  rate_limited: "来源限流",
  http_error: "来源返回错误",
  service_unavailable: "来源暂不可用",
  parse_error: "订阅内容无法读取",
  invalid_request: "订阅地址无效",
  circuit_open: "暂停访问暂不可用的来源",
  policy_rejected: "来源访问受限",
  unattempted: "任务截止前未开始",
  not_observed: "未记录访问结果",
};

const phaseLabels: Readonly<Record<string, string>> = {
  access_gate: "等待同源访问许可",
  podcast_slot: "等待同一节目同步完成",
  domain_queue: "等待访问名额",
  rate_wait: "等待限速放行",
  request_started: "已开始请求",
  request_sent: "已发出请求",
  not_observed: "阶段未知",
  dns: "域名解析",
  connect: "连接",
  tls: "安全连接",
  response_header: "响应头",
  body_read: "读取内容",
};

const deniedCategories = new Set(["access_denied", "user_agent_denied"]);
const retryLabels: Readonly<Record<string, string>> = {
  access_denied_scheduled: "等待重试",
  access_denied_slot: "立即重试",
  retry_after_or_backoff: "等待重试",
  transient_backoff: "等待重试",
  access_denied_budget_exhausted: "已达重试上限",
  transient_budget_exhausted: "已达重试上限",
  access_denied_past_deadline: "剩余时间不足以重试",
  retry_after_past_deadline: "剩余时间不足以重试",
  transient_past_deadline: "剩余时间不足以重试",
  queue_budget_exhausted: "排队时间已用完",
  combined_budget_exhausted: "已达重试上限",
  caller_cancelled: "已主动取消任务",
  active_deadline: "单档实际处理时间已用完",
  batch_deadline: "已到任务截止时间",
  user_agent_denied_no_retry: "未安排重试",
  user_agent_blocked_no_retry: "未安排重试",
  circuit_open_no_retry: "未安排重试",
  non_retryable: "未安排重试",
};

const timeOfDay = new Intl.DateTimeFormat("zh-CN", {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});

function feedCategory(execution: Execution, finalAttempt?: Attempt) {
  // 旧执行记录可能把取消后的收尾统一记成未尝试，有明确的最终来源记录时以它为准。
  const observedCategory = finalAttempt?.error_category;
  return observedCategory && observedCategory !== "not_observed"
    ? observedCategory
    : execution.feed_error_category;
}

const localWaitPhases = new Set(["access_gate", "domain_queue", "rate_wait", "podcast_slot"]);

function classifyExecution(execution: Execution, finalAttempt?: Attempt): Outcome {
  const category = feedCategory(execution, finalAttempt);
  if (category === "unattempted" || category === "queue_timeout" ||
    (category === "cancelled" && localWaitPhases.has(finalAttempt?.failure_phase ?? ""))) return "unattempted";

  switch (execution.status) {
    case "failed":
    case "success": {
      if (execution.status === "failed" && category !== "none") return "failed";

      const source = finalAttempt?.error_category === "none" ? finalAttempt?.source_type : execution.feed_source_type;
      return source === "alternative" ? "alternative" : "success";
    }
    case "pending":
    case "running":
    case "skipped":
      return execution.status;
    default:
      return "unknown";
  }
}

function describeFailure(execution: Execution, finalAttempt?: Attempt) {
  if (execution.error_message === "process_interrupted") {
    return "抓取被中断";
  }

  const category = feedCategory(execution, finalAttempt);
  if (deniedCategories.has(category) && (finalAttempt?.source_type ?? execution.feed_source_type) === "primary") {
    return "原地址被拒绝";
  }
  if (category === "not_observed" && execution.error_message?.includes("context deadline exceeded")) {
    return "抓取超时";
  }
  if (category === "unattempted" && finalAttempt) return attemptMessage(finalAttempt);
  if (finalAttempt?.retry_decision === "active_deadline") return retryLabels.active_deadline;
  if (category === "cancelled" && finalAttempt?.retry_decision === "caller_cancelled") return retryLabels.caller_cancelled;
  if (categoryLabels[category]) {
    return categoryLabels[category];
  }
  return execution.error_message ? "展开查看失败原因" : "未记录失败原因";
}

function requestEvidence(attempt: Attempt) {
  if (attempt.http_status != null || attempt.first_byte_ms != null || attempt.failure_phase === "request_sent") {
    return "已发出请求";
  }
  if (attempt.error_category === "unattempted" && attempt.attempt_no === -1) return "未发出请求";
  if (attempt.derived_policy || attempt.error_category === "queue_timeout" ||
    localWaitPhases.has(attempt.failure_phase ?? "")) {
    return "未发出请求";
  }
  return "发出情况未知";
}

function attemptMessage(attempt: Attempt) {
  if (attempt.error_category === "unattempted") {
    if (attempt.retry_decision === "batch_deadline" || attempt.retry_decision === "caller_cancelled") {
      return retryLabels[attempt.retry_decision];
    }
    return "未观察到请求";
  }
  if (attempt.source_type === "primary" && deniedCategories.has(attempt.error_category)) {
    return "原地址被拒绝";
  }

  const source = attempt.source_type === "primary"
    ? "原始来源"
    : attempt.source_type === "alternative"
      ? "备用来源"
      : "来源";
  const result = attempt.error_category === "none"
    ? "抓取成功"
    : categoryLabels[attempt.error_category] || attempt.error_category_label || "未记录访问结果";
  return `${source} · ${result}`;
}

function attemptTone(attempt: Attempt) {
  if (attempt.error_category === "none") return "success";
  if (!attempt.error_category || attempt.error_category === "not_observed") return "neutral";
  return attempt.derived_policy || attempt.error_category === "unattempted" ? "warning" : "failure";
}

function formatDuration(duration: number) {
  const seconds = Math.floor(duration / 1000);
  if (seconds < 60) return `${seconds} 秒`;
  return `${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`;
}

function LogMetrics({ job, entries }: {
  job: Job;
  entries: PodcastResult[];
}) {
  const summary = job.root_cause_summary;
  const counts: Partial<Record<Outcome, number>> = {};
  for (const { outcome } of entries) counts[outcome] = (counts[outcome] ?? 0) + 1;
  const hasEntries = entries.length > 0;
  const hasOutcomes = hasEntries || Boolean(summary);
  const primary = hasEntries ? counts.success ?? 0 : summary?.primary_successes ?? 0;
  const alternative = hasEntries ? counts.alternative ?? 0 : summary?.alternative_successes ?? 0;
  const completed = hasEntries ? primary + alternative : summary?.final_successes ?? 0;
  const failed = hasEntries ? counts.failed ?? 0 : summary?.final_failures ?? job.error_count;
  const unattempted = hasEntries ? counts.unattempted ?? 0 : summary?.unattempted_feeds ?? 0;
  const syncFailed = entries.filter((entry) => entry.syncFailed).length;
  const total = hasEntries ? entries.length : summary?.total_feeds ?? job.podcasts_processed;
  const diagnosticCounts = [
    ["异常尝试", summary?.upstream_root_causes],
    ["策略记录", summary?.derived_policy_actions],
  ] as const;

  return (
    <section className={styles.overview} aria-labelledby={`job-${job.id}-feed-overview`}>
      <div className={styles.overviewHeading}>
        <h4 id={`job-${job.id}-feed-overview`}>抓取总览</h4>
        <span className={styles.secondary}>任务 #{job.id}</span>
      </div>
      <p className={styles.metrics}>
        <span><strong>{total}</strong> 个节目</span>
        {hasOutcomes && <span><strong>{completed}</strong> 个成功</span>}
        <span className={failed > 0 ? styles.failure : undefined}><strong>{failed}</strong> 个失败</span>
        {unattempted > 0 && <span className={styles.warning}><strong>{unattempted}</strong> 个未尝试</span>}
      </p>
      <p className={`${styles.metrics} ${styles.secondary}`}>
        {hasOutcomes && <span>原始来源成功 {primary}</span>}
        {hasOutcomes && <span>备用来源成功 {alternative}</span>}
        {syncFailed > 0 && <span className={styles.failure}>抓取后同步失败 {syncFailed} 个</span>}
        {job.episodes_found !== job.episodes_created && <span>发现 {job.episodes_found} 集</span>}
        <span>新增 {job.episodes_created} 集</span>
        <span>报告匹配 {job.episodes_matched} 集</span>
        {job.duration != null && <span>耗时 {formatDuration(job.duration)}</span>}
      </p>
      <StageTimes job={job} />
      {(summary || typeof job.batch_remaining_ms === "number") && (
        <details className={styles.technical}>
          <summary>任务诊断</summary>
          <dl className={styles.diagnostics}>
            {summary && <div><dt>来源覆盖</dt><dd>{summary.attempted_feeds}/{summary.total_feeds} 已尝试</dd></div>}
            {typeof job.batch_remaining_ms === "number" && (
              <div><dt>批次剩余时间</dt><dd>{Math.max(0, Math.round(job.batch_remaining_ms / 1000))} 秒</dd></div>
            )}
            {diagnosticCounts.map(([label, counts]) =>
              counts && Object.keys(counts).length > 0 && (
                <div key={label}>
                  <dt>{label}</dt>
                  <dd>{Object.entries(counts).map(([key, count]) =>
                    `${categoryLabels[key] || summary?.user_labels[key] || key} ${count} 次`,
                  ).join(" · ")}</dd>
                </div>
              ),
            )}
          </dl>
        </details>
      )}
    </section>
  );
}

function PodcastLog({ execution, attempts, outcome, syncFailed }: {
  execution: Execution;
  attempts: Attempt[];
} & PodcastResult) {
  const status = syncFailed ? { label: "同步失败", tone: "failure" } as const : outcomes[outcome];
  const title = execution.podcast_title || "未知节目";
  const finalAttempt = attempts.find((attempt) => attempt.is_final_result);
  const originalDenied = attempts.some((attempt) =>
    attempt.source_type === "primary" && deniedCategories.has(attempt.error_category),
  );
  const sourceNote = outcome === "alternative" && originalDenied ? "原地址被拒绝" : "";
  const detail = [sourceNote, syncFailed ? outcomes[outcome].label : `新增 ${execution.episodes_created} 集`]
    .filter(Boolean).join(" · ");
  const statusDetail = outcome === "failed"
    ? describeFailure(execution, finalAttempt)
    : outcome === "unattempted" ? describeFailure(execution, finalAttempt) : detail;
  const technicalFields = [
    ["订阅地址", execution.podcast_feed_url],
    ["本次来源地址", execution.feed_source_url],
    ["访问域名", execution.feed_target_domain],
    ["HTTP 状态", execution.feed_http_status],
    ["来源身份", execution.feed_identity_verification],
    ["内容时效", execution.feed_freshness],
    ["缓存", execution.feed_cache_status],
    ["内容抓取时间", isValidDisplayDate(execution.feed_snapshot_retrieved_at)
      ? formatDateTime(execution.feed_snapshot_retrieved_at)
      : null],
    ["响应耗时", execution.feed_response_time_ms > 0 ? `${execution.feed_response_time_ms} 毫秒` : null],
    ["出口", execution.feed_egress_id],
    ["断路状态", execution.feed_circuit_state],
    ["Retry-After", execution.feed_retry_after],
    ["ETag", execution.feed_etag],
    ["Last-Modified", execution.feed_last_modified],
    ["Cache-Control", execution.feed_cache_control],
  ] as const;
  const recordedFields = technicalFields.filter(([, value]) => value != null && value !== "");

  return (
    <details className={styles.podcast}>
      <summary className={styles.podcastSummary}>
        <IconChevronRight size={16} stroke={1.7} aria-hidden="true" className={styles.chevron} />
        <span className={styles.podcastLabel}>
          <strong>{title}</strong>
          <span className={outcome === "failed" ? styles.failure : styles.secondary}>{statusDetail}</span>
        </span>
        <span className={`${styles.status} ${styles[status.tone]}`}>{status.label}</span>
      </summary>
      <div className={styles.podcastBody}>
        {attempts.length > 0 ? (
          <ol className={styles.events} aria-label={`${title}的抓取记录，由新到旧`}>
            {attempts.map((attempt) => {
              const tone = attemptTone(attempt);
              const Icon = tone === "success" ? IconCircleCheck : tone === "neutral" ? IconClock : IconAlertCircle;
              const retry = attempt.retry_decision && attempt.retry_decision !== "not_needed" &&
                attempt.error_category !== "unattempted"
                ? retryLabels[attempt.retry_decision] || attempt.retry_decision
                : "";
              const sourceDetails = [
                attempt.target_domain,
                requestEvidence(attempt),
                attempt.identity_verification?.startsWith("verified_") ? "来源已核验" :
                  attempt.identity_verification?.startsWith("rejected_") ? "来源身份不符" : "",
                attempt.connect_ms != null ? `连接 ${attempt.connect_ms} 毫秒` : "",
                attempt.first_byte_ms != null ? `等待响应 ${attempt.first_byte_ms} 毫秒` : "",
                attempt.queue_ms != null ? `排队 ${attempt.queue_ms} 毫秒` : "",
                attempt.spacing_ms != null ? `限速等待 ${attempt.spacing_ms} 毫秒` : "",
                attempt.request_ms != null ? `请求 ${attempt.request_ms} 毫秒` : "",
                attempt.retry_wait_ms != null ? `计划等待 ${attempt.retry_wait_ms} 毫秒后重试` : "",
                attempt.http_status != null ? `HTTP ${attempt.http_status}` : "",
                attempt.failure_phase && attempt.failure_phase !== "request_sent" ? phaseLabels[attempt.failure_phase] || attempt.failure_phase : "",
                retry,
                attempts.length > 1 && attempt.is_final_result ? "最终结果" : "",
              ].filter(Boolean).join(" · ");
              return (
                <li key={`${attempt.id}-${attempt.attempt_no}`}>
                  {isValidDisplayDate(attempt.attempted_at)
                    ? <time dateTime={attempt.attempted_at}>{timeOfDay.format(new Date(attempt.attempted_at))}</time>
                    : <span className={styles.secondary}>时间未记录</span>}
                  <div>
                    <div className={`${styles.eventMessage} ${styles[tone]}`}>
                      <Icon size={15} stroke={1.75} aria-hidden="true" />
                      <span>{attemptMessage(attempt)}</span>
                    </div>
                    {sourceDetails && <div className={styles.eventSource}>{sourceDetails}</div>}
                  </div>
                </li>
              );
            })}
          </ol>
        ) : <p className={styles.secondary}>暂无尝试记录</p>}
        {execution.error_message && <p className={`${styles.errorDetail} ${styles.failure}`}>{execution.error_message}</p>}
        <p className={styles.secondary}>
          {execution.episodes_found != null && execution.episodes_found !== execution.episodes_created && `发现 ${execution.episodes_found} 集 · `}
          新增 {execution.episodes_created} 集 · 匹配 {execution.episodes_matched} 集
          {execution.processing_time > 0 && ` · 耗时 ${execution.processing_time < 1000
            ? `${execution.processing_time} 毫秒`
            : formatDuration(execution.processing_time)}`}
        </p>
        {recordedFields.length > 0 && (
          <details className={styles.technical}>
            <summary>技术信息</summary>
            <dl className={styles.diagnostics}>
              {recordedFields.map(([label, value]) => (
                <div key={label}>
                  <dt>{label}</dt>
                  <dd>{label.endsWith("地址") && typeof value === "string" && /^https?:\/\//i.test(value)
                    ? <a href={value} target="_blank" rel="noopener noreferrer">{value}</a>
                    : value}</dd>
                </div>
              ))}
            </dl>
          </details>
        )}
      </div>
    </details>
  );
}

export default function JobExecutionDetails({ job }: { job: Job }) {
  const attemptsByPodcast = new Map<number, Attempt[]>();
  for (const attempt of job.feed_attempts ?? []) {
    if (attempt.podcast_id == null) continue;
    const existing = attemptsByPodcast.get(attempt.podcast_id);
    if (existing) existing.push(attempt);
    else attemptsByPodcast.set(attempt.podcast_id, [attempt]);
  }
  for (const attempts of attemptsByPodcast.values()) {
    attempts.sort((a, b) =>
      ((Date.parse(b.attempted_at) || 0) - (Date.parse(a.attempted_at) || 0)) ||
      b.attempt_no - a.attempt_no || b.id - a.id,
    );
  }

  const entries = (job.executions ?? []).map((execution) => {
    const attempts = execution.podcast_id == null ? [] : attemptsByPodcast.get(execution.podcast_id) ?? [];
    const outcome = classifyExecution(execution, attempts.find((attempt) => attempt.is_final_result));
    const syncFailed = execution.status === "failed" && (outcome === "success" || outcome === "alternative");
    return { execution, attempts, outcome, syncFailed };
  });
  entries.sort((a, b) => Number(b.syncFailed) - Number(a.syncFailed) || outcomes[a.outcome].order - outcomes[b.outcome].order);

  return (
    <div className={styles.details}>
      <LogMetrics job={job} entries={entries} />
      <section aria-labelledby={`job-${job.id}-podcast-logs`} className={styles.podcastLogs}>
        <h4 id={`job-${job.id}-podcast-logs`}>节目日志</h4>
        {entries.length > 0
          ? entries.map((entry) => (
            <PodcastLog key={entry.execution.id} {...entry} />
          ))
          : <p className={styles.secondary}>暂无节目执行记录</p>}
      </section>
    </div>
  );
}

function StageTimes({ job }: {job: Job}) {
  const attempts = job.feed_attempts ?? [];
  const maximum = (field:"connect_ms"|"first_byte_ms"|"queue_ms"|"spacing_ms"|"request_ms"|"retry_wait_ms") =>
    attempts.reduce<number | undefined>((longest, a) => {
      const ms = a[field];
      return ms == null ? longest : Math.max(longest ?? 0, ms);
    }, undefined);
  const stages: [string, number | undefined][] = [
    ["抓取批次", job.timing?.fetch],
    ["最长排队", maximum("queue_ms")],
    ["最长限速等待", maximum("spacing_ms")],
    ["最长连接",maximum("connect_ms")],
    ["最长响应等待",maximum("first_byte_ms")],
    ["最长请求", maximum("request_ms")],
    ["最长计划退避", maximum("retry_wait_ms")],
    ["最长解析入库",job.timing?.store],
    ["报告选集与生成",job.timing?.report],
    ["摘要",job.timing?.summary],
    ["邮件",job.timing?.mail],
  ];
  return <details className={styles.secondary}>
    <summary>阶段耗时</summary>
    <p>抓取批次含并行处理和等待，以下各项按实际记录展示，耗时不累加。</p>
    <dl className={styles.diagnostics}>
      {stages.map(([name, ms]) => <div key={name}><dt>{name}</dt><dd>{ms == null ? "未知" : ms.toLocaleString("zh-CN")+" 毫秒"}</dd></div>)}
    </dl>
  </details>;
}
