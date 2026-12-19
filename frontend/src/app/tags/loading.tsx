import PageLayout from "@/components/layout/PageLayout";
import { TagsGridSkeleton } from "./TagsGridSkeleton";

// #714：标签管理路由级等待骨架与页面本体同一版式——真实标题、
// 数量位占位、新建/多选/排序位，列表按真实列数与行距预留。
export default function TagsLoading() {
  return (
    <PageLayout
      rootClassName="editorial-page-shell"
      className="tag-page"
      toolbar={{
        title: "标签管理",
        description: "\u00A0",
        mobileDescription: "\u00A0",
        rightContent: (
          <div className="tag-toolbar-actions" aria-hidden="true">
            <div className="tag-toolbar-primary">
              <span className="editorial-btn editorial-btn--primary">新建</span>
              <span className="editorial-quiet-action">多选</span>
            </div>
            <div className="tag-toolbar-sort">
              <span className="tag-toolbar-sort-label">排序</span>
              <div className="editorial-tabs">
                <span className="editorial-tab is-active">热度</span>
                <span className="editorial-tab">字母</span>
              </div>
            </div>
          </div>
        ),
        className: "editorial-page-toolbar",
      }}
    >
      <TagsGridSkeleton />
    </PageLayout>
  );
}
