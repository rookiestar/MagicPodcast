"use client";

import { useEffect, useRef, useState } from "react";

// 加载提示的两级时间阈值（#714 实施约定的首轮试用值，只影响提示显示，
// 不改变请求时机、超时或重试策略）：
//   - 持续等待约 180ms 后显示静态骨架；
//   - 持续约 1s 后在已有信息位补一句简短说明。
const SKELETON_DELAY_MS = 180;
const HINT_DELAY_MS = 1000;

export interface EditorialLoadingStage {
  /** 是否已过骨架阈值。 */
  skeletonReady: boolean;
  /** 是否已过说明阈值。 */
  hintReady: boolean;
}

function useDelayedFlag(
  waiting: boolean,
  delayMs: number,
  timerKey: string | number | null | undefined,
): boolean {
  const [ready, setReady] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const mountedRef = useRef(false);

  useEffect(() => {
    const firstRun = !mountedRef.current;
    mountedRef.current = true;
    if (!waiting) {
      setReady(false);
      return;
    }
    // 首次挂载即处于等待（SSR 已等待、页面接手）：等待从页面进入时算起，
    // 用导航相对时钟补足差额——接手不重新计时；之后的等待（换条件、
    // 重试）从当次进入等待起算满额阈值。
    const elapsed = firstRun ? performance.now() : 0;
    const remaining = Math.max(0, delayMs - elapsed);
    timerRef.current = setTimeout(() => {
      timerRef.current = null;
      setReady(true);
    }, remaining);
    return () => {
      if (timerRef.current) {
        clearTimeout(timerRef.current);
        timerRef.current = null;
      }
    };
  }, [waiting, delayMs, timerKey]);

  return ready;
}

/**
 * 区域级加载阶段：进入等待时先只保留框架，超过阈值后分别放开
 * 静态骨架与简短说明。内容先到时两个标记都保持 false，不闪占位。
 *
 * key 变化（换对象、换条件）视为重新进入等待，两个阈值重新计时，
 * 避免上一条件的等待时长计入新条件。
 */
export function useEditorialLoadingStage(
  waiting: boolean,
  key?: string | number | null,
): EditorialLoadingStage {
  return {
    skeletonReady: useDelayedFlag(waiting, SKELETON_DELAY_MS, key),
    hintReady: useDelayedFlag(waiting, HINT_DELAY_MS, key),
  };
}

/**
 * 只需要“约 1 秒后补说明”这一级阈值的区域使用。
 */
export function useEditorialLoadingHint(waiting: boolean): boolean {
  return useDelayedFlag(waiting, HINT_DELAY_MS, undefined);
}
