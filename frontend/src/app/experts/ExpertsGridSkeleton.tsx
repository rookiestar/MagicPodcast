// 专家库列表骨架（#768）。独立文件：page.tsx 只允许导出页面契约符号
// （生产构建的完整 tsc 检查会拒绝 page 模块的多余导出）。

export function ExpertsGridSkeleton() {
  return (
    <div className="expert-list" aria-hidden="true">
      {[64, 64, 64].map((height, index) => (
        <div key={index} className="expert-card is-skeleton" style={{ minHeight: height }} />
      ))}
    </div>
  );
}
