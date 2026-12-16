import EditorialTitle from "@/components/layout/EditorialTitle";
import { IconRefresh } from "@tabler/icons-react";

interface SyncMetadataPanelProps {
  disabled: boolean;
  syncing: boolean;
  onSync: () => void;
}

export default function SyncMetadataPanel({
  disabled,
  syncing,
  onSync,
}: SyncMetadataPanelProps) {
  return (
    <>
      <div className="import-guidance">
        <p className="import-eyebrow">更新个人播客库</p>
        <EditorialTitle as="h3" className="text-base font-medium text-slate-900 dark:text-slate-100">
          同步已关注节目
        </EditorialTitle>
        <p className="import-guidance-copy">
          检查全部已关注节目的 RSS：更新节目资料（单集数量、发布时间与描述），
          每次仅覆盖最近 7 天的内容（以任务开始时间为上界）。
          更早的历史缺口请使用下方「补录历史单集」。
        </p>
      </div>

      <div className="import-primary-action">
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
    </>
  );
}
