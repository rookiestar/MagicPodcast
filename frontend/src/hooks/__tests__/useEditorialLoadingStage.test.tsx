import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useEditorialLoadingHint } from "../useEditorialLoadingStage";

afterEach(() => { vi.useRealTimers(); });

it("resets on navigation and retry, independent of document age", () => {
  vi.useFakeTimers();
  vi.advanceTimersByTime(5000);
  const { result, rerender } = renderHook(
    ({ waiting, id }) => useEditorialLoadingHint(waiting, id),
    { initialProps: { waiting: true, id: 1 } },
  );
  const tick = (ms: number) => act(() => { vi.advanceTimersByTime(ms); });
  tick(999);
  expect(result.current).toBe(false);
  tick(1);
  expect(result.current).toBe(true);
  rerender({ waiting: true, id: 2 });
  expect(result.current).toBe(false);
  tick(950);
  rerender({ waiting: false, id: 2 });
  rerender({ waiting: true, id: 2 });
  tick(500);
  expect(result.current).toBe(false);
  tick(500);
  expect(result.current).toBe(true);
});

it("credits only the server wait passed by the page", () => {
  vi.useFakeTimers();
  const { result } = renderHook(() => useEditorialLoadingHint(true, "initial", 750));
  act(() => { vi.advanceTimersByTime(249); });
  expect(result.current).toBe(false);
  act(() => { vi.advanceTimersByTime(1); });
  expect(result.current).toBe(true);
});
