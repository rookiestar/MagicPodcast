"use client";
// 工作流详情抽屉（#698）：从列表页点名称或「最近执行」条进入，桌面为右侧
// 620px 抽屉，手机全屏单栏；默认定位执行历史。报告与展开地址落在列表 URL
// 上（?dialog=detail&workflow=<id>[&job=|&report=]），可刷新、可直达、后退逐层关闭。
import { containDialogTab } from "@/lib/dialogTab";
import EditorialTitle from "@/components/layout/EditorialTitle";
import WorkflowActionMenu from "./WorkflowActionMenu";
import WorkflowJobsPanel from "./WorkflowJobsPanel";
import { WorkflowStatusBadge } from "@/components/ui/StatusBadge";
import { formatWorkflowSchedule } from "./workflowFormConstants";
import { IconPlayerPlay, IconLoader2, IconX } from "@tabler/icons-react";

import { useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import { useSWRConfig } from "swr";
import { useWorkflow } from "@/hooks/useWorkflowSWR";
import type { WorkflowScopeType } from "@/types";

interface WorkflowDetailDrawerProps {
  /** 打开的抽屉对应的工作流编号；null 表示关闭。 */
  workflowId: number | null;
  /** 地址定位的执行记录编号（展开）。 */
  requestedJobId: number | null;
  selectJob: (jobId: number | null) => void;
  /** 地址定位的报告编号。 */
  reportJobId: number | null;
  setReportJobId: (jobId: number | null) => void;
  /** 地址里的执行/报告编号非法（由持有 URL 的调用方判定）。 */
  invalidJobAddress?: boolean;
  onClose: () => void;
  onEdit: (id: number) => void;
  onToggle: (id: number) => void;
  onDelete: (id: number) => void;
  onTrigger: (id: number, event: React.MouseEvent) => unknown;
  triggeringId: number | null;
}

const SCOPE_LABELS: Record<WorkflowScopeType, string> = {
  specific_podcasts: "指定节目",
  all_subscribed: "全部订阅",
  custom_sources: "自定义源",
};

export default function WorkflowDetailDrawer({
  workflowId,
  requestedJobId,
  selectJob,
  reportJobId,
  setReportJobId,
  invalidJobAddress = false,
  onClose,
  onEdit,
  onToggle,
  onDelete,
  onTrigger,
  triggeringId,
}: WorkflowDetailDrawerProps) {
  const { workflow, isLoading, isError, mutate } = useWorkflow(workflowId ?? null);
  const closeButtonRef = useRef<HTMLButtonElement>(null);
  // 抽屉内独立的执行历史页码：不占用底层列表的 ?page=，切换工作流时回到第一页。
  const [config, setConfig] = useState(false);
  const [jobsPage, setJobsPage] = useState(1);
  useEffect(() => { setJobsPage(1); setConfig(false); }, [workflowId]);

  const { mutate: mutateAnyKey } = useSWRConfig();
  // 「立即执行」成功后显式刷新该工作流的执行历史缓存：已挂载面板的
  // useWorkflowJobs 缓存不会自行失效，新启动的运行必须靠这次刷新进入
  // 列表，随后由面板的活动任务轮询接管直到终态（#698 评审 P2）。
  const refreshWorkflowJobs = useCallback(() => {
    if (workflowId === null) return;
    void mutateAnyKey(
      (key) => typeof key === "string" && key.startsWith(`/api/v1/workflows/${workflowId}/jobs?`),
      undefined,
      { revalidate: true },
    );
  }, [mutateAnyKey, workflowId]);

  const handleDrawerTrigger = useCallback(
    async (id: number, event: React.MouseEvent) => {
      await onTrigger(id, event);
      refreshWorkflowJobs();
    },
    [onTrigger, refreshWorkflowJobs],
  );

  // 打开时焦点进入抽屉，Escape 仅关最上层（报告模态自行拦截并阻止冒泡）。
  useEffect(() => {
    if (workflowId === null) return;
    closeButtonRef.current?.focus();
  }, [workflowId]);

  if (workflowId === null) return null;

  const scopeLabel = workflow
    ? SCOPE_LABELS[workflow.scope_type] ?? String(workflow.scope_type)
    : "";

  return (
    <div className="workflow-drawer-layer">
      <div className="workflow-drawer-backdrop" onClick={onClose} aria-hidden="true" />
      <div
        className="workflow-drawer"
        role="dialog"
        aria-modal="true"
        aria-label={workflow ? `${workflow.name}的执行详情` : "工作流执行详情"}
        onKeyDown={(event) => {
          containDialogTab(event);
          if (event.key === "Escape" && reportJobId === null) {
            event.preventDefault();
            event.stopPropagation();
            onClose();
          }
        }}
      >
        <header className="workflow-drawer-header">
          <div className="workflow-drawer-heading">
            <EditorialTitle as="h2">
              {workflow ? workflow.name : isLoading ? "正在读取工作流…" : "工作流详情"}
            </EditorialTitle>
            {workflow && <WorkflowStatusBadge isEnabled={workflow.is_enabled} size="sm" />}
          </div>
          <div className="workflow-drawer-tools">
            {workflow && (
              <WorkflowActionMenu
                workflow={workflow}
                onToggle={async (id) => { await onToggle(id); await mutate(); }}

                onDelete={(id) => onDelete(id)}
              />
            )}
            <button
              ref={closeButtonRef}
              type="button"
              className="editorial-quiet-action editorial-quiet-action--icon workflow-drawer-close"
              onClick={onClose}
              aria-label="关闭执行详情"
              title="关闭"
            >
              <IconX size={20} aria-hidden="true" />
            </button>
          </div>
        </header>

        {workflow && (
          <p className="workflow-drawer-meta">
            <span>{formatWorkflowSchedule(workflow.schedule)}</span>
            <span>{scopeLabel}</span>
            <span>{workflow.is_enabled && workflow.stats?.next_execution ? `下次执行 · ${new Date(workflow.stats.next_execution).toLocaleString("zh-CN")}` : workflow.is_enabled ? "下次执行时间待确认" : "已停用"}</span>
          </p>
        )}

        <div className="workflow-drawer-body">
          {isError && !workflow ? (
            <div className="editorial-state is-error">
              <h3>加载失败</h3>
              <p>工作流读取失败，请重试。</p>
              <button onClick={() => mutate()} className="editorial-btn editorial-btn--ghost">重试</button>
            </div>
          ) : isLoading && !workflow ? (
            <div role="status" className="workflow-drawer-loading">正在读取工作流…</div>
          ) : workflow ? (
            <>
            <div className="drawer-tabs">
              <button aria-pressed={!config} onClick={() => setConfig(false)}>执行历史</button>
              <button aria-pressed={config} onClick={() => setConfig(true)}>配置预览</button>
            </div>
            {config ? <div className="drawer-config">
              <p>{workflow.description}</p>
              <p>定时规则　{workflow.schedule}</p>
              <p>节目范围　{scopeLabel} {workflow.scope_config?.podcast_ids?.length}</p>
              <p>智能摘要　{workflow.rules_config?.llm_enabled ? "开启" : "关闭"}</p>
              <Link href={`/workflows/${workflow.id}?tab=config`}>查看完整配置</Link>
            </div> : <WorkflowJobsPanel
              workflowId={workflow.id}
              requestedJobId={requestedJobId}
              selectJob={selectJob}
              reportJobId={reportJobId}
              setReportJobId={setReportJobId}
              invalidJobAddress={invalidJobAddress}
              page={jobsPage}
              onPageChange={setJobsPage}
            />}
            </>
          ) : (
            <div className="editorial-state">
              <h3>工作流不存在</h3>
              <p>该工作流可能已被删除。</p>
              <button onClick={onClose} className="editorial-btn editorial-btn--ghost">关闭</button>
            </div>
          )}
        </div>

        <footer className="workflow-drawer-footer">
          <button
            type="button"
            className="editorial-btn editorial-btn--ghost"
            onClick={() => workflow && onEdit(workflow.id)}
          >
            编辑工作流
          </button>
            {workflow && (
              <button
                type="button"
                className={`editorial-btn editorial-btn--primary workflow-drawer-run`}
                onClick={(event) => void handleDrawerTrigger(workflow.id, event)}
                disabled={triggeringId === workflow.id}
                title="执行工作流"
              >
                {triggeringId === workflow.id
                  ? <IconLoader2 size={16} className="animate-spin" aria-hidden="true" />
                  : <IconPlayerPlay size={16} aria-hidden="true" />}
                立即执行
              </button>
            )}
          {workflow && (
            <Link className="workflow-drawer-fullpage" href={`/workflows/${workflow.id}?tab=jobs`}>
              打开完整页面
            </Link>
          )}
        </footer>
      </div>
    </div>
  );
}
