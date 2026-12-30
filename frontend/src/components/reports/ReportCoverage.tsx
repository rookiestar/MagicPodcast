export interface Coverage {
  total: number;
  verified: number;
  pending: number;
  reason?: string;
  due_at?: string;
  version: number;
  revised_at?: string;
  added: number;
  summary?: string;
  rolled_back?: boolean;
}

// A summary can finish without a change to the published body version.
export function isOlderPublication(candidate?: Coverage, current?: Coverage) {
  if (candidate?.version !== current?.version) return (candidate?.version ?? 0) < (current?.version ?? 0);
  const stage = (state?: string) => {
    if (state === "pending") return 0;
    if (state === "uncertain") return 1;
    return 2;
  };
  return stage(candidate?.summary) < stage(current?.summary);
}

export default function ReportCoverage({ value, compact = false }: { value?: Coverage; compact?: boolean }) {
  if (!value) return null;
  const parts = [value.total ? `已核实 ${value.verified}/${value.total} 档` : "节目总数待核实"];
  if (value.rolled_back) parts.push("已恢复前版，暂停自动补入");
  else if (value.added) parts.push(`补入 ${value.added} 集`);
  if (value.revised_at) {
    const updated = new Date(value.revised_at);
    const stamp = compact
      ? updated.toLocaleString("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false })
      : updated.toLocaleString("zh-CN", { hour12: false });
    parts.push(`更新于 ${stamp}`);
  }
  if (!compact && value.pending > 0 && !value.reason?.includes(`${value.pending} 集`)) parts.push(`${value.pending} 集待核对`);
  if (!compact && value.reason) parts.push(value.reason);
  if (!compact && value.due_at) parts.push(`下次核对 ${new Date(value.due_at).toLocaleString("zh-CN", { hour12: false })}`);
  if (value.summary === "pending") parts.push("摘要更新中");
  if (value.summary === "review") parts.push("内容有变，摘要待人工核对");
  if (value.summary === "uncertain") parts.push("摘要结果待核实");
  if (value.summary === "failed") parts.push("摘要更新失败，正文可读");
  if (value.summary === "ready") parts.push("摘要已更新");
  return <span className="block text-sm leading-relaxed text-slate-600 dark:text-slate-300">{parts.join(" · ")}</span>;
}
