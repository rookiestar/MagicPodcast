import type { PatrolFinding } from "./WorkflowPatrolPanel";

export const labels = {
  manual: "需要你核对",
  included: "已收录，待归档",
  checking: "待核对内容",
  recovering: "自动恢复中",
  slow: "性能观察",
  resolved: "已恢复",
  performance: "性能历史",
};

export type Section = keyof typeof labels;
export type Batch = { key: string; section: Section; rows: PatrolFinding[] };

function sectionFor(row: PatrolFinding): Section {
  if (row.category === "resolved" || row.category === "performance") return row.category;
  if (row.kind === "slow_run") return "slow";
  if (row.category === "manual" || row.category === "recovering") return row.category;
  if (
    row.category === "checking" &&
    row.pending === 0 &&
    row.included_report_id &&
    row.report_id &&
    row.entries?.length &&
    row.entries.every((entry) => entry.verified && entry.job_id)
  )
    return "included";
  return "checking";
}

export function groupFindings(items: PatrolFinding[]) {
  const batches = new Map<string, Batch>();
  for (const item of items) {
    for (const row of item.periods?.length ? item.periods : [item]) {
      const section = sectionFor(row);
      const period = row.job_id ? "job:" + row.job_id : row.cycle_key || "finding:" + row.id;
      const key = [section, row.workflow_id, period, row.kind].join("/");
      const batch = batches.get(key) ?? { key, section, rows: [] };
      if (!batch.rows.some((previous) => previous.id === row.id)) batch.rows.push(row);
      batches.set(key, batch);
    }
  }
  const order = Object.keys(labels);
  return Array.from(batches.values()).sort(
    (a, b) => order.indexOf(a.section) - order.indexOf(b.section) || b.rows[0].id - a.rows[0].id,
  );
}

export function episodes(rows: PatrolFinding[]) {
  return new Set(rows.flatMap((row) => row.entries?.map((entry) => entry.episode_id) ?? [])).size;
}

export function describe(batch: Batch) {
  const { rows, section } = batch;
  const count = episodes(rows);
  if (section === "manual" && count && rows.every((row) => row.entries?.length)) return count + " 集待核对";
  if (section === "included") return count + " 集已收录";
  if (section === "slow") return rows.length + " 次运行偏慢";
  return rows.length + " 条" + labels[section];
}
