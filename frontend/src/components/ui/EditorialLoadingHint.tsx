"use client";

// #714 加载体验共用的“小橙色声波 + 简短说明”提示。
// 出现在既有信息位（标题下、数量位、区块操作行），不新增一行挤动正文。
// 同一等待范围只保留一条；装饰性声波不接收焦点，读屏只播报文字一次。

interface EditorialLoadingHintProps {
  /** 简短说明，如「正在读取节目…」。窄屏可由调用方缩短措辞。 */
  children: string;
  className?: string;
  /** 是否向读屏播报（role=status）。服务端直出的等待骨架传 false，
      由页面接手后的同位提示负责播报，避免同一状态重复播报。 */
  announce?: boolean;
}

export function EditorialLoadingWave({ className = "" }: {
  className?: string;
}) {
  return (
    <svg
      className={`editorial-loading-wave ${className}`.trim()}
      viewBox="0 0 14 12"
      aria-hidden="true"
      focusable="false"
    >
      <rect x="1" y="5" width="2.4" height="4" rx="1.2" />
      <rect x="5.8" y="2.4" width="2.4" height="9" rx="1.2" />
      <rect x="10.6" y="0" width="2.4" height="6.4" rx="1.2" />
    </svg>
  );
}

export default function EditorialLoadingHint({
  children,
  className = "",
  announce = true,
}: EditorialLoadingHintProps) {
  return (
    <span
      className={`editorial-loading-hint ${className}`.trim()}
      aria-hidden={announce ? undefined : true}
    >
      <EditorialLoadingWave />
      {announce ? (
        <span role="status">{children}</span>
      ) : (
        <span>{children}</span>
      )}
    </span>
  );
}
