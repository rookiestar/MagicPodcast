"use client";
// 工作流执行历史面板（#698）：从 /workflows/[id] 页面抽取，供详情页与
// 列表抽屉共用。执行历史从新到旧，逐条可展开 JobExecutionDetails、打开报告、
// 仅重试失败来源；报告地址与展开地址由调用方决定（页模式为路由段/查询参数，
// 抽屉模式为列表查询参数），本组件不持有 URL 语义。
import ReportCoverage from "@/components/reports/ReportCoverage";
import { IconFileText, IconChevronDown, IconRefresh } from "@tabler/icons-react";
import dynamic from "next/dynamic";
import styles from "@/app/workflows/[id]/WorkflowDetail.module.css";
import JobExecutionDetails from "./JobExecutionDetails";
import { JobStatusBadge } from "@/components/ui/StatusBadge";

import { useCallback, useEffect, useId, useRef, useState } from "react";
import { workflowApi } from "@/lib/api/workflow";
import { toast } from "@/lib/toast";
import { useWorkflowJobs } from "@/hooks/useWorkflowSWR";
import { useJobExpansion } from "@/hooks/useJobExpansion";
import type { Job } from "@/types";

// 报告模态体积较大，沿用页面的动态导入策略。
const ReportModal = dynamic(
  () => import("./ReportModal"),
  { ssr: false }
);

function hasReadableReport(job: Job) {
  return job.status === "completed" || job.status === "partial" ||
    (job.status === "failed" && job.coverage != null && job.episodes_matched === 0);
}

function triggerLabel(trigger: Job["triggered_by"]) {
  switch (trigger) {
    case "cron": return "定时";
    case "cron-catchup": return "定时补跑";
    case "compensation": return "失败补偿";
    case "manual": return "手动";
    default: return "来源未知";
  }
}

function mailReceipt(job: Job) {
  switch (job.timing?.mail_status) {
    case "accepted":
      return { label: "邮件服务器已接收" };
    case "rejected":
      return { label: "邮件被拒收", className: styles.error };
    case "not_sent":
      return { label: "邮件未发出", className: styles.error };
    case "unconfirmed":
      return { label: "邮件待确认" };
    default:
      return job.timing?.mail != null ? { label: "邮件结果未记录" } : null;
  }
}

interface WorkflowJobsPanelProps {
  workflowId: number;
  /** 由地址定位的执行记录（详情页 ?job= / 报告地址；抽屉 ?job=）。 */
  requestedJobId: number | null;
  selectJob: (jobId: number | null) => void;
  /** 报告地址对应的 jobId；null 表示关闭。 */
  reportJobId: number | null;
  setReportJobId: (jobId: number | null) => void;
  /** 地址里的执行/报告编号非法（无法解析为正整数）。 */
  invalidJobAddress?: boolean;
  /** 执行历史页码（调用方以 URL 驱动），默认 1。 */
  page?: number;
  onPageChange?: (page: number) => void;
  /** 分页大小，默认 10。 */
  pageSize?: number;
}

