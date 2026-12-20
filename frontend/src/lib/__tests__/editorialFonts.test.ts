import { afterEach, describe, expect, it, vi } from "vitest";

const glyphs = [0x4e00, 0x4e01, 0x4e02, 0x4e03, 0x4e04, 0x4e05];

async function setup() {
  vi.resetModules();
  class TestFontFace {
    constructor(readonly family: string) {}
    async load() { return this; }
  }
  vi.stubGlobal("FontFace", TestFontFace);

  const started: Array<{ file: string; signal: AbortSignal; finish: () => void }> = [];
  const manifest = glyphs.map((point, index) => ({
    file: `test-${index}.woff2`,
    range: `U+${point.toString(16)}`,
  }));
  vi.stubGlobal("fetch", vi.fn(async (url: string, options: RequestInit) => {
    const file = url.split("/").at(-1)!;
    if (file === "subsets.json") return { ok: true, json: async () => manifest };
    const signal = options.signal!;
    return new Promise((resolve, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
      started.push({ file, signal, finish: () => resolve({ ok: true, arrayBuffer: async () => new ArrayBuffer(4) }) });
    });
  }));
  const { loadEditorialFonts } = await import("../editorialFonts");
  return { started, loadEditorialFonts };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  sessionStorage.clear();
});

describe("collection title fonts", () => {
  it("limits concurrent downloads and clears queued work when titles no longer need it", async () => {
    const { started, loadEditorialFonts } = await setup();
    const abandoned = new AbortController();
    const result = loadEditorialFonts(glyphs, "", undefined, abandoned.signal).catch(() => undefined);
    await vi.waitFor(() => expect(started.length).toBeGreaterThan(0));
    expect(started.length).toBeLessThan(glyphs.length);
    const initial = started.length;

    const current = new AbortController();
    const currentResult = loadEditorialFonts([glyphs[0]], "", undefined, current.signal);
    // Let the second title subscribe to the already in-flight subset.
    await Promise.resolve();
    abandoned.abort();

    await result;
    expect(started).toHaveLength(initial);
    expect(started[0].signal.aborted).toBe(false);
    expect(started.slice(1).every(({ signal }) => signal.aborted)).toBe(true);
    started[0].finish();

    const [faces] = await currentResult;
    expect(faces[0].family).toBe("ReportWenKai-test-0");
    expect(started).toHaveLength(initial);
    await loadEditorialFonts([glyphs[0]], "", undefined, new AbortController().signal);
    expect(started).toHaveLength(initial);
  });

  it("skips a just-timed-out subset after reloading and retries it after the brief cooldown", async () => {
    const now = vi.spyOn(Date, "now").mockReturnValue(1000);
    const first = await setup();
    const title = new AbortController();
    const attempt = first.loadEditorialFonts([glyphs[0]], "", undefined, title.signal);
    const canceled = attempt.catch((error) => error);
    await vi.waitFor(() => expect(first.started).toHaveLength(1));
    title.abort(new DOMException("Title font deadline", "TimeoutError"));
    expect(await canceled).toMatchObject({ name: "TimeoutError" });

    // A fresh module is the next document in the same browser tab.
    const revisit = await setup();
    await expect(revisit.loadEditorialFonts([glyphs[0]], "", undefined, new AbortController().signal))
      .rejects.toMatchObject({ name: "TimeoutError" });
    expect(revisit.started).toHaveLength(0);

    now.mockReturnValue(4000);
    const restarted = revisit.loadEditorialFonts([glyphs[0]], "", undefined, new AbortController().signal);
    await vi.waitFor(() => expect(revisit.started).toHaveLength(1));
    revisit.started[0].finish();
    expect((await restarted)[0][0].family).toBe("ReportWenKai-test-0");
  });

  it("starts no subset when the title is abandoned during manifest loading", async () => {
    const { started, loadEditorialFonts } = await setup();
    const title = new AbortController();
    const result = loadEditorialFonts(glyphs, "", undefined, title.signal);
    title.abort();
    await expect(result).rejects.toMatchObject({ name: "AbortError" });
    expect(started).toHaveLength(0);
  });
});
