import { IconFileCheck } from "@tabler/icons-react";
import styles from "./TranscriptControls.module.css";

export function TranscriptFilter({
  selected,
  count,
  onChange,
  disabled,
}: {
  selected: boolean;
  count: number | null;
  onChange: (selected: boolean) => void;
  disabled?: boolean;
}) {
  return (
    <div className={`editorial-tabs ${styles.filters}`} role="group" aria-label="转写状态筛选">
      <button
        type="button"
        className="editorial-tab"
        aria-pressed={!selected}
        disabled={disabled}
        onClick={() => onChange(false)}
      >
        全部
      </button>
      <button
        type="button"
        className="editorial-tab"
        aria-pressed={selected}
        disabled={disabled}
        onClick={() => onChange(true)}
      >
        已转写
        {count !== null && <span className={styles.filterCount}>{count}</span>}
      </button>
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
