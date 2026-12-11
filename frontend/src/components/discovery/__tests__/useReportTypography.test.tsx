import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useReportTypography } from "@/components/reports/useReportTypography";
import type { HomepageReport } from "@/types/discovery";

function deferredFont() {
  let resolve!: () => void;
  let reject!: () => void;
  const promise = new Promise<void>((done, fail) => {
    resolve = done;
    reject = () => fail(new Error("Font download failed"));
  });
  return { promise, resolve, reject };
}

afterEach(() => {
  Reflect.deleteProperty(document, "fonts");
  vi.unstubAllGlobals();
});

it("keeps the opening readable while preparing the rest, and ignores fonts that arrive after fallback", async () => {
  const files = new Map([
    ["first.woff2", deferredFont()],
    ["second.woff2", deferredFont()],
    ["third.woff2", deferredFont()],
  ]);
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json([
    { file: "first.woff2", range: "U+7532" }, // 甲
    { file: "second.woff2", range: "U+4E59" }, // 乙
    { file: "third.woff2", range: "U+4E19" }, // 丙
  ])));
  vi.stubGlobal("FontFace", class {
    constructor(readonly family: string, readonly src: string) {}
    async load() {
      const file = this.src.match(/\/([^/]+\.woff2)/)?.[1] ?? "";
      await files.get(file)!.promise;
      return this;
    }
  });
  const registered = new Set();
  Object.defineProperty(document, "fonts", { configurable: true, value: registered });
  const opening = { id: 1, content: "甲", opening_only: true } as HomepageReport;
  const full = { ...opening, content: "甲乙", opening_only: false };
  const other = { ...full, id: 2, content: "乙丙" };

  const { result, rerender } = renderHook(
    ({ report }) => useReportTypography(report, "", report.content ?? ""),
    { initialProps: { report: opening } },
  );
  expect(result.current.pending).toBe(true);
  await act(async () => files.get("first.woff2")!.resolve());
  await waitFor(() => expect(result.current.pending).toBe(false));
  expect(result.current.fontFamily).toBe("ReportWenKai-first");

  rerender({ report: full });
  expect(result.current.report).toBe(opening);
  expect(result.current.pending).toBe(false);
  await act(async () => files.get("second.woff2")!.reject());
  await waitFor(() => expect(result.current.report).toBe(full));
  expect(result.current.fontFamily).toBe("ReportWenKai-first");

  rerender({ report: other });
  expect(result.current.pending).toBe(true);
  await waitFor(() => expect(result.current.pending).toBe(false));
  expect(result.current.fontFamily).toBeUndefined();
  await act(async () => files.get("third.woff2")!.resolve());
  expect(result.current.fontFamily).toBeUndefined();
  expect(registered.size).toBe(1);
});

it("locks in readable fallback once the report font budget expires", async () => {
  vi.resetModules();
  const { useReportTypography: useFreshReportTypography } = await import("@/components/reports/useReportTypography");
  vi.useFakeTimers();
  const download = deferredFont();
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json([
    { file: "late.woff2", range: "U+7532" },
  ])));
  vi.stubGlobal("FontFace", class {
    constructor(readonly family: string) {}
    async load() {
      await download.promise;
      return this;
    }
  });
  const registered = new Set();
  Object.defineProperty(document, "fonts", { configurable: true, value: registered });
  try {
    const report = { id: 100, content: "甲" };
    const { result } = renderHook(() => useFreshReportTypography(report, "", report.content));
    expect(result.current.pending).toBe(true);
    await act(async () => vi.advanceTimersByTimeAsync(400));
    expect(result.current.pending).toBe(false);
    expect(result.current.report).toBe(report);
    await act(async () => download.resolve());
    expect(result.current.fontFamily).toBeUndefined();
    expect(registered.size).toBe(0);
  } finally {
    vi.useRealTimers();
  }
});
