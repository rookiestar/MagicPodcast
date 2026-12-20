"use client";

import { useEffect, useState } from "react";

// 骨架由 CSS 延迟绘制，服务端输出也能生效。说明只跟随本次等待，
// 仅首次接手同一请求时扣除服务端已等待的时间。
export function useEditorialLoadingHint(
  waiting: boolean,
  key?: string | number | null,
  elapsedMs = 0,
): boolean {
  const [stage, setStage] = useState(() => ({ waiting, key, ready: waiting && elapsedMs >= 1000 }));
  if (stage.key !== key || stage.waiting !== waiting) {
    setStage({ waiting, key, ready: false });
  }

  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => setStage({ waiting, key, ready: true }), Math.max(0, 1000 - elapsedMs));
    return () => clearTimeout(timer);
  }, [waiting, key, elapsedMs]);

  return stage.ready;
}
