"use client";
import { IconCalendarEvent, IconCalendarWeek, IconCalendarTime } from "@tabler/icons-react";
import EditorialTitle from "@/components/layout/EditorialTitle";
import { formatWorkflowSchedule } from "@/components/workflows/workflowFormConstants";

import { useEffect, useState, useRef, useMemo } from "react";
import { closeTo, navigate, positiveID, singleParam, updateQuery, useLocationHref } from "@/lib/navigation";
import dynamic from "next/dynamic";
import { workflowApi } from "@/lib/api";
import { showSuccess } from "@/lib/api/errorHandler";
import { requestTypedConfirmation } from "@/lib/confirmation";
import { useWorkflows } from "@/hooks/useWorkflowSWR";
import type { Workflow, WorkflowSortByType } from "@/types";
import WorkflowActionMenu from "@/components/workflows/WorkflowActionMenu";
import WorkflowRecentRuns from "@/components/workflows/WorkflowRecentRuns";
import WorkflowDetailDrawer from "@/components/workflows/WorkflowDetailDrawer";
import EditorialSortControls from "@/components/layout/EditorialSortControls";
import ManagementShell from "@/components/layout/ManagementShell";
import { useEditorialLoadingHint } from "@/hooks/useEditorialLoadingStage";
import WorkflowListSkeleton from "./WorkflowListSkeleton";
import PrefetchLink from "@/components/common/PrefetchLink";
import { formatDateTime } from "@/lib/timeUtils";
import { IconLoader2, IconPlayerPlay } from "@tabler/icons-react";

// 动态导入 WorkflowFormModal，减少首屏 bundle 大小
const WorkflowFormModal = dynamic(
  () => import("@/components/workflows/WorkflowFormModal"),
  { ssr: false }
);

// 每日巡检面板（#756 §04）：仅在存在未处理异常或巡检失败记录时渲染。
const WorkflowPatrolPanel = dynamic(
  () => import("@/components/workflows/WorkflowPatrolPanel"),
  { ssr: false }
);

