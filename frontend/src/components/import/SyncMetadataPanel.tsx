import EditorialTitle from "@/components/layout/EditorialTitle";
import { IconRefresh } from "@tabler/icons-react";

interface SyncMetadataPanelProps {
  disabled: boolean;
  syncing: boolean;
  onSync: () => void;
}

// #700：同步节目分区的入口说明与主按钮。口径保持既有：覆盖全部已关注
// 节目，以任务开始时间为上界的最近 7 天；更早的缺口去 /backfill 补录。
export default function SyncMetadataPanel({
  disabled,
  syncing,
  onSync,
}: SyncMetadataPanelProps) {
  return (
    <>
      <div className="import-guidance">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0">
            <p className="import-eyebrow">最近 7 天</p>
            <EditorialTitle as="h3" className="text-base font-medium text-slate-900 dark:text-slate-100">
              同步已关注节目
            </EditorialTitle>
          </div>
          <div className="import-primary-action shrink-0">
            <button
              type="button"
              onClick={onSync}
              disabled={disabled}
              className="editorial-btn editorial-btn--primary"
            >
              <IconRefresh aria-hidden="true" />
              {syncing ? "同步中..." : "开始同步"}
            </button>
          </div>
        </div>
        <p className="import-guidance-copy">
          检查全部已关注节目的 RSS：更新节目资料（单集数量、发布时间与描述），
          每次仅覆盖最近 7 天的内容（以任务开始时间为上界）。
          更早的历史缺口请使用「历史补录」分区。
        </p>
      </div>
    </>
  );
}
