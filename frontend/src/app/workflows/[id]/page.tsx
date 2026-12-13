"use client";
import { IconPlayerPlay, IconFileText, IconChevronDown, IconRefresh } from "@tabler/icons-react";
import styles from "./WorkflowDetail.module.css";
import EditorialTitle from "@/components/layout/EditorialTitle";
import WorkflowActionMenu from "@/components/workflows/WorkflowActionMenu";
import JobExecutionDetails from "@/components/workflows/JobExecutionDetails";
import { formatWorkflowSchedule } from "@/components/workflows/workflowFormConstants";

import { Suspense, useCallback, useEffect, useMemo, useState, useRef } from "react";
import { useParams, useSearchParams } from "next/navigation";
import { closeTo, navigate, positiveID, singleParam, updateQuery, useLocationHref } from "@/lib/navigation";
import Link from "next/link";
import dynamic from "next/dynamic";
import { podcastApi } from "@/lib/api";
import { workflowApi } from "@/lib/api/workflow";
import { schedulerApi } from "@/lib/api/scheduler";
import { toast } from "@/lib/toast";
import { useWorkflow, useWorkflowJobs } from "@/hooks/useWorkflowSWR";
import { useWorkflowActions } from "@/hooks/useWorkflowActions";
import { useJobExpansion } from "@/hooks/useJobExpansion";
import { getPodcastCoverSource } from "@/lib/imageProxy";
import { prefetchWorkflowJobsSummary } from "@/lib/prefetch";
import type { Podcast } from "@/types";
import PageLayout from "@/components/layout/PageLayout";
import LoadingLayout from "@/components/layout/LoadingLayout";
import PodcastCover from "@/components/podcasts/PodcastCover";
import { WorkflowDetailSkeleton } from "@/components/ui/Skeleton";
import { WorkflowStatusBadge, JobStatusBadge } from "@/components/ui/StatusBadge";

const TAB_VALUES = ["overview", "jobs", "config"] as const;
type TabType = (typeof TAB_VALUES)[number];

const WORKFLOW_TABS: ReadonlyArray<{ key: TabType; label: string }> = [
  { key: "overview", label: "概览" },
  { key: "jobs", label: "执行历史" },
  { key: "config", label: "配置" },
];

function parseTab(value: string | null | undefined): TabType {
  if (value === "jobs" || value === "config" || value === "overview") {
    return value;
  }
  return "overview";
}

// 动态导入大型模态框组件，减少首屏 bundle 大小
const WorkflowFormModal = dynamic(
  () => import("@/components/workflows/WorkflowFormModal"),
  { ssr: false }
);

const ReportModal = dynamic(
  () => import("@/components/workflows/ReportModal"),
  { ssr: false }
);

const OVERVIEW_SCOPE_PODCAST_LIMIT = 4;