export default function WorkflowsPage() {
  const href = useLocationHref();
  const query = useMemo(()=>new URL(href || "/", "http://navigation.local").searchParams,[href]);
  const dialog = singleParam(query,"dialog");
  const routeEditingId = dialog === "edit" ? positiveID(/^\/workflows\/([^/?#]+)/.exec(href)?.[1]) : null;
  const showCreateModal = dialog === "create" || dialog === "edit";
  const modalReturn = useRef("/workflows");
  const setShowCreateModal = (open:boolean) => {
    if (open) { modalReturn.current=window.location.pathname+window.location.search; updateQuery({dialog:"create"}); }
    else {
      if(dialog === "create"){const parent=new URLSearchParams(window.location.search);parent.delete("dialog");closeTo(`/workflows${parent.size?`?${parent}`:""}`);}
      else closeTo(modalReturn.current);
    }
  };
  const [editError,setEditError]=useState("");
  const [editRetry,setEditRetry]=useState(0);
  useEffect(()=>{
    const patch:Record<string,string|null>={};
    if(query.has("sort_by")&&!["updated","execution"].includes(singleParam(query,"sort_by")??""))patch.sort_by=null;
    if(query.has("dialog")&&!["create","edit","detail"].includes(singleParam(query,"dialog")??""))patch.dialog=null;
    if(query.has("page")&&!positiveID(singleParam(query,"page")))patch.page=null;
    if(Object.keys(patch).length)updateQuery(patch,true);
  },[query]);

  // ===== 详情抽屉（#698）：dialog=detail&workflow=<id>[&job=][&report=] =====
  const detailRequested = dialog === "detail";
  const rawDetailId = singleParam(query,"workflow");
  const rawDetailJob = singleParam(query,"job");
  const rawDetailReport = singleParam(query,"report");
  const detailWorkflowId = detailRequested ? positiveID(rawDetailId) : null;
  const detailJobId = detailRequested ? positiveID(rawDetailJob) : null;
  const detailReportId = detailRequested ? positiveID(rawDetailReport) : null;
  const detailAddressInvalid = detailRequested && (
    Boolean(rawDetailId && !positiveID(rawDetailId)) ||
    Boolean(rawDetailJob && !detailJobId) ||
    Boolean(rawDetailReport && !detailReportId)
  );
  // 抽屉打开时锁定页面滚动，关闭时恢复（与表单模态一致）。
  useEffect(() => {
    if (!detailRequested) return;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => { document.body.style.overflow = previousOverflow; };
  }, [detailRequested]);

  // 地址校验：dialog=detail 必须带有效 workflow；job/report 仅在抽屉内有效。
  useEffect(() => {
    if (!detailRequested) return;
    const patch:Record<string,string|null>={};
    if (!positiveID(rawDetailId)) patch.dialog = null;
    if (rawDetailId && !positiveID(rawDetailId)) patch.workflow = null;
    if (!detailRequested || !positiveID(rawDetailId)) { if (query.has("job")) patch.job = null; if (query.has("report")) patch.report = null; }
    else {
      if (rawDetailJob && !detailJobId) patch.job = null;
      if (rawDetailReport && !detailReportId) patch.report = null;
    }
    if (Object.keys(patch).length) updateQuery(patch,true);
  }, [detailRequested, rawDetailId, rawDetailJob, rawDetailReport, detailJobId, detailReportId, query]);

  // 关闭抽屉：回到原行——去地址参数并后退/替换导航；随后恢复触发元素焦点。
  const drawerReturn = useRef("/workflows");
  const closeDetailDrawer = () => {
    drawerReturn.current = buildParentHref(["dialog","workflow","job","report"]);
    closeTo(drawerReturn.current);
  };
  const closeDetailReport = () => {
    drawerReturn.current = buildParentHref(["report"]);
    closeTo(drawerReturn.current);
  };
  const selectDetailJob = (jobId: number | null) => {
    updateQuery({ job: jobId ? String(jobId) : null });
  };

  // 焦点来源：打开抽屉前给触发元素打标记，关闭后按标记恢复焦点（跨导航重建也能命中）。
  const focusOriginSeq = useRef(0);
  const focusOriginValue = useRef<number | null>(null);
  useEffect(() => {
    if (detailRequested) return;
    if (focusOriginValue.current === null) return;
    const origin = document.querySelector(`[data-focus-origin="${focusOriginValue.current}"]`);
    (origin as HTMLElement | null)?.focus();
    focusOriginValue.current = null;
  }, [detailRequested]);

  const openDetailDrawer = (id: number, event?: React.MouseEvent, jobId?: number) => {
    const opener = event?.currentTarget as HTMLElement | null;
    if (opener) {
      const seq = ++focusOriginSeq.current;
      opener.setAttribute("data-focus-origin", String(seq));
      focusOriginValue.current = seq;
    }
    updateQuery({ dialog: "detail", workflow: String(id), job: jobId ? String(jobId) : null, report: null });
  };

  const [editingWorkflow, setEditingWorkflow] = useState<Workflow | null>(null);
  const [triggeringId, setTriggeringId] = useState<number | null>(null);
  const listPage = positiveID(singleParam(query,"page")) ?? 1;
  const sortBy: WorkflowSortByType = singleParam(query,"sort_by") === "execution" ? "execution" : "updated";

  // 使用 SWR 获取工作流列表（summary 视图批量附带最近 7 次执行，#698）
  const { workflows, pagination, recentRunsError, isLoading, isError, mutate } = useWorkflows({
    sort_by: sortBy,
    view: "summary",
    page: listPage,
  });
  const listHintReady = useEditorialLoadingHint(isLoading && !isError);
  const error = isError ? "加载失败" : null;

  useEffect(() => {
    if (!routeEditingId) { setEditingWorkflow(null); setEditError(""); return; }
    let active=true;
    setEditError("");
    workflowApi.get(routeEditingId).then((workflow)=>{if(active)setEditingWorkflow(workflow);}).catch(()=>{if(active)setEditError("工作流读取失败，请重试。");});
    return ()=>{active=false;};
  },[routeEditingId,editRetry]);
  const handleSortChange = (newSortBy:WorkflowSortByType) => updateQuery({sort_by:newSortBy});

  const handleToggle = async (id: number, e?: React.MouseEvent) => {
    e?.preventDefault();
    try {
      await workflowApi.toggle(id);
      await mutate();
    } catch (err) {
      console.error("Failed to toggle workflow:", err);
    }
  };

  const handleTrigger = async (id: number, e: React.MouseEvent) => {
    e.preventDefault();
    e.stopPropagation();

    if (triggeringId === id) return;
    const workflow = workflows.find((item) => item.id === id);
    const confirmationText = requestTypedConfirmation({
      action: `立即执行工作流“${workflow?.name || id}”`,
      impact: "可能抓取网络内容、写入数据库并调用 LLM。",
      phrase: `RUN WORKFLOW ${id}`,
    });
    if (!confirmationText) return;

    try {
      setTriggeringId(id);
      await workflowApi.trigger(id, confirmationText);
      showSuccess("工作流已开始执行，请在执行历史中查看进度");
      await mutate();
    } catch (err) {
      console.error("Failed to trigger workflow:", err);
      // 错误已通过axios拦截器自动处理
    } finally {
      setTriggeringId(null);
    }
  };

  const handleEdit = async (id:number,e?:React.MouseEvent) => {
    e?.preventDefault();
    modalReturn.current=window.location.pathname+window.location.search;
    navigate(`/workflows/${id}?dialog=edit`);
  };

  // 返回是否已发起删除（取消确认或失败返回 false），抽屉据此决定是否关闭。
  const handleDelete = async (id: number): Promise<boolean> => {
    const workflow = workflows.find((item) => item.id === id);
    const confirmationText = requestTypedConfirmation({
      action: `删除工作流“${workflow?.name || id}”`,
      impact: "会删除该工作流及其执行入口，此操作不可恢复。",
      phrase: `DELETE WORKFLOW ${id}`,
    });
    if (!confirmationText) return false;

    try {
      await workflowApi.delete(id, confirmationText);
      await mutate();
      return true;
    } catch (err) {
      console.error("Failed to delete workflow:", err);
      return false;
    }
  };

  const getScopeTypeLabel = (workflow: Workflow) => {
    let label = "";
    switch (workflow.scope_type) {
      case "specific_podcasts":
        label = "指定节目";
        break;
      case "all_subscribed":
        label = "全部订阅";
        break;
      case "custom_sources":
        label = "自定义源";
        break;
      default:
        label = workflow.scope_type;
    }

    // 如果有统计信息且有节目数，添加节目数
    if (
      workflow.stats &&
      workflow.stats.podcast_count !== undefined &&
      workflow.stats.podcast_count > 0
    ) {
      label = `${label === "指定节目" ? "指定" : label} ${workflow.stats.podcast_count} 档`;
    }

    return label;
  };

  return (
    <ManagementShell
      current="/workflows"
      title="工作流"
      meta={(() => {
        if (isLoading && !error) {
          // #714：数量未知时在信息位约 1s 后补「正在读取…」，不虚构数量。
          return listHintReady ? (
            <span className="workflow-meta-hint" role="status">
              正在读取…
            </span>
          ) : (
            "\u00A0"
          );
        }
        return pagination ? `${pagination.total} 个` : workflows.length > 0 ? `${workflows.length} 个工作流` : undefined;
      })()}
      className="workflow-page wf-editorial"
      actions={
        <>
          <EditorialSortControls<WorkflowSortByType>
            sortBy={sortBy}
            options={[
              { label: "最近更新", value: "updated" },
              { label: "下次执行", value: "execution" },
            ]}
            onSortChange={handleSortChange}
          />
          <button
            onClick={() => setShowCreateModal(true)}
            className="editorial-btn editorial-btn--primary"
          >
            + 创建工作流
          </button>
        </>
      }
    >
      <div className="workflow-content py-0">
        <WorkflowPatrolPanel />
        {/* Error State */}
        {error && (
          <div className="editorial-state is-error">
            <h3>加载失败</h3>
            <p>{error}</p>
            <button onClick={() => mutate()} className="editorial-btn editorial-btn--danger">
              重试
            </button>
          </div>
        )}

        {/* Loading State：客户端读取（或读取失败前的等待）期间沿用
            分组卡与真实列表列的版式；数量、分组名、执行状态等未知内容
            以短线示意，不预填。 */}
        {!error && isLoading && workflows.length === 0 && <WorkflowListSkeleton />}

        {/* Empty State - 只在非加载状态且无数据时显示 */}
        {!error && !isLoading && workflows.length === 0 && (
          <div className="editorial-state">
            <h3>暂无工作流</h3>
            <p>创建你的第一个工作流，自动抓取、筛选并整理感兴趣的播客单集。</p>
            <button
              onClick={() => setShowCreateModal(true)}
              className="editorial-btn editorial-btn--primary"
            >
              创建工作流
            </button>
          </div>
        )}

        {!error && !isLoading && workflows.length > 0 && (
          <div className="workflow-rhythm-list">
            {(["每日", "每周", "其他"] as const).map((group) => {
              const members = workflows.filter((workflow) => {
                const schedule = formatWorkflowSchedule(workflow.schedule);
                return (schedule.startsWith("每天 ") ? "每日" : schedule.startsWith("每周") ? "每周" : "其他") === group;
              });
              if (!members.length) return null;
              const Calendar = group === "每日" ? IconCalendarEvent : group === "每周" ? IconCalendarWeek : IconCalendarTime;
              return (
                <section className="workflow-rhythm-group" key={group} aria-label={`${group}工作流`}>
                  <div className="rhythm-header">
                    <EditorialTitle as="h2"><Calendar size={18} aria-hidden="true" />{group}<span>{members.length}</span></EditorialTitle>
                    <span>节目范围</span><span>最近 7 次执行</span><span>下次执行</span><span>操作</span>
                  </div>
                  <ul>
                    {members.map((workflow) => (
                      <li key={workflow.id} className="workflow-rhythm-row" data-workflow-row={workflow.id}>
                        <PrefetchLink
                          href={`/workflows/${workflow.id}${sortBy === "updated" ? "" : `?sort_by=${sortBy}`}`}
                          prefetchId={workflow.id}
                          prefetchType="workflow"
                          className="workflow-rhythm-name"
                          onClick={(e) => { e.preventDefault(); openDetailDrawer(workflow.id, e); }}
                        >
                          <EditorialTitle as="h3">{workflow.name}{!workflow.is_enabled && <small> · 已停用</small>}</EditorialTitle>
                          <p>{getScopeTypeLabel(workflow)}{workflow.description && ` · ${workflow.description}`}</p>
                        </PrefetchLink>
                        <WorkflowRecentRuns
                          workflow={workflow}
                          runsError={recentRunsError}
                          onRetry={() => mutate()}
                          onOpen={(e, job) => openDetailDrawer(workflow.id, e, job)}
                        />
                        <div className="workflow-rhythm-schedule">
                          <span>{formatWorkflowSchedule(workflow.schedule)}</span>
                          <small title={formatDateTime(workflow.stats?.next_execution)}>
                            {!workflow.is_enabled ? "已停用" : workflow.stats?.next_execution
                              ? formatDateTime(workflow.stats.next_execution).split(" ")[0]
                              : "时间待确认"}
                          </small>
                        </div>
                        <div className="workflow-rhythm-actions">
                          <button type="button" className="editorial-quiet-action editorial-quiet-action--icon" onClick={(e) => handleTrigger(workflow.id, e)} disabled={triggeringId === workflow.id} aria-label={`执行工作流：${workflow.name}`} title="执行工作流">
                            {triggeringId === workflow.id ? <IconLoader2 size={18} className="animate-spin" aria-hidden="true" /> : <IconPlayerPlay size={18} aria-hidden="true" />}
                          </button>
                          <WorkflowActionMenu workflow={workflow} onToggle={handleToggle} onEdit={handleEdit} onDelete={handleDelete} />
                        </div>
                      </li>
                    ))}
                  </ul>
                </section>
              );
            })}

            {/* 分页：总数与页码可核对（#698） */}
            {pagination && pagination.total_pages > 1 && (
              <nav className="workflow-list-pagination" aria-label="工作流分页">
                <span className="text-sm text-slate-600 dark:text-slate-400">共 {pagination.total} 个 · 第 {pagination.page} / {pagination.total_pages} 页</span>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    className="editorial-quiet-action"
                    onClick={() => updateQuery({ page: listPage - 1 > 1 ? String(listPage - 1) : null })}
                    disabled={listPage === 1}
                  >
                    上一页
                  </button>
                  <button
                    type="button"
                    className="editorial-quiet-action"
                    onClick={() => updateQuery({ page: String(listPage + 1) })}
                    disabled={listPage >= pagination.total_pages}
                  >
                    下一页
                  </button>
                </div>
              </nav>
            )}
          </div>
        )}
      </div>

      {/* 详情抽屉（#698）：列表内打开执行历史与报告，URL 同步可直达 */}
      <WorkflowDetailDrawer
        workflowId={detailWorkflowId}
        requestedJobId={detailReportId ?? detailJobId}
        selectJob={selectDetailJob}
        reportJobId={detailReportId}
        setReportJobId={(jobId) => {
          if (jobId === null) closeDetailReport();
          else updateQuery({ report: String(jobId) });
        }}
        invalidJobAddress={detailAddressInvalid}
        onClose={closeDetailDrawer}
        onEdit={(id) => handleEdit(id)}
        onToggle={(id) => handleToggle(id)}
        onDelete={async (id) => {
          const deleted = await handleDelete(id);
          if (deleted) closeDetailDrawer();
        }}
        onTrigger={(id, event) => handleTrigger(id, event)}
        triggeringId={triggeringId}
      />

      {/* Create/Edit Workflow Modal */}
      {dialog === "edit" && !routeEditingId && <p role="alert">编辑地址缺少有效的工作流编号。</p>}
      {showCreateModal && routeEditingId && editingWorkflow?.id !== routeEditingId && <div role={editError ? "alert" : "status"}>{editError || "正在读取工作流…"}{editError && <button onClick={()=>setEditRetry(value=>value+1)}>重试读取工作流</button>}<button onClick={()=>setShowCreateModal(false)}>返回列表</button></div>}
      <WorkflowFormModal
        key={routeEditingId ?? "create"}
        isOpen={showCreateModal && (dialog === "create" || (routeEditingId !== null && editingWorkflow?.id === routeEditingId))}
        workflow={routeEditingId ? editingWorkflow : null}
        onClose={() => {
          setShowCreateModal(false);
          setEditingWorkflow(null);
        }}
        onSuccess={async () => {
          await mutate();
          setShowCreateModal(false);
          setEditingWorkflow(null);
        }}
      />
    </ManagementShell>
  );
}

/** 生成去掉指定查询参数后的列表地址（用于 closeTo 的后退/替换目标）。 */
function buildParentHref(removeKeys: string[]) {
  const parent = new URLSearchParams(window.location.search);
  for (const key of removeKeys) parent.delete(key);
  return `/workflows${parent.size ? `?${parent}` : ""}`;
}
