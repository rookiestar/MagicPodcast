// 管理页赠额区共用图标。全部为 16×16 内联 SVG，装饰性质，
// 均带 role="img" 与 aria-label 名称，实际文本由相邻文字承载。
type IconProps = { size?: number; className?: string };

const base = (size: number) => ({
  width: size,
  height: size,
  viewBox: "0 0 24 24",
  fill: "none",
  stroke: "currentColor",
  strokeWidth: 1.8,
  strokeLinecap: "round" as const,
  strokeLinejoin: "round" as const,
  "aria-hidden": false,
});

export function ShieldLockIcon({ size = 18, className }: IconProps) {
  return (
    <svg
      {...base(size)}
      className={className}
      role="img"
      aria-label="口令保护图标"
    >
      <path d="M12 3l7 3v5c0 4.4-3 8.4-7 9.5C8 19.4 5 15.4 5 11V6l7-3z" />
      <rect x="9.5" y="10.5" width="5" height="4.5" rx="1" />
      <path d="M10.8 10.5V9.3a1.2 1.2 0 0 1 2.4 0v1.2" />
    </svg>
  );
}

export function KeyIcon({ size = 16, className }: IconProps) {
  return (
    <svg {...base(size)} className={className} role="img" aria-label="密钥图标">
      <circle cx="8" cy="14" r="3.4" />
      <path d="M10.5 11.5L19 3m-3 3l2.4 2.4M13.5 8.5L15.9 10.9" />
    </svg>
  );
}

export function PencilIcon({ size = 16, className }: IconProps) {
  return (
    <svg {...base(size)} className={className} role="img" aria-label="编辑图标">
      <path d="M4 20h4L19.5 8.5a2.1 2.1 0 0 0-3-3L5 17v3z" />
      <path d="M13.5 6.5l3 3" />
    </svg>
  );
}

export function LockIcon({ size = 16, className }: IconProps) {
  return (
    <svg {...base(size)} className={className} role="img" aria-label="锁定图标">
      <rect x="5.5" y="10.5" width="13" height="9.5" rx="1.6" />
      <path d="M8.5 10.5V7.8a3.5 3.5 0 0 1 7 0v2.7" />
    </svg>
  );
}

export function AlertTriangleIcon({ size = 16, className }: IconProps) {
  return (
    <svg
      {...base(size)}
      className={className}
      role="img"
      aria-label="警示图标"
    >
      <path d="M12 4L2.8 19.5h18.4L12 4z" />
      <path d="M12 10v4m0 2.6v.4" />
    </svg>
  );
}

export function ChevronIcon({ size = 16, className }: IconProps) {
  return (
    <svg {...base(size)} className={className} role="img" aria-label="展开图标">
      <path d="M6 9l6 6 6-6" />
    </svg>
  );
}
