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
            <button
              type="button"
              onClick={onSync}
              disabled={disabled}
              className="editorial-btn editorial-btn--primary"
            >
              <IconRefresh aria-hidden="true" />
              {syncing ? "同步中..." : "开始同步"}
            </button>
  );
}
