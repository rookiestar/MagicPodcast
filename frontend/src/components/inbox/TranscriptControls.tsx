import { IconFileCheck } from "@tabler/icons-react";
import type { TranscriptFilterValue } from "@/types/consumption";
import styles from "./TranscriptControls.module.css";

export function TranscriptFilter({
  value,
  transcribedCount,
  untranscribedCount,
  onChange,
  disabled,
}: {
  value: TranscriptFilterValue;
  transcribedCount: number | null;
  untranscribedCount?: number | null;
  onChange: (value: TranscriptFilterValue) => void;
  disabled?: boolean;
}) {
  const filters: { value: TranscriptFilterValue; label: string; count: number | null }[] = [
    { value: null, label: "全部", count: null },
    { value: "1", label: "已转写", count: transcribedCount },
  ];
  if (untranscribedCount !== undefined) {
    filters.push({ value: "0", label: "未转写", count: untranscribedCount });
  }

  return (
    <div className={`editorial-tabs ${styles.filters}`} role="group" aria-label="转写状态筛选">
      {filters.map((filter) => (
        <button
          key={filter.label}
          type="button"
          className="editorial-tab"
          aria-pressed={value === filter.value}
          disabled={disabled}
          onClick={() => onChange(filter.value)}
        >
          {filter.label}
          {filter.count !== null && <span className={styles.filterCount}>{filter.count}</span>}
        </button>
      ))}
    </div>
  );
}

export function TranscriptStatus({
  id,
  iconOnly = false,
}: {
  id: string;
  iconOnly?: boolean;
}) {
  return (
    <span className={styles.status} id={id} title={iconOnly ? "已转写" : undefined}>
      <IconFileCheck size={14} stroke={1.8} aria-hidden="true" />
      <span className={iconOnly ? "sr-only" : undefined}>已转写</span>
    </span>
  );
}
