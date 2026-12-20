// #714：标签列表等待骨架——沿用完成态的列数与行距（auto-fit 列、
// 52px 行高、底部细线），仅以浅色圆点与名称短线示意；数量与自定义
// 颜色以真实数据为准。装饰占位不可交互、读屏跳过。
export function TagsGridSkeleton({ active = true }: { active?: boolean }) {
  const widths = ["72px", "96px", "64px", "112px", "80px", "96px", "72px", "120px",
    "88px", "72px", "104px", "64px", "96px", "80px"];
  return (
    <div
      className="tag-grid is-skeleton"
      aria-hidden="true"
      style={active ? undefined : { visibility: "hidden", animation: "none" }}
    >
      {widths.map((width, index) => (
        <span key={index} className="tag-card is-skeleton">
          <span className="editorial-skeleton-note is-tag-dot" />
          <span className="editorial-skeleton-note is-tag-name" style={{ width }} />
        </span>
      ))}
    </div>
  );
}