export default function WorkflowJobsPanel({
  workflowId,
  requestedJobId,
  selectJob,
  reportJobId,
  setReportJobId,
  invalidJobAddress = false,
  page = 1,
  onPageChange,
  pageSize = 10,
}: WorkflowJobsPanelProps) {
  const reportButtonRef = useRef<HTMLButtonElement>(null);
  const openedFromRow = useRef<number | null>(null);
  useEffect(() => {
    if (openedFromRow.current !== reportJobId) openedFromRow.current = null;
  }, [reportJobId]);
  const [compensationErrorJobId, setCompensationErrorJobId] = useState<number | null>(null);
  const panelId = useId();
  const { selectedJobId, jobDetails, loadingJobId, fetchJobDetail, error: jobReadError, retryRead } = useJobExpansion(
    workflowId,
    requestedJobId,
    selectJob,
  );
  const selectedJobCandidate = requestedJobId ? jobDetails[requestedJobId] : undefined;
  const selectedJob = selectedJobCandidate?.workflow_id === workflowId ? selectedJobCandidate : undefined;

  const {
    jobs,
    pagination,
    isLoading: jobsLoading,
    isError: jobsError,
    mutate: mutateJobs,
  } = useWorkflowJobs(workflowId, page, pageSize, true);

  // 地址携带执行定位时不闪现上一条数据：仅展示属于当前工作流的记录（#698）。
  const visibleJobs = (selectedJob && !jobs.some((job) => job.id === selectedJob.id) ? [selectedJob, ...jobs] : jobs)
    .filter((job) => job.workflow_id === workflowId);
  const expandedJobDetails = selectedJobId == null ? undefined : jobDetails[selectedJobId];

  // 报告可读后邮件回执可能还在路上。中断后仍保留待确认，避免无限轮询。
  useEffect(() => {
    const needsRefresh = () => jobs.some((job) => {
      if (["pending", "running", "finalizing"].includes(job.status)) return true;
      return (
        job.timing?.mail_status === "unconfirmed" &&
        job.timing.mail == null &&
        job.end_time != null &&
        Math.abs(Date.now() - Date.parse(job.end_time)) < 60_000
      );
    });
    if (!needsRefresh()) return;
    const interval = setInterval(() => {
      if (needsRefresh()) mutateJobs();
      else clearInterval(interval);
    }, 3000);
    return () => clearInterval(interval);
  }, [jobs, mutateJobs]);

  // 格式化token数量
  const formatTokenCount = (tokens: number): string => {
    if (tokens === 0) return "0";
    if (tokens < 1000) return tokens.toString();
    if (tokens < 1000000) return `${(tokens / 1000).toFixed(1)}K`;
    return `${(tokens / 1000000).toFixed(1)}M`;
  };

  const handleCompensate = useCallback(async (job: Job) => {
    const expected = `RETRY FAILED FEEDS JOB ${job.id}`;
    const typed = window.prompt(
      `确认仅为 Job #${job.id} 中最终失败的 Feed 启动新的 10 分钟补偿批次？\n请输入：${expected}`,
    );
    if (typed !== expected) {
      return;
    }
    setCompensationErrorJobId(null);
    try {
      await workflowApi.compensateFailed(job.id, typed);
    } catch (err) {
      console.error(err);
      setCompensationErrorJobId(job.id);
      return;
    }
    toast.success("已启动「仅重试失败 Feed」补偿批次。");
    void mutateJobs();
  }, [mutateJobs]);

  return (
    <div>
      <h2 className="sr-only">执行历史</h2>
      {(jobReadError || invalidJobAddress) && <div role="alert">{invalidJobAddress ? "执行地址无效。" : jobReadError}{!invalidJobAddress && <button onClick={retryRead}>重试读取执行</button>}</div>}
      {requestedJobId && loadingJobId === requestedJobId && !visibleJobs.some((job) => job.id === requestedJobId) && <p role="status">正在定位执行记录…</p>}
      {jobsError && visibleJobs.length > 0 && <p role="alert">更新失败，保留上次记录。<button className="editorial-quiet-action" onClick={() => mutateJobs()}>重试读取历史</button></p>}
      {jobsLoading && visibleJobs.length === 0 ? (
        <div className="text-center py-8 text-slate-500 dark:text-slate-400">
          正在加载执行历史...
        </div>
      ) : jobsError && visibleJobs.length === 0 ? (
        <div
          className="text-center py-8"
          data-testid="jobs-load-error"
        >
          <p className="text-red-600 dark:text-red-400 mb-3">
            执行历史加载失败，请重试
          </p>
          <button
            type="button"
            onClick={() => mutateJobs()}
            className="editorial-btn editorial-btn--ghost"
          >
            重试
          </button>
        </div>
      ) : visibleJobs.length === 0 ? (
        <div className="text-center py-8 text-slate-500 dark:text-slate-400">
          暂无执行记录
        </div>
      ) : (
        <div className={styles.jobs}>
          {visibleJobs.map((job) => {
            const receipt = mailReceipt(job);
            const receiptId = receipt ? `${panelId}-mail-${job.id}` : undefined;
            return <div
              key={job.id}
              ref={node => {
                if (node && requestedJobId === job.id && !node.dataset.located) {
                  node.dataset.located = "true";
                  // A tapped report button is already visible. Aligning the whole
                  // row would move the drawer behind the modal on small screens.
                  if (openedFromRow.current !== job.id) {
                    node.scrollIntoView?.({ block: "nearest" });
                  }
                } else if (node && requestedJobId !== job.id) delete node.dataset.located;
              }}
              className={styles.job}
            >
              <div className={styles.jobRow}>
                <button
                  type="button"
                  onClick={() => fetchJobDetail(job.id)}
                  aria-expanded={selectedJobId === job.id}
                  aria-controls={selectedJobId === job.id ? `job-details-${job.id}` : undefined}
                  aria-label="查看执行记录详情"
                  aria-describedby={receiptId}
                  className={styles.summary}
                >
                  <span className={styles.metadata}>
                    <time dateTime={job.created_at}>{new Date(job.created_at).toLocaleString("zh-CN")}</time>
                    <JobStatusBadge status={job.status} />
                    <ReportCoverage value={job.coverage} compact />
                    {receipt && <span id={receiptId} data-mail-status className={receipt.className}>{receipt.label}</span>}
                    <span>{triggerLabel(job.triggered_by)}</span>
                    {job.duration != null && <span>耗时 {Math.floor(job.duration / 1000)}秒</span>}
                    {/* The compact job API carries models.LLMErrorDisabled in llm_error. */}
                    {job.llm_error?.trim() === "AI未启用" ? (
                      <span>AI 未启用</span>
                    ) : job.llm_error ? (
                      <span className={styles.error}>AI摘要失败</span>
                    ) : job.llm_tokens_used && job.llm_model_used ? (
                      <span className={styles.ai}>AI: {formatTokenCount(job.llm_tokens_used)} ({job.llm_model_used})</span>
                    ) : null}
                  </span>
                  <span className={styles.metrics}>
                    <span>处理节目 <strong>{job.podcasts_processed}</strong></span>
                    <span>发现单集 <strong>{job.episodes_found}</strong></span>
                    <span>创建单集 <strong>{job.episodes_created}</strong></span>
                    <span>匹配数 <strong>{job.episodes_matched || 0}</strong></span>
                    <span className={job.error_count > 0 ? styles.error : undefined}>错误数 <strong>{job.error_count}</strong></span>
                  </span>
                </button>
                <div className={styles.actions}>
                  <button
                    type="button"
                    ref={reportJobId === job.id ? reportButtonRef : undefined}
                    onClick={() => {
                      openedFromRow.current = job.id;
                      setReportJobId(job.id);
                    }}
                    title={hasReadableReport(job) ? "查看报告" : "暂无可查看的报告"}
                    disabled={!hasReadableReport(job)}
                    className="editorial-quiet-action"
                  >
                    <IconFileText size={16} aria-hidden="true" />
                    <span className={styles.actionLabel}>{hasReadableReport(job) ? "报告" : job.status === "running" || job.status === "finalizing" ? "生成中" : job.status === "pending" ? "等待执行" : job.status === "unknown" ? "状态待确认" : "无报告"}</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => fetchJobDetail(job.id)}
                    aria-expanded={selectedJobId === job.id}
                    aria-controls={selectedJobId === job.id ? `job-details-${job.id}` : undefined}
                    className="editorial-quiet-action"
                    title={selectedJobId === job.id ? "收起执行详情" : "展开执行详情"}
                  >
                    <IconChevronDown size={16} aria-hidden="true" className={selectedJobId === job.id ? styles.expanded : undefined} />
                    <span className={styles.actionLabel}>{selectedJobId === job.id ? "收起" : "展开"}</span>
                  </button>
                </div>
                {(job.can_compensate || job.status === "partial") && !job.compensated_by_job_id && (
                  <button
                    type="button"
                    aria-describedby={compensationErrorJobId === job.id ? `compensation-error-${job.id}` : undefined}
                    onClick={(e) => {
                      e.stopPropagation();
                      void handleCompensate(job);
                    }}
                    className={`editorial-quiet-action ${styles.compensate}`}
                  >
                    <IconRefresh size={16} aria-hidden="true" />仅重试失败 Feed
                  </button>
                )}
                {compensationErrorJobId === job.id && (
                  <p id={`compensation-error-${job.id}`} role="alert" className={`${styles.compensate} ${styles.error}`}>
                    补偿请求失败，请重试。
                  </p>
                )}
              </div>

              {/* 展开的详细执行记录 */}
              {selectedJobId === job.id && (
                <div id={`job-details-${job.id}`} className={styles.details}>
                  {loadingJobId === job.id ? (
                    <div className="p-4 text-center text-sm text-slate-500 dark:text-slate-400">
                      加载中...
                    </div>
                  ) : expandedJobDetails?.id === job.id ? (
                    <JobExecutionDetails job={expandedJobDetails} />
                  ) : (
                    <div className="p-4 text-center text-sm text-slate-500 dark:text-slate-400">
                      点击获取详细记录
                    </div>
                  )}
                </div>
              )}
            </div>;
          })}
        </div>
      )}

      {/* 分页 */}
      {pagination && pagination.total_pages > 1 && (
        <div className={styles.pagination}>
          <div className="text-sm text-slate-600 dark:text-slate-400">
            第 {(jobsError || jobsLoading) ? pagination.page ?? page : page} / {pagination.total_pages} 页
          </div>
          <div className="flex items-center gap-2">
            <button
              onClick={() => onPageChange?.(Math.max(1, page - 1))}
              disabled={page === 1}
              className="editorial-quiet-action"
            >
              上一页
            </button>
            <button
              onClick={() => onPageChange?.(Math.min(pagination.total_pages, page + 1))}
              disabled={page === pagination.total_pages}
              className="editorial-quiet-action"
            >
              下一页
            </button>
          </div>
        </div>
      )}

      {/* 报告模态：状态不满足时以状态条说明，满足时复用既有 ReportModal */}
      {reportJobId !== null && selectedJob && !hasReadableReport(selectedJob) && <div role="status">该执行尚无可读报告。<JobStatusBadge status={selectedJob.status} /><button onClick={retryRead}>刷新执行状态</button><button onClick={() => setReportJobId(null)}>返回执行历史</button></div>}
      {reportJobId !== null && selectedJob?.workflow_id === workflowId && hasReadableReport(selectedJob) && !jobReadError && (
        <ReportModal
          isOpen={reportJobId !== null}
          onClose={() => setReportJobId(null)}
          jobId={reportJobId}
          jobStatus={selectedJob.status}
          returnFocusRef={reportButtonRef}
        />
      )}
    </div>
  );
}
