import { IconChevronDown, IconFileImport, IconSortDescending2 } from "@tabler/icons-react";
import PageLayout from "@/components/layout/PageLayout";
import { PodcastCardSkeleton } from "@/components/ui/Skeleton";
import EditorialLoadingHint from "@/components/ui/EditorialLoadingHint";
import { fixedCjk } from "../fixedCjk";

// #714：路由级等待骨架与页面本体同一版式——真实标题、信息位、
// 筛选与排序位、标签预留区、卡片网格，避免页面接手时换第二套骨架。
// 该骨架在服务端取数期间直出，装饰占位不可交互、读屏跳过。
export default function PodcastsLoading() {
  return (
    <PageLayout
      rootClassName={`editorial-page-shell podcast-library-shell ${fixedCjk.variable}`}
      className="podcast-library-page"
      toolbar={{
        title: "我的播客",
        description: (
          <EditorialLoadingHint announce={false} className="editorial-loading-hint--deferred">
            正在读取节目…
          </EditorialLoadingHint>
        ),
        mobileDescription: (
          <EditorialLoadingHint announce={false} className="editorial-loading-hint--deferred">
            正在读取节目…
          </EditorialLoadingHint>
        ),
        className: "editorial-page-toolbar",
        rightContent: (
          <div className="podcast-toolbar-actions">
            <div
              className="editorial-tabs podcast-subscription-filter"
              role="group"
              aria-label="关注状态筛选"
            >
              {(
                [
                  ["all", "全部"],
                  ["subscribed", "已关注"],
                  ["unsubscribed", "未关注"],
                ] as const
              ).map(([value, label]) => (
                <span
                  key={value}
                  className={`editorial-tab${value === "all" ? " is-active" : ""}`}
                  aria-hidden="true"
                  data-value={value}
                >
                  {label}
                </span>
              ))}
            </div>
            <span className="podcast-sort-mobile md:hidden" aria-hidden="true">
              <IconSortDescending2 aria-hidden="true" stroke={1.8} />
            </span>
            <span className="podcast-sort-desktop hidden md:flex" aria-hidden="true">
              <IconSortDescending2
                className="podcast-sort-desktop-icon"
                aria-hidden="true"
                stroke={1.7}
              />
              <IconChevronDown
                className="podcast-sort-desktop-chevron"
                aria-hidden="true"
                stroke={1.8}
              />
              <span className="podcast-sort-select">最近更新</span>
            </span>
            <span className="podcast-import-secondary md:hidden" aria-hidden="true">
              <IconFileImport aria-hidden="true" stroke={1.8} />
              <span>导入订阅</span>
            </span>
          </div>
        ),
      }}
    >
      <section className="podcast-library-filters is-pending" aria-label="标签筛选">
        <span className="podcast-library-filter-label">标签</span>
        <div className="podcast-library-filter-list" aria-hidden="true">
          {[86, 87, 88].map((width, index) => (
            <span
              key={index}
              className="podcast-library-filter-tag is-skeleton"
            >
              <span className="podcast-library-filter-chip">
                <span className="editorial-skeleton-note" style={{ width }} />
              </span>
            </span>
          ))}
        </div>
      </section>

      <div
        className="podcast-library-skeleton-grid grid grid-cols-1 sm:grid-cols-2 md:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5 gap-3 md:gap-4 lg:gap-6"
        aria-hidden="true"
      >
        {Array.from({ length: 10 }).map((_, index) => (
          <PodcastCardSkeleton key={index} index={index} />
        ))}
      </div>
    </PageLayout>
  );
}