// 内部组件：使用 useSearchParams
function WorkflowDetailContent() {
  const params = useParams();
  const searchParams = useSearchParams();
  const id = positiveID(String(params.id)) ?? 0;
  const href = useLocationHref();
  const query = useMemo(()=>new URL(href || "/", "http://navigation.local").searchParams,[href]);
  const reportSegment = /^\/workflows\/[^/]+\/reports\/([^/?#]+)/.exec(href)?.[1];
  const reportModalJobId = positiveID(reportSegment);
  const reportReturn = useRef(`/workflows/${id}?tab=jobs`);
  const setReportModalJobId = (jobId: number | null) => {
    if (jobId === null) { closeTo(reportReturn.current); return; }
    reportReturn.current = window.location.pathname + window.location.search;
    navigate(`/workflows/${id}/reports/${jobId}`);
  };

  // 使用 SWR 获取工作流数据
  const { workflow, isLoading: workflowLoading, isError: workflowError, mutate: mutateWorkflow } = useWorkflow(id);

  const activeTab = reportSegment || query.has("job") || query.has("page") ? "jobs" : parseTab(singleParam(query,"tab"));
  useEffect(()=>{
    const patch:Record<string,string|null>={};
    if(query.has("tab") && !["overview","jobs","config"].includes(singleParam(query,"tab")??""))patch.tab=null;
    if(query.has("page")&&!positiveID(singleParam(query,"page")))patch.page=null;
    if(query.has("dialog")&&singleParam(query,"dialog")!=="edit")patch.dialog=null;
    if(Object.keys(patch).length)updateQuery(patch,true);
  },[query]);
  const setActiveTab = useCallback((tab: TabType) => {
    updateQuery({ tab, ...(tab !== "jobs" ? { page:null,job:null } : {}) });
  }, []);

  // 键盘导航：在 tab 之间用方向键/Home/End 移动焦点（roving tabindex）。
  const onTabKeyDown = useCallback(
    (e: React.KeyboardEvent<HTMLButtonElement>, idx: number) => {
      const last = WORKFLOW_TABS.length - 1;
      let next = idx;
      if (e.key === "ArrowRight" || e.key === "ArrowDown") next = idx >= last ? 0 : idx + 1;
      else if (e.key === "ArrowLeft" || e.key === "ArrowUp") next = idx <= 0 ? last : idx - 1;
      else if (e.key === "Home") next = 0;
      else if (e.key === "End") next = last;
      else return;
      e.preventDefault();
      const key = WORKFLOW_TABS[next].key;
      setActiveTab(key);
      document.getElementById(`workflow-tab-${key}`)?.focus();
    },
    [setActiveTab],
  );

  // 意图预取：悬停/聚焦/触摸时只拉第一页摘要
  const intentPrefetchJobs = useCallback(() => {
    if (!Number.isFinite(id) || id <= 0) return;
    void prefetchWorkflowJobsSummary(id);
  }, [id]);

  // Job分页状态
  const jobsPage = positiveID(singleParam(query,"page")) ?? 1;
  const setJobsPage = (page: number) => updateQuery({tab:"jobs",page:page === 1 ? null : String(page),job:null});

  // 执行历史只在进入对应标签时加载，避免详情首屏被历史数据拖慢
  const {
    jobs,
    pagination,
    isLoading: jobsLoading,
    isError: jobsError,
    mutate: mutateJobs,
  } = useWorkflowJobs(id, jobsPage, 10, activeTab === "jobs");
  const [compensationErrorJobId, setCompensationErrorJobId] = useState<number | null>(null);

  const [overviewPodcasts, setOverviewPodcasts] = useState<Podcast[]>([]);
  const [configPodcasts, setConfigPodcasts] = useState<Podcast[]>([]);
  const [isLoadingOverviewPodcasts, setIsLoadingOverviewPodcasts] =
    useState(false);
  const [isLoadingConfigPodcasts, setIsLoadingConfigPodcasts] =
    useState(false);

  // 构建返回列表页的链接（保留sort_by参数）
  const sortBy = searchParams.get("sort_by");
  const backLink = sortBy ? `/workflows?sort_by=${sortBy}` : "/workflows";

  const showEditModal = singleParam(query,"dialog") === "edit";
  const setShowEditModal = (open: boolean) => {
    if (open) return updateQuery({ dialog: "edit" });
    const parent = new URL(window.location.href);
    parent.searchParams.delete("dialog");
    return closeTo(parent.pathname + parent.search + parent.hash);
  };

  // 使用自定义 Hooks
  const { handleToggle, handleTrigger, handleDelete } = useWorkflowActions({
    workflowId: id,
    workflow,
    onSuccess: () => mutateWorkflow(),
  });

  const requestedJobId = id ? reportModalJobId ?? positiveID(singleParam(query,"job")) : null;
  const selectJob = useCallback((jobId: number | null) => { updateQuery({tab:"jobs",job:jobId ? String(jobId) : null}); }, []);
  const { selectedJobId, jobDetails, loadingJobId, fetchJobDetail, error:jobReadError, retryRead } = useJobExpansion(id, requestedJobId, selectJob);
  const selectedJobCandidate = requestedJobId ? jobDetails[requestedJobId] : undefined;
  const selectedJob = selectedJobCandidate?.workflow_id === id ? selectedJobCandidate : undefined;
  const visibleJobs = selectedJob && !jobs.some((job)=>job.id===selectedJob.id) ? [selectedJob,...jobs] : jobs;
  const expandedJobDetails = selectedJobId == null ? undefined : jobDetails[selectedJobId];
  const invalidJobAddress = Boolean((reportSegment && !reportModalJobId) || (query.has("job") && !positiveID(singleParam(query,"job"))));

  // 移动端更多菜单状态
  const scopePodcastIds = useMemo(() => {
    if (workflow?.scope_type !== "specific_podcasts") {
      return [];
    }
    return workflow.scope_config?.podcast_ids ?? [];
  }, [workflow]);

  const overviewPodcastIds = useMemo(
    () => scopePodcastIds.slice(0, OVERVIEW_SCOPE_PODCAST_LIMIT),
    [scopePodcastIds],
  );

  const hiddenOverviewPodcastCount = Math.max(
    0,
    scopePodcastIds.length - overviewPodcastIds.length,
  );

  // 概览页只拉前几个节目；离开概览后取消，避免与执行历史关键路径竞争
  useEffect(() => {
    let cancelled = false;

    if (activeTab !== "overview") {
      return () => {
        cancelled = true;
      };
    }

    if (workflow?.scope_type !== "specific_podcasts" || overviewPodcastIds.length === 0) {
      setOverviewPodcasts([]);
      setIsLoadingOverviewPodcasts(false);
      return;
    }

    const abortController = new AbortController();
    setIsLoadingOverviewPodcasts(true);
    podcastApi
      .batchGet(overviewPodcastIds, { signal: abortController.signal })
      .then((podcasts) => {
        if (!cancelled) {
          setOverviewPodcasts(podcasts);
        }
      })
      .catch((err) => {
        if (abortController.signal.aborted) {
          return;
        }
        if (!cancelled) {
          console.error("Failed to fetch overview podcasts:", err);
          setOverviewPodcasts([]);
        }
      })
      .finally(() => {
        if (!cancelled) {
          setIsLoadingOverviewPodcasts(false);
        }
      });

    return () => {
      cancelled = true;
      abortController.abort();
    };
  }, [activeTab, overviewPodcastIds, workflow?.scope_type]);

  useEffect(() => {
    let cancelled = false;

    if (workflow?.scope_type !== "specific_podcasts" || scopePodcastIds.length === 0) {
      setConfigPodcasts([]);
      setIsLoadingConfigPodcasts(false);
      return;
    }

    if (activeTab !== "config") {
      return;
    }

    setIsLoadingConfigPodcasts(true);
    podcastApi
      .batchGet(scopePodcastIds)
      .then((podcasts) => {
        if (!cancelled) {
          setConfigPodcasts(podcasts);
        }
      })
      .catch((err) => {
        if (!cancelled) {
          console.error("Failed to fetch config podcasts:", err);
          setConfigPodcasts([]);
        }
      })
      .finally(() => {
        if (!cancelled) {
          setIsLoadingConfigPodcasts(false);
        }
      });

    return () => {
      cancelled = true;
    };
  }, [activeTab, scopePodcastIds, workflow?.scope_type]);

  // 活动任务（含报告生成阶段）保持轮询，直到进入真实终态。
  useEffect(() => {
    if (activeTab !== "jobs") {
      return;
    }

    const hasRunningJob = jobs.some((job) =>
      ["pending", "running", "finalizing"].includes(job.status),
    );

    if (!hasRunningJob) {
      return;
    }

    // 每3秒刷新一次Job列表
    const interval = setInterval(() => {
      mutateJobs();
    }, 3000);

    return () => clearInterval(interval);
  }, [activeTab, jobs, mutateJobs]);

  // Jobs 分页切换
  const handleJobsPageChange = (newPage: number) => {
    setJobsPage(newPage);
  };

  // 格式化token数量
  const formatTokenCount = (tokens: number): string => {
    if (tokens === 0) return "0";
    if (tokens < 1000) return tokens.toString();
    if (tokens < 1000000) return `${(tokens / 1000).toFixed(1)}K`;
    return `${(tokens / 1000000).toFixed(1)}M`;
  };

  // 初始加载中：渲染骨架屏，避免空白
  if (workflowLoading) {
    return (
      <PageLayout
        rootClassName="editorial-page-shell rhythm-page-shell"
        className="workflow-detail wf-editorial workflow-rhythm-detail"
        toolbar={{
          breadcrumbs: [{ label: "返回列表", href: backLink }],
          title: "加载中...",
          className: `editorial-page-toolbar ${styles.toolbar}`,
        }}
      >
        <WorkflowDetailSkeleton />
      </PageLayout>
    );
  }

  // 错误或不存在状态（加载完成后才判断）
  if (workflowError || !workflow) {
    return (
      <PageLayout
        rootClassName="editorial-page-shell rhythm-page-shell"
        className="workflow-detail wf-editorial workflow-rhythm-detail"
        toolbar={{
          breadcrumbs: [{ label: "返回列表", href: backLink }],
          title: "工作流详情",
          className: `editorial-page-toolbar ${styles.toolbar}`,
        }}
      >
        <div className="editorial-state is-error">
          <h3>加载失败</h3>
          <p>{workflowError ? "加载失败" : "工作流不存在"}</p>
          <Link href={backLink} className="editorial-btn editorial-btn--ghost editorial-back-link">
            ← 返回列表
          </Link>
        </div>
      </PageLayout>
    );
  }

  const configPodcastRows = activeTab === "config" && !isLoadingConfigPodcasts
    ? configPodcasts.map((podcast, index) => (
        <li key={podcast.id}>
          <Link href={`/podcasts/${podcast.id}`} prefetch={false}>
            <div className={styles.configPodcastCover} aria-hidden="true">
              <PodcastCover
                coverUrl={getPodcastCoverSource(podcast)}
                title={podcast.title}
                index={index}
                priority="low"
                sizes="32px"
              />
            </div>
            <span>{podcast.title}</span>
          </Link>
        </li>
      ))
    : [];

  return (
    <PageLayout
      rootClassName="editorial-page-shell rhythm-page-shell"
      className="workflow-detail wf-editorial workflow-rhythm-detail"
      toolbar={{
        breadcrumbs: [{ label: "返回列表", href: backLink }],
        title: (
          <div className="flex items-center gap-3">
            <span>{workflow.name}</span>
            <WorkflowStatusBadge isEnabled={workflow.is_enabled} />
          </div>
        ),
        description: workflow.description || undefined,
        rightContent: (
          <div className="flex items-center gap-2">
            <button type="button" onClick={handleTrigger} className={`editorial-btn editorial-btn--primary ${styles.runButton}`} title="执行工作流"><IconPlayerPlay size={16} aria-hidden="true" /><span className={styles.actionLabel}>执行</span></button>
            <WorkflowActionMenu workflow={workflow} onToggle={() => handleToggle()} onEdit={() => setShowEditModal(true)} onDelete={() => handleDelete()} />
          </div>
        ),
        className: `editorial-page-toolbar ${styles.toolbar}`,
      }}
    >
      <div className={styles.content}>
        {/* Tabs */}
        <div className={styles.tabs} role="tablist" aria-label="工作流详情视图">
          {WORKFLOW_TABS.map((tab, idx) => {
            const selected = activeTab === tab.key;
            return (
              <button
                key={tab.key}
                id={`workflow-tab-${tab.key}`}
                role="tab"
                type="button"
                aria-selected={selected}
                aria-controls={`workflow-tabpanel-${tab.key}`}
                tabIndex={selected ? 0 : -1}
                onClick={() => setActiveTab(tab.key)}
                onKeyDown={(e) => onTabKeyDown(e, idx)}
                {...(tab.key === "jobs"
                  ? {
                      onMouseEnter: intentPrefetchJobs,
                      onFocus: intentPrefetchJobs,
                      onTouchStart: intentPrefetchJobs,
                    }
                  : {})}
                className={styles.tab}
              >
                {tab.label}
              </button>
            );
          })}
        </div>

        {/* Tab Content */}
        <div
          className="workflow-panel"
          role="tabpanel"
          id={`workflow-tabpanel-${activeTab}`}
          aria-labelledby={`workflow-tab-${activeTab}`}
          tabIndex={0}
        >
          {activeTab === "overview" && (
            <div>
              {workflow.last_job && (
                <div className="mt-6">
                  <h3 className="text-lg font-semibold text-slate-900 dark:text-slate-50 mb-3">
                    最近执行
                  </h3>
                  <div className="bg-slate-50 dark:bg-slate-900 rounded-lg p-4">
                    <div className="flex items-center justify-between mb-2">
                      <div className="flex items-center gap-3">
                        <JobStatusBadge status={workflow.last_job.status} />
                        <span className="text-sm text-slate-600 dark:text-slate-400">
                          {new Date(
                            workflow.last_job.created_at,
                          ).toLocaleString("zh-CN")}
                        </span>
                      </div>
                      {workflow.last_job.duration && (
                        <span className="text-sm text-slate-600 dark:text-slate-400">
                          耗时 {Math.floor(workflow.last_job.duration / 1000)}秒
                        </span>
                      )}
                    </div>
                    <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 sm:gap-4 text-sm">
                      <div>
                        <span className="text-slate-600 dark:text-slate-400">
                          处理节目:
                        </span>
                        <span className="ml-2 font-medium text-slate-900 dark:text-slate-50">
                          {workflow.last_job.podcasts_processed}
                        </span>
                      </div>
                      <div>
                        <span className="text-slate-600 dark:text-slate-400">
                          发现单集:
                        </span>
                        <span className="ml-2 font-medium text-slate-900 dark:text-slate-50">
                          {workflow.last_job.episodes_found}
                        </span>
                      </div>
                      <div>
                        <span className="text-slate-600 dark:text-slate-400">
                          创建单集:
                        </span>
                        <span className="ml-2 font-medium text-slate-900 dark:text-slate-50">
                          {workflow.last_job.episodes_created}
                        </span>
                      </div>
                      <div>
                        <span className="text-slate-600 dark:text-slate-400">
                          匹配单集:
                        </span>
                        <span className="ml-2 font-medium text-slate-900 dark:text-slate-50">
                          {workflow.last_job.episodes_matched}
                        </span>
                      </div>
                    </div>
                  </div>
                </div>
              )}
              {/* 配置详情 */}
              <div className="workflow-overview-sections space-y-6">

                {/* 调度配置 */}
                <div>
                  <h3 className="text-sm font-medium text-slate-700 dark:text-slate-300 mb-3 flex items-center gap-2">
                    <svg
                      className="w-4 h-4 text-green-600 dark:text-green-400"
                      fill="none"
                      stroke="currentColor"
                      viewBox="0 0 24 24"
                    >
                      <path
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        strokeWidth={2}
                        d="M12 8v4l3 3m6-3a9 9 0 11-18 0 9 9 0 0118 0z"
                      />
                    </svg>
                    调度与范围
                  </h3>
                  <div className="bg-slate-50 dark:bg-slate-900 rounded-lg p-5">
                    <div className="grid md:grid-cols-3 gap-6">
                      <div>
                        <p className="text-xs text-slate-600 dark:text-slate-400 mb-1">
                          定时规则
                        </p>
                        <code className="block px-3 py-2 bg-white dark:bg-slate-800 rounded-lg text-sm font-mono text-slate-900 dark:text-slate-50 border border-slate-200 dark:border-slate-700">
                          {formatWorkflowSchedule(workflow.schedule)}
                        </code>
                      </div>
                      <div>
                        <p className="text-xs text-slate-600 dark:text-slate-400 mb-1">
                          上次执行
                        </p>
                        {workflow.stats?.last_execution ? (
                          <p className="text-sm font-medium text-slate-900 dark:text-slate-50">
                            {new Date(
                              workflow.stats.last_execution,
                            ).toLocaleString("zh-CN")}
                          </p>
                        ) : (
                          <p className="text-sm text-slate-500 dark:text-slate-400">
                            暂无记录
                          </p>
                        )}
                      </div>
                      <div>
                        <p className="text-xs text-slate-600 dark:text-slate-400 mb-1">
                          下次执行
                        </p>
                        {workflow.stats?.next_execution ? (
                          <p className="text-sm font-semibold text-blue-600 dark:text-blue-400">
                            {new Date(
                              workflow.stats.next_execution,
                            ).toLocaleString("zh-CN")}
                          </p>
                        ) : (
                          <p className="text-sm text-slate-500 dark:text-slate-400">
                            {workflow.is_enabled
                              ? "等待调度..."
                              : "工作流已禁用"}
                          </p>
                        )}
                      </div>
                    </div>
                  </div>
                </div>

                {/* 抓取与筛选配置 */}
                <div>
                  <h3 className="text-sm font-medium text-slate-700 dark:text-slate-300 mb-3 flex items-center gap-2">
                    <svg
                      className="w-4 h-4 text-blue-600 dark:text-blue-400"
                      fill="none"
                      stroke="currentColor"
                      viewBox="0 0 24 24"
                    >
                      <path
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        strokeWidth={2}
                        d="M3.055 11H5a2 2 0 012 2v1a2 2 0 002 2 2 2 0 012 2v2.945M8 3.935V5.5A2.5 2.5 0 0010.5 8h.5a2 2 0 012 2 2 2 0 104 0 2 2 0 012-2h1.064M15 20.488V18a2 2 0 012-2h3.064M21 12a9 9 0 11-18 0 9 9 0 0118 0z"
                      />
                    </svg>
                    抓取与筛选
                  </h3>
                  <div className="bg-slate-50 dark:bg-slate-900 rounded-lg p-5">
                    {/* 抓取范围 */}
                    <div className="mb-6">
                      <div className="flex items-baseline gap-3 mb-4">
                        <span className="text-slate-600 dark:text-slate-400 text-sm">
                          抓取范围：
                        </span>
                        <span className="text-sm font-semibold text-slate-900 dark:text-slate-50">
                          {workflow.scope_type === "all_subscribed" &&
                            "全部订阅"}
                          {workflow.scope_type === "specific_podcasts" &&
                            `指定节目 (${workflow.scope_config?.podcast_ids?.length || 0}个)`}
                          {workflow.scope_type === "custom_sources" &&
                            "自定义源"}
                        </span>
                      </div>
                      {workflow.scope_type === "specific_podcasts" && (
                        <>
                          {overviewPodcasts.length > 0 ? (
                            <div className="flex flex-wrap gap-2 sm:gap-3">
                              {overviewPodcasts.map((podcast, index) => {
                                const effectiveCover = getPodcastCoverSource(podcast);
                                return (
                                  <Link
                                    key={podcast.id}
                                    href={`/podcasts/${podcast.id}`}
                                    prefetch={false}
                                    className="group flex items-center gap-2 p-1 sm:px-3 sm:py-2 bg-white dark:bg-slate-800 rounded-lg border border-slate-200 dark:border-slate-700 hover:border-blue-400 dark:hover:border-blue-500 hover:shadow-md transition-all"
                                    title={podcast.title}
                                  >
                                    <div className="w-8 h-8 rounded-lg overflow-hidden flex-shrink-0">
                                      <PodcastCover
                                        coverUrl={effectiveCover}
                                        title={podcast.title}
                                        index={index}
                                        priority="low"
                                        sizes="32px"
                                      />
                                    </div>
                                    <span className="hidden sm:block text-xs font-semibold text-slate-900 dark:text-slate-50 group-hover:text-blue-600 dark:group-hover:text-blue-400 transition-colors truncate max-w-[120px]">
                                      {podcast.title}
                                    </span>
                                  </Link>
                                );
                              })}
                              {hiddenOverviewPodcastCount > 0 && (
                                <button
                                  type="button"
                                  onClick={() => setActiveTab("config")}
                                  className="inline-flex items-center rounded-lg border border-dashed border-slate-300 bg-white px-3 py-2 text-xs font-semibold text-slate-600 hover:border-blue-400 hover:text-blue-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                                >
                                  +{hiddenOverviewPodcastCount} 个
                                </button>
                              )}
                            </div>
                          ) : isLoadingOverviewPodcasts ? (
                            <div className="text-sm text-slate-500 dark:text-slate-400">
                              正在加载播客列表...
                            </div>
                          ) : (
                            <div className="text-sm text-slate-500 dark:text-slate-400">
                              暂无可显示节目
                            </div>
                          )}
                        </>
                      )}
                    </div>

                    <button type="button" className="editorial-btn editorial-btn--ghost" onClick={() => setActiveTab("config")}>查看完整配置</button>
                  </div>
                </div>
              </div>

              {workflow.stats && (
                <div className="mt-6">
                  <h3 className="text-lg font-semibold text-slate-900 dark:text-slate-50 mb-3">
                    统计数据
                  </h3>
                  <div className="grid grid-cols-2 gap-4">
                    <div className="bg-slate-50 dark:bg-slate-900 rounded-lg p-4">
                      <p className="text-xl font-mono font-semibold text-slate-900 dark:text-slate-50">
                        {workflow.stats.total_jobs}
                      </p>
                      <p className="text-sm text-slate-600 dark:text-slate-400">
                        执行次数
                      </p>
                    </div>
                    <div className="bg-slate-50 dark:bg-slate-900 rounded-lg p-4">
                      <p className="text-xl font-mono font-semibold text-slate-900 dark:text-slate-50">
                        {workflow.stats.total_jobs > 0
                          ? workflow.stats.total_episodes.toFixed(1)
                          : "0.0"}
                      </p>
                      <p className="text-sm text-slate-600 dark:text-slate-400">
                        平均匹配（集/次）
                      </p>
                    </div>
                  </div>
                </div>
              )}


            </div>
          )}

          {(jobReadError || invalidJobAddress) && <div role="alert">{invalidJobAddress ? "执行地址无效。" : jobReadError}{!invalidJobAddress && <button onClick={retryRead}>重试读取执行</button>}</div>}
          {requestedJobId && loadingJobId === requestedJobId && !visibleJobs.some((job)=>job.id===requestedJobId) && <p role="status">正在定位执行记录…</p>}
          {activeTab === "jobs" && (
            <div>
              <h2 className="sr-only">执行历史</h2>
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
                  {visibleJobs.map((job) => (
                    <div
                      key={job.id}
                      className={styles.job}
                    >
                      <div className={styles.jobRow}>
                        <button
                          type="button"
                          onClick={() => fetchJobDetail(job.id)}
                          aria-expanded={selectedJobId === job.id}
                          aria-controls={selectedJobId === job.id ? `job-details-${job.id}` : undefined}
                          aria-label="查看执行记录详情"
                          className={styles.summary}
                        >
                          <span className={styles.metadata}>
                            <time dateTime={job.created_at}>{new Date(job.created_at).toLocaleString("zh-CN")}</time>
                            <JobStatusBadge status={job.status} />
                            <span>{job.triggered_by === "cron" ? "定时" : "手动"}</span>
                            {job.duration != null && <span>耗时 {Math.floor(job.duration / 1000)}秒</span>}
                            {job.llm_error ? (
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
                            onClick={() => setReportModalJobId(job.id)}
                            title={job.status === "completed" || job.status === "partial" ? "查看报告" : "暂无可查看的报告"}
                            disabled={job.status !== "completed" && job.status !== "partial"}
                            className="editorial-quiet-action"
                          >
                            <IconFileText size={16} aria-hidden="true" />
                            <span className={styles.actionLabel}>{job.status === "completed" || job.status === "partial" ? "报告" : job.status === "running" || job.status === "finalizing" ? "生成中" : job.status === "pending" ? "等待执行" : job.status === "unknown" ? "状态待确认" : "无报告"}</span>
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
                            onClick={async (e) => {
                              e.stopPropagation();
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
                              void mutateWorkflow();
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
                    </div>
                  ))}
                </div>
              )}

              {/* 分页 */}
              {pagination && pagination.total_pages > 1 && (
                <div className={styles.pagination}>
                  <div className="text-sm text-slate-600 dark:text-slate-400">
                    第 {jobsPage} / {pagination.total_pages} 页
                  </div>
                  <div className="flex items-center gap-2">
                    <button
                      onClick={() => handleJobsPageChange(jobsPage - 1)}
                      disabled={jobsPage === 1}
                      className="editorial-quiet-action"
                    >
                      上一页
                    </button>
                    <button
                      onClick={() => handleJobsPageChange(jobsPage + 1)}
                      disabled={jobsPage === pagination.total_pages}
                      className="editorial-quiet-action"
                    >
                      下一页
                    </button>
                  </div>
                </div>
              )}
            </div>
          )}

          {activeTab === "config" && (
            <div>
              <h2 className="sr-only">
                配置预览
              </h2>
              <div className="space-y-4">
                <section className="workflow-config-schedule">
                  <h3>定时规则</h3>
                  <p>{formatWorkflowSchedule(workflow.schedule)}</p>
                  {workflow.stats?.next_execution && (
                    <time dateTime={workflow.stats.next_execution}>
                      下次执行 · {new Date(workflow.stats.next_execution).toLocaleString("zh-CN")}
                    </time>
                  )}
                </section>
                <section className={styles.configScope}>
                  <h3>抓取范围</h3>
                  {workflow.scope_type === "specific_podcasts" && (
                    <>
                      <p>指定节目 <strong>{scopePodcastIds.length}</strong> 个</p>
                      {isLoadingConfigPodcasts && <p role="status">正在读取节目名称…</p>}
                      {!isLoadingConfigPodcasts && configPodcastRows.length === 0 && scopePodcastIds.length > 0 && (
                        <p>暂无可显示的节目名称，可展开查看原始配置。</p>
                      )}
                      {configPodcastRows.length > 0 && (
                        <ul className={styles.configPodcastList}>{configPodcastRows.slice(0, 3)}</ul>
                      )}
                      {configPodcastRows.length > 3 && (
                        <details className={styles.configDisclosure}>
                          <summary>
                            查看全部 {configPodcastRows.length} 个节目
                            <IconChevronDown size={16} aria-hidden="true" />
                          </summary>
                          <ul className={styles.configPodcastList}>{configPodcastRows.slice(3)}</ul>
                        </details>
                      )}
                    </>
                  )}
                  {workflow.scope_type === "all_subscribed" && <p>全部已关注节目</p>}
                  {workflow.scope_type === "custom_sources" && (
                    <p>自定义来源 <strong>{workflow.scope_config?.custom_urls?.length ?? 0}</strong> 个</p>
                  )}
                </section>
                <details className={styles.configDisclosure}>
                  <summary>
                    原始配置
                    <IconChevronDown size={16} aria-hidden="true" />
                  </summary>
                  <pre>{workflow.schedule}{"\n"}{JSON.stringify(workflow.scope_config, null, 2)}</pre>
                </details>
                <div>
                  <h3 className="text-sm font-medium text-slate-700 dark:text-slate-300 mb-2">
                    规则配置
                  </h3>
                  <div className="bg-slate-50 dark:bg-slate-900 rounded-lg p-4">
                    {workflow.rules_config?.time_range &&
                      workflow.rules_config.time_range > 0 && (
                        <div className="mb-2">
                          <span className="text-slate-600 dark:text-slate-400">
                            时间范围：
                          </span>
                          <span className="ml-2 font-medium text-slate-900 dark:text-slate-50">
                            最近 {workflow.rules_config.time_range} 天
                          </span>
                        </div>
                      )}
                    {workflow.rules_config?.min_duration &&
                      workflow.rules_config.min_duration > 0 && (
                        <div className="mb-2">
                          <span className="text-slate-600 dark:text-slate-400">
                            最小时长：
                          </span>
                          <span className="ml-2 font-medium text-slate-900 dark:text-slate-50">
                            {workflow.rules_config.min_duration / 60}{" "}
                            分钟
                          </span>
                        </div>
                      )}
                    {workflow.rules_config?.max_results &&
                      workflow.rules_config.max_results > 0 && (
                        <div className="mb-2">
                          <span className="text-slate-600 dark:text-slate-400">
                            最大结果数：
                          </span>
                          <span className="ml-2 font-medium text-slate-900 dark:text-slate-50">
                            {workflow.rules_config.max_results} 个
                          </span>
                        </div>
                      )}
                    {workflow.rules_config?.keywords && (
                      <div className="mb-2">
                        <span className="text-slate-600 dark:text-slate-400">
                          关键词：
                        </span>
                        <span className="ml-2 font-medium text-slate-900 dark:text-slate-50">
                          {workflow.rules_config.keywords}
                        </span>
                      </div>
                    )}
                    {workflow.rules_config?.exclude_words && (
                      <div>
                        <span className="text-slate-600 dark:text-slate-400">
                          排除词：
                        </span>
                        <span className="ml-2 font-medium text-slate-900 dark:text-slate-50">
                          {workflow.rules_config.exclude_words}
                        </span>
                      </div>
                    )}
                    {(!workflow.rules_config?.time_range ||
                      workflow.rules_config.time_range === 0) &&
                      !workflow.rules_config?.min_duration &&
                      !workflow.rules_config?.max_results &&
                      !workflow.rules_config?.keywords &&
                      !workflow.rules_config?.exclude_words && (
                        <p className="text-slate-500 dark:text-slate-400 text-sm">
                          无特殊规则
                        </p>
                      )}
                  </div>
                </div>
              </div>
            </div>
          )}
        </div>
      </div>

      {/* Edit Workflow Modal */}
      {workflow && (
        <WorkflowFormModal
          isOpen={showEditModal}
          onClose={() => setShowEditModal(false)}
          onSuccess={async () => {
            // 如果修改了schedule或is_enabled，需要重载调度器
            try {
              await schedulerApi.reload();
            } catch (err) {
              console.error("Failed to reload scheduler:", err);
            }
            mutateWorkflow();
            setShowEditModal(false);
          }}
          workflow={workflow}
        />
      )}

      {/* Report Modal */}
      {reportModalJobId !== null && selectedJob && !["completed","partial"].includes(selectedJob.status) && <div role="status">该执行尚无可读报告。<JobStatusBadge status={selectedJob.status} /><button onClick={retryRead}>刷新执行状态</button><button onClick={()=>setReportModalJobId(null)}>返回执行历史</button></div>}
      {reportModalJobId !== null && selectedJob?.workflow_id === id && ["completed","partial"].includes(selectedJob.status) && !jobReadError && (

        <ReportModal
          isOpen={reportModalJobId !== null}
          onClose={() => setReportModalJobId(null)}
          jobId={reportModalJobId}
          jobStatus={selectedJob.status}
        />
      )}
    </PageLayout>
  );
}

// 默认导出：用 Suspense 包裹以支持 useSearchParams
export default function WorkflowDetailPage() {
  return (
    <Suspense fallback={
      <LoadingLayout
        showBack
        tone="editorial"
        title="加载中..."
        rightContent={
          <div className="flex gap-2 animate-pulse">
            <div className="h-10 w-20 bg-slate-200 rounded-lg" />
            <div className="h-10 w-24 bg-slate-200 rounded-lg" />
          </div>
        }
      >
        <WorkflowDetailSkeleton />
      </LoadingLayout>
    }>
      <WorkflowDetailContent />
    </Suspense>
  );
}
