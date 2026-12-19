import ManagementShell from "@/components/layout/ManagementShell";
import WorkflowListSkeleton from "./WorkflowListSkeleton";

// #714：工作流列表路由级等待骨架与管理分区同版式——保留分区导航、
// 标题与排序/创建位，列表按分组卡与真实行列预留；数量、分组名、
// 执行状态等未知内容不预填。
export default function WorkflowsLoading() {
  return (
    <ManagementShell
      current="/workflows"
      title="工作流"
      meta={"\u00A0"}
      actions={
        <div aria-hidden="true">
          <span
            className="editorial-quiet-action"
            style={{ minHeight: 44, display: "inline-flex", alignItems: "center" }}
          >
            最近更新
          </span>
          <span className="editorial-btn editorial-btn--primary">+ 创建工作流</span>
        </div>
      }
    >
      <WorkflowListSkeleton />
    </ManagementShell>
  );
}
