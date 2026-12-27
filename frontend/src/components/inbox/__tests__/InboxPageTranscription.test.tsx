import type {
  ArtifactContent,
  AudioRecoverySummary,
  EpisodeArtifactSet,
  ProcessingRun,
  ProcessingRunDetail,
} from "@/types/processing";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  type ConsumptionItem,
  type ConsumptionQueue,
  type ConsumptionQueuePayload,
} from "@/types/consumption";
import {
  render,
  apiMocks,
  inboxItem,
  mockSingleFocusItem,
  mockNativeMinutesProcessing,
  openNativeMinutesDetail,
  openNativeTranscript,
  openTranscriptTab,
  resetMocks,
} from "./fixtures/InboxPageClient";
import InboxPageClient from "../InboxPageClient";

describe("InboxPageClient", () => {
  beforeEach(resetMocks);

  it("reads native Minutes from the current processing artifact", async () => {
    const nativeArtifact = mockNativeMinutesProcessing();
    const dialog = await openNativeMinutesDetail();

    expect(
      await within(dialog).findByRole("heading", {
        name: "妙记原生纪要",
      }),
    ).toBeVisible();
    expect(
      within(dialog).getByRole("tab", { name: "纪要" }),
    ).toHaveAttribute("aria-selected", "true");
    expect(apiMocks.getArtifactContent).toHaveBeenCalledWith(
      nativeArtifact.id,
      "minutes_summary",
    );
  });

  it("only downloads a missing compressed recording on request and never offers Drive recovery", async () => {
    const artifact = mockNativeMinutesProcessing();
    const original = apiMocks.getArtifactContent.getMockImplementation()!;
    apiMocks.getArtifactContent.mockImplementation(async (id: number, kind: string) => {
      const content = await original(id, kind);
      if (kind !== "transcript" || apiMocks.downloadAudio.mock.calls.length) return content;
      return {...content, media_available: false, audio_recovery: {
        recoverable: false, error_code: "compressed_audio_unavailable", error_message: "可从节目源重新下载。",
      }};
    });
    const dialog = await openNativeTranscript();
    expect(apiMocks.downloadAudio).not.toHaveBeenCalled();
    expect(within(dialog).queryByRole("button", {name: "恢复音频"})).toBeNull();
    fireEvent.click(within(dialog).getByRole("button", {name: "从节目源重新下载"}));
    await waitFor(() => expect(apiMocks.downloadAudio).toHaveBeenCalledWith(artifact.id));
    expect(await within(dialog).findByRole("button", {name: "播放音频"})).toBeVisible();
    expect(apiMocks.recoverAudio).not.toHaveBeenCalled();
  });

  it("synchronizes managed audio with the structured transcript", async () => {
    mockNativeMinutesProcessing();
    const dialog = await openNativeTranscript();

    expect(within(dialog).getByText("开场")).toBeVisible();
    expect(within(dialog).getByText("中段")).toBeVisible();
    expect(within(dialog).getByText("尾段")).toBeVisible();
    // Normal completion stays quiet: no segment census or availability
    // caption; the readable body and the idle player carry the meaning.
    expect(
      within(dialog).queryByText(/逐字稿 · \d+ 段/),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByText("音频可用")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "恢复音频" }),
    ).not.toBeInTheDocument();
    // The transcript opens with an idle player: no audio source is mounted
    // and the progress range comes from the server-provided duration.
    expect(within(dialog).queryByText("正在加载音频…")).not.toBeInTheDocument();
    expect(within(dialog).getByText("00:00 / 01:30")).toBeVisible();

    const audio = dialog.querySelector("audio")!;
    expect(audio).not.toHaveAttribute("src");
    let paused = true;
    Object.defineProperties(audio, {
      duration: { configurable: true, value: 90 },
      currentTime: { configurable: true, writable: true, value: 0 },
      paused: { configurable: true, get: () => paused },
    });
    const play = vi.fn(async () => {
      paused = false;
    });
    const pause = vi.fn(() => {
      paused = true;
      fireEvent.pause(audio);
    });
    const loadCalls: Array<string | undefined> = [];
    const load = vi.fn(() => {
      loadCalls.push(new Error("audio.load").stack);
    });
    // Drive media readiness with the explicit events below, as in the player tests.
    Object.defineProperty(audio, "src", {
      configurable: true,
      get: () => audio.getAttribute("src") ?? "",
      set: (value: string) => {
        if (value === "") {
          audio.removeAttribute("src");
        } else {
          audio.setAttribute("src", value);
        }
      },
    });
    Object.defineProperties(audio, {
      play: { configurable: true, value: play },
      pause: { configurable: true, value: pause },
      load: { configurable: true, value: load },
    });
    expect(load).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "播放音频" }));
    expect(load, loadCalls.join("\n")).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(play).toHaveBeenCalledTimes(1));
    // The browser dispatches media events after the click's handler returns.
    fireEvent.loadedMetadata(audio);
    fireEvent.canPlay(audio);
    fireEvent.play(audio);
    fireEvent.playing(audio);

    audio.currentTime = 31;
    fireEvent.timeUpdate(audio);
    const middleSegment = within(dialog).getByRole("button", {
      name: "00:30 嘉宾：中段",
    });
    expect(middleSegment).toHaveAttribute("aria-current", "true");
    expect(within(dialog).getByText("正在播放")).toBeVisible();

    const slider = within(dialog).getByRole("slider", { name: "音频进度" });
    slider.focus();
    fireEvent.keyDown(slider, { key: "End" });
    expect(slider).toHaveFocus();
    expect(audio.currentTime).toBe(90);
    expect(
      within(dialog).getByRole("button", {
        name: "01:00 主持人：尾段",
      }),
    ).toHaveAttribute("aria-current", "true");

    middleSegment.focus();
    fireEvent.click(middleSegment);
    expect(middleSegment).toHaveFocus();
    expect(audio.currentTime).toBe(30);

    // The Focus Detail content area is the transcript's scroll owner; manual
    // scrolling there is what pauses auto-follow.
    const detailScrollOwner = dialog.querySelector(
      "[data-detail-scroll]",
    ) as HTMLElement;
    detailScrollOwner.style.overflowY = "auto";
    const tailSegment = within(dialog).getByRole("button", {
      name: "01:00 主持人：尾段",
    });
    Object.defineProperty(detailScrollOwner, "getBoundingClientRect", {
      configurable: true,
      value: () => ({ top: 0, bottom: 100 }),
    });
    Object.defineProperty(tailSegment.closest("article")!, "getBoundingClientRect", {
      configurable: true,
      value: () => ({ top: 130, bottom: 170 }),
    });
    detailScrollOwner.scrollTop = 0;
    fireEvent.scroll(detailScrollOwner);
    audio.currentTime = 61;
    fireEvent.timeUpdate(audio);
    expect(detailScrollOwner.scrollTop).toBe(0);
    fireEvent.waiting(audio);
    fireEvent.playing(audio);
    expect(within(dialog).queryByText("自动跟随已暂停")).not.toBeInTheDocument();
    expect(detailScrollOwner.scrollTop).toBe(0);

    fireEvent.click(within(dialog).getByRole("button", { name: "暂停音频" }));
    fireEvent.click(within(dialog).getByRole("button", { name: "播放音频" }));
    expect(detailScrollOwner.scrollTop).toBeGreaterThan(0);
    expect(play).toHaveBeenCalledTimes(2);

    const mediaSource = audio.getAttribute("src");
    fireEvent.error(audio);
    expect(
      within(dialog).getByText("音频加载失败，逐字稿仍可阅读。"),
    ).toBeVisible();
    expect(within(dialog).getByText("中段")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("button", { name: "重试" }));
    expect(load).toHaveBeenCalledTimes(2);
    expect(audio).toHaveAttribute("src", mediaSource);
  }, 12000);

  it("preserves each detail tab's scroll position when switching tabs", async () => {
    mockNativeMinutesProcessing();
    const dialog = await openNativeTranscript();
    const detailScroll = dialog.querySelector(
      "[data-detail-scroll]",
    ) as HTMLElement;
    const transcriptTab = within(dialog).getByRole("tab", { name: "转写" });
    const showNotesTab = within(dialog).getByRole("tab", {
      name: "Show Notes",
    });

    detailScroll.scrollTop = 512;
    fireEvent.click(showNotesTab);
    // A long transcript can be clamped when its panel is hidden. Simulate
    // that browser behavior before returning to the transcript.
    detailScroll.scrollTop = 0;
    fireEvent.click(transcriptTab);

    await waitFor(() => expect(detailScroll.scrollTop).toBe(512));
  });

  it("preserves transcript selection and the active transcript tab", async () => {
    mockNativeMinutesProcessing();
    const dialog = await openNativeTranscript();

    const transcriptSource = within(dialog).getByText("开场");
    const range = document.createRange();
    range.selectNodeContents(transcriptSource);
    const selectionSpy = vi.spyOn(window, "getSelection").mockReturnValue({
      isCollapsed: false,
      rangeCount: 1,
      getRangeAt: () => range,
      toString: () => "开场",
    } as unknown as Selection);
    fireEvent(document, new Event("selectionchange"));
    fireEvent.click(within(dialog).getByRole("button", { name: "单集助手" }));
    expect(await within(dialog).findByText("已选 逐字稿")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("button", { name: "关闭助手" }));
    await waitFor(() =>
      expect(
        within(dialog).getByRole("button", { name: "单集助手" }),
      ).toHaveFocus(),
    );

    fireEvent.click(within(dialog).getByRole("tab", { name: "Show Notes" }));
    fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));
    expect(within(dialog).getByRole("tab", { name: "逐字稿" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(
      within(dialog).getByRole("button", {
        name: "00:00 主持人：开场",
      }),
    ).toBeVisible();
    expect(
      within(dialog).queryByText("来自同一条飞书妙记"),
    ).not.toBeInTheDocument();
    selectionSpy.mockRestore();
  }, 12000);

  async function openRichFeishuMinutes() {
    const completedRun: ProcessingRun = {
      id: 247,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-09-03T08:00:00Z",
      updated_at: "2026-09-03T08:05:00Z",
    };
    const nativeArtifact: EpisodeArtifactSet = {
      id: 248,
      run_id: completedRun.id,
      episode_id: inboxItem.episode_id,
      pipeline_version: completedRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "1".repeat(64),
      minutes_summary_sha256: "2".repeat(64),
      transcript_sha256: "3".repeat(64),
      transcript_timeline_sha256: "4".repeat(64),
      notes_sha256: "",
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: true,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-09-03T08:05:00Z",
    };
    const chapters = Array.from({ length: 8 }, (_, index) => ({
      order: index + 1,
      start_ms: index * 30_000,
      title: `章节 ${index + 1}`,
      summary: `摘要 ${index + 1}`,
    }));
    apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: completedRun,
      current_artifact: nativeArtifact,
      deliveries: [],
    } satisfies ProcessingRunDetail);
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string) =>
        Promise.resolve(
          kind === "minutes_summary"
            ? {
                kind,
                content: "# 妙记原生纪要\n\n本集核心结论",
                sha256: nativeArtifact.minutes_summary_sha256,
                media_available: false,
                chapters,
                keywords: ["AI", "产品"],
                decisions: ["采用方案 A"],
                quotes: [
                  {
                    quote: "真正重要的是长期主义",
                    explanation: "这句话强调节奏。",
                  },
                ],
                links: [
                  { title: "外部指南", url: "https://example.com/guide" },
                  {
                    title: "DOCX 格式指南",
                    url: "https://example.com/guides/docx-format",
                  },
                  {
                    title: "百分号链接",
                    url: "https://example.com/report?completion=50%25",
                  },
                  {
                    title: "minute_token=obcn_secret_title",
                    url: "https://example.com/safe-reference",
                  },
                  {
                    title: "飞书内部",
                    url: "https://example.feishu.cn/minutes/obcn_secret",
                  },
                  { title: "本机地址", url: "https://127.0.0.1/admin" },
                  {
                    title: "嵌套本机地址",
                    url: "https://example.com/redirect?next=https%3A%2F%2Flocalhost%2Fadmin",
                  },
                  {
                    title: "嵌套飞书地址",
                    url: "https://example.com/redirect?next=https%3A%2F%2Fexample.feishu.com%2Fpublic",
                  },
                ],
                whiteboard: {
                  media_id: "whiteboard",
                  media_type: "image/png",
                  width: 320,
                  height: 180,
                  sha256: "5".repeat(64),
                  alt: "飞书智能纪要画板",
                },
              }
            : {
                kind,
                content: "# 妙记结构化逐字稿",
                sha256: nativeArtifact.transcript_sha256,
                timeline_sha256: nativeArtifact.transcript_timeline_sha256,
                chapters,
                segments: [
                  {
                    order: 1,
                    speaker: "主持人",
                    start_ms: 0,
                    text: "开场",
                  },
                  {
                    order: 2,
                    speaker: "嘉宾",
                    start_ms: 30_000,
                    text: "中段",
                  },
                  {
                    order: 3,
                    speaker: "主持人",
                    start_ms: 90_000,
                    text: "尾段",
                  },
                ],
                media_available: true,
              },
        ),
    );

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));

    expect(await within(dialog).findByText("飞书智能纪要")).toBeVisible();
    // The metadata label appears as soon as the artifact is known; wait for
    // the default-tab effect before asserting its selected state.
    const summaryTab = within(dialog).getByRole("tab", { name: "总结" });
    await waitFor(
      () => expect(summaryTab).toHaveAttribute("aria-selected", "true"),
      { timeout: 5000 },
    );
    return { dialog, summaryTab, nativeArtifact };
  }

  it("renders rich Feishu summary and restores focus after previewing the board", async () => {
    const { dialog, summaryTab, nativeArtifact } = await openRichFeishuMinutes();
    const detailScroll = dialog.querySelector<HTMLElement>("[data-detail-scroll]")!;
    detailScroll.scrollTop = 164;
    expect(summaryTab).toHaveAttribute("aria-selected", "true");
    expect(within(dialog).getByRole("heading", { name: "总结" })).toBeVisible();
    expect(
      within(dialog).getByRole("img", { name: "飞书智能纪要画板" }),
    ).toBeVisible();
    expect(within(dialog).queryByText("本集核心结论")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByText("飞书妙记 AI 生成，可能有误"),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "纪要" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "妙记原生纪要" }),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByText("单集纪要")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "智能章节" }),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByText("章节 1")).not.toBeInTheDocument();
    const preview = within(dialog).getByRole("img", {
      name: "飞书智能纪要画板",
    });
    expect(preview.getAttribute("src")).toContain("/_next/image.webp?");
    expect(preview.getAttribute("src")).toContain(
      encodeURIComponent(
        `/api/v1/artifact-sets/${nativeArtifact.id}/media/whiteboard`,
      ),
    );
    fireEvent.click(
      within(dialog).getByRole("button", { name: /放大查看画板/ }),
    );
    const lightbox = await screen.findByRole("dialog", {
      name: "画板预览",
    });
    expect(
      within(lightbox).getByRole("img", { name: "飞书智能纪要画板" }),
    ).toHaveAttribute(
      "src",
      `/api/v1/artifact-sets/${nativeArtifact.id}/media/whiteboard`,
    );
    expect(
      within(lightbox).getByRole("button", { name: "关闭" }),
    ).toHaveFocus();
    expect(detailScroll.scrollTop).toBe(164);
    fireEvent.keyDown(lightbox, { key: "Tab" });
    expect(
      within(lightbox).getByRole("button", { name: "放大" }),
    ).toHaveFocus();
    fireEvent.keyDown(lightbox, { key: "Escape" });
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "画板预览" }),
      ).not.toBeInTheDocument(),
    );
    expect(
      within(dialog).getByRole("heading", { name: "可处理单集" }),
    ).toBeVisible();
    fireEvent.click(
      within(dialog).getByRole("button", { name: /放大查看画板/ }),
    );
    const lightboxAgain = await screen.findByRole("dialog", {
      name: "画板预览",
    });
    expect(document.documentElement.style.overflow).toBe("hidden");
    expect(
      within(lightboxAgain).getByRole("status", {
        name: "当前缩放 100%",
      }),
    ).toBeVisible();
    fireEvent.click(
      within(lightboxAgain).getByRole("button", { name: "放大" }),
    );
    expect(
      within(lightboxAgain).getByRole("status", {
        name: "当前缩放 125%",
      }),
    ).toBeVisible();
    const lightboxViewport = lightboxAgain.querySelector("[data-zoomed]")!;
    const lightboxImage = within(lightboxAgain).getByRole("img", {
      name: "飞书智能纪要画板",
    });
    Object.defineProperties(lightboxViewport, {
      clientWidth: { configurable: true, value: 800 },
      clientHeight: { configurable: true, value: 600 },
    });
    Object.defineProperties(lightboxImage, {
      offsetWidth: { configurable: true, value: 800 },
      offsetHeight: { configurable: true, value: 600 },
    });
    fireEvent.pointerDown(lightboxViewport, {
      pointerId: 1,
      pointerType: "touch",
      clientX: 100,
      clientY: 100,
    });
    fireEvent.pointerMove(lightboxViewport, {
      pointerId: 1,
      pointerType: "touch",
      clientX: 1400,
      clientY: 1000,
    });
    fireEvent.pointerUp(lightboxViewport, {
      pointerId: 1,
      pointerType: "touch",
    });
    expect(
      lightboxAgain.querySelector<HTMLElement>('[style*="translate3d"]')?.style
        .transform,
    ).toBe("translate3d(100px, 75px, 0)");
    fireEvent.click(
      within(lightboxAgain).getByRole("button", { name: "适配全屏" }),
    );
    expect(
      within(lightboxAgain).getByRole("status", {
        name: "当前缩放 100%",
      }),
    ).toBeVisible();
    expect(
      lightboxAgain.querySelector<HTMLElement>('[style*="translate3d"]')?.style
        .transform,
    ).toBe("translate3d(0px, 0px, 0)");
    fireEvent.click(
      within(lightboxAgain).getByRole("button", { name: "关闭" }),
    );
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "画板预览" }),
      ).not.toBeInTheDocument(),
    );
    expect(document.documentElement.style.overflow).toBe("");
    expect(detailScroll.scrollTop).toBe(164);
    expect(
      within(dialog).getByRole("button", { name: /放大查看画板/ }),
    ).toHaveFocus();
    const minutesTab = within(dialog).getByRole("tab", { name: "纪要" });
    fireEvent.click(minutesTab);
    expect(minutesTab).toHaveAttribute("aria-selected", "true");
  }, 12000);

  it("renders rich Feishu minutes and jumps chapters in the transcript", async () => {
    const { dialog, summaryTab } = await openRichFeishuMinutes();
    const minutesTab = within(dialog).getByRole("tab", { name: "纪要" });
    fireEvent.click(minutesTab);
    expect(minutesTab).toHaveAttribute("aria-selected", "true");
    expect(
      within(dialog).getByText("飞书妙记 AI 生成，可能有误"),
    ).toBeVisible();
    expect(within(dialog).getByText("本集核心结论")).toBeVisible();
    expect(within(dialog).getByText("采用方案 A")).toBeVisible();
    expect(within(dialog).getByText("真正重要的是长期主义")).toBeVisible();
    expect(within(dialog).getByText("这句话强调节奏。")).toBeVisible();
    const keywordList = within(dialog).getByRole("list", { name: "关键词" });
    expect(within(keywordList).getByText("AI")).toBeVisible();
    expect(within(keywordList).getByText("产品")).toBeVisible();
    expect(
      within(dialog).getByRole("link", { name: "外部指南" }),
    ).toHaveAttribute("href", "https://example.com/guide");
    expect(
      within(dialog).getByRole("link", { name: "DOCX 格式指南" }),
    ).toHaveAttribute("href", "https://example.com/guides/docx-format");
    expect(
      within(dialog).getByRole("link", { name: "百分号链接" }),
    ).toHaveAttribute("href", "https://example.com/report?completion=50%25");
    expect(
      within(dialog).getByRole("link", {
        name: "https://example.com/safe-reference",
      }),
    ).toHaveAttribute("href", "https://example.com/safe-reference");
    expect(within(dialog).queryByText("飞书内部")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("本机地址")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("嵌套本机地址")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("嵌套飞书地址")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("obcn_secret")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("minute_token")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "关键词" }),
    ).not.toBeInTheDocument();

    await openTranscriptTab(dialog);
    const chapterNav = await within(dialog).findByText("章节 8", {
      selector: "summary",
    });
    expect(chapterNav).toBeVisible();
    const chapterDetails = chapterNav.closest("details");
    expect(chapterDetails).not.toBeNull();
    expect(chapterDetails).not.toHaveAttribute("open");
    fireEvent.click(chapterNav);
    expect(chapterDetails).toHaveAttribute("open");
    const chapterList = within(chapterDetails!).getByRole("list");
    expect(within(chapterList).getByText("章节 1")).toBeVisible();
    expect(within(chapterList).getByText("章节 8")).toBeVisible();
    const audio = dialog.querySelector("audio")!;
    const play = vi.fn().mockResolvedValue(undefined);
    const load = vi.fn();
    // Happy DOM dispatches canplay when src is assigned. The test drives
    // metadata and readiness explicitly, in browser order.
    Object.defineProperty(audio, "src", {
      configurable: true,
      get: () => audio.getAttribute("src") ?? "",
      set: (value: string) => {
        if (value === "") {
          audio.removeAttribute("src");
        } else {
          audio.setAttribute("src", value);
        }
      },
    });
    Object.defineProperties(audio, {
      load: { configurable: true, value: load },
      duration: { configurable: true, value: 180 },
      currentTime: { configurable: true, writable: true, value: 0 },
      paused: { configurable: true, value: true },
      play: { configurable: true, value: play },
    });
    fireEvent.click(
      within(dialog).getByRole("button", { name: /00:30\s+章节 2/ }),
    );
    // The chapter click arms the lazy audio source; metadata arrival applies
    // the chapter position before playback starts.
    expect(load).toHaveBeenCalledTimes(1);
    fireEvent.loadedMetadata(audio);
    fireEvent.canPlay(audio);
    expect(audio.currentTime).toBe(30);
    expect(play).toHaveBeenCalled();
    expect(
      within(dialog).getByRole("button", { name: "00:30 嘉宾：中段" }),
    ).toHaveAttribute("aria-current", "true");

    fireEvent.click(summaryTab);
    expect(summaryTab).toHaveAttribute("aria-selected", "true");
    expect(
      within(dialog).getByRole("img", { name: "飞书智能纪要画板" }),
    ).toBeVisible();
  }, 12000);

  it("keeps previous rich minutes during a slow replacement and locates text without audio", async () => {
    const waitingRun: ProcessingRun = {
      id: 249,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "waiting_external",
      current_step: "minutes_enrichment",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-09-03T08:00:00Z",
      updated_at: "2026-09-03T08:01:00Z",
    };
    const completedRun: ProcessingRun = {
      ...waitingRun,
      status: "completed",
      current_step: "",
      updated_at: "2026-09-03T08:05:00Z",
    };
    const previousArtifact: EpisodeArtifactSet = {
      id: 250,
      run_id: 248,
      episode_id: inboxItem.episode_id,
      pipeline_version: completedRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "1".repeat(64),
      minutes_summary_sha256: "2".repeat(64),
      transcript_sha256: "3".repeat(64),
      transcript_timeline_sha256: "4".repeat(64),
      notes_sha256: "",
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: false,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-09-03T07:00:00Z",
    };
    const replacementArtifact: EpisodeArtifactSet = {
      ...previousArtifact,
      id: 251,
      run_id: completedRun.id,
      created_at: "2026-09-03T08:05:00Z",
    };
    let rejectReplacement: (reason?: unknown) => void = () => undefined;
    apiMocks.listEpisodeRuns.mockResolvedValue([waitingRun]);
    apiMocks.getProcessingRun
      .mockResolvedValueOnce({
        run: waitingRun,
        current_artifact: previousArtifact,
        deliveries: [],
      })
      .mockResolvedValue({
        run: completedRun,
        current_artifact: replacementArtifact,
        deliveries: [],
      });
    apiMocks.getArtifactContent.mockImplementation(
      (artifactSetId: number, kind: string) => {
        if (kind === "transcript") {
          return Promise.resolve({
            kind,
            content: "# 逐字稿",
            sha256: previousArtifact.transcript_sha256,
            timeline_sha256: previousArtifact.transcript_timeline_sha256,
            chapters: [
              {
                order: 1,
                start_ms: 45_000,
                title: "中段章节",
                summary: "可定位",
              },
            ],
            segments: [
              { order: 1, speaker: "主持人", start_ms: 0, text: "开场" },
              { order: 2, speaker: "嘉宾", start_ms: 45_000, text: "中段" },
            ],
            media_available: false,
          });
        }
        if (artifactSetId === previousArtifact.id) {
          return Promise.resolve({
            kind,
            content: "# 上一成功纪要",
            sha256: previousArtifact.minutes_summary_sha256,
            media_available: false,
            chapters: [
              {
                order: 1,
                start_ms: 45_000,
                title: "中段章节",
                summary: "可定位",
              },
            ],
            decisions: ["继续观察"],
          });
        }
        return new Promise<ArtifactContent>((_, reject) => {
          rejectReplacement = reject;
        });
      },
    );

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.click(
      await within(dialog).findByRole("tab", { name: "转写，等待智能纪要" }),
    );
    expect(await within(dialog).findByText("上一成功纪要")).toBeVisible();
    expect(
      within(dialog).getByText(
        "等待飞书智能纪要",
      ),
    ).toBeVisible();
    expect(within(dialog).getByText("继续观察")).toBeVisible();
    expect(
      within(dialog).queryByRole("heading", { name: "金句时刻" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "关键词" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "智能章节" }),
    ).not.toBeInTheDocument();

    expect(
      await within(dialog).findByText(
        "正在读取纪要…",
        {},
        { timeout: 8000 },
      ),
    ).toBeVisible();
    expect(within(dialog).getByText("上一成功纪要")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("tab", { name: "Show Notes" }));
    expect(within(dialog).getByText("正文")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("tab", { name: "转写" }));
    expect(within(dialog).getByText("上一成功纪要")).toBeVisible();
    await act(async () => {
      rejectReplacement(new Error("纪要读取失败"));
    });
    expect(
      await within(dialog).findByRole("button", { name: "重试读取纪要" }),
    ).toBeVisible();
    expect(within(dialog).queryByText("正文")).toBeInTheDocument();
    await openTranscriptTab(dialog);
    fireEvent.click(await within(dialog).findByText("章节 1"));
    fireEvent.click(
      within(dialog).getByRole("button", { name: /00:45\s+中段章节/ }),
    );
    expect(
      await within(dialog).findByRole("tab", { name: "逐字稿" }),
    ).toHaveAttribute("aria-selected", "true");
    expect(
      within(dialog).getByText("音频不可用，逐字稿仍可阅读。"),
    ).toBeVisible();
    await waitFor(() =>
      expect(
        within(dialog).getByText("中段").closest("[aria-current='true']"),
      ).toBeTruthy(),
    );
  }, 12000);

  it("hides empty optional minutes sections and keeps first-run progress without a draft", async () => {
    const completedRun: ProcessingRun = {
      id: 260,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-09-03T08:00:00Z",
      updated_at: "2026-09-03T08:05:00Z",
    };
    const artifact: EpisodeArtifactSet = {
      id: 261,
      run_id: completedRun.id,
      episode_id: inboxItem.episode_id,
      pipeline_version: completedRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "1".repeat(64),
      minutes_summary_sha256: "2".repeat(64),
      transcript_sha256: "3".repeat(64),
      transcript_timeline_sha256: "4".repeat(64),
      notes_sha256: "",
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: false,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-09-03T08:05:00Z",
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: completedRun,
      current_artifact: artifact,
      deliveries: [],
    });
    apiMocks.getArtifactContent.mockImplementation(
      (_id: number, kind: string) =>
        Promise.resolve(
          kind === "minutes_summary"
            ? {
                kind,
                content: "# 纪要\n\n只有总结",
                sha256: artifact.minutes_summary_sha256,
                media_available: false,
              }
            : {
                kind,
                content: "# 逐字稿",
                sha256: artifact.transcript_sha256,
                timeline_sha256: artifact.transcript_timeline_sha256,
                segments: [
                  { order: 1, speaker: "主持人", start_ms: 0, text: "开场" },
                ],
                media_available: false,
              },
        ),
    );
    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));
    expect(
      within(dialog).queryByRole("tab", { name: "总结" }),
    ).not.toBeInTheDocument();
    expect(within(dialog).getByRole("tab", { name: "纪要" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(
      await within(dialog).findByRole("heading", { name: "单集纪要" }),
    ).toBeVisible();
    expect(within(dialog).getByText("只有总结")).toBeVisible();
    expect(
      within(dialog).queryByRole("heading", { name: "关键决策" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "金句时刻" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "相关链接" }),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByLabelText("关键词")).not.toBeInTheDocument();
  });

  it("shows first-run progress without a draft and failed resync with the previous version", async () => {
    const waitingRun: ProcessingRun = {
      id: 270,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "waiting_external",
      current_step: "minutes_enrichment",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-09-03T08:00:00Z",
      updated_at: "2026-09-03T08:01:00Z",
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([waitingRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: waitingRun,
      deliveries: [],
    });
    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.click(
      await within(dialog).findByRole("tab", { name: "转写，等待智能纪要" }),
    );
    expect(
      (await within(dialog).findAllByText("等待飞书智能纪要")).length,
    ).toBeGreaterThan(0);
    expect(within(dialog).getByRole("button", { name: "运行日志" })).toHaveAttribute("aria-expanded", "false");
    expect(within(dialog).queryByText("完整纪要")).not.toBeInTheDocument();
  });

  it("keeps the previous minutes readable after enrichment failure and offers resync", async () => {
    const focusItem: ConsumptionItem = { ...inboxItem, queue_state: "focus" };
    mockSingleFocusItem(focusItem);
    const failedRun: ProcessingRun = {
      id: 280,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "failed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_code: "minutes_enrichment_timeout",
      error_message:
        "Feishu intelligent minutes did not become complete before the wait ended",
      error_retryable: false,
      created_at: "2026-09-03T08:00:00Z",
      updated_at: "2026-09-03T08:40:00Z",
    };
    const previousArtifact: EpisodeArtifactSet = {
      id: 281,
      run_id: 279,
      episode_id: inboxItem.episode_id,
      pipeline_version: failedRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "1".repeat(64),
      minutes_summary_sha256: "2".repeat(64),
      transcript_sha256: "3".repeat(64),
      transcript_timeline_sha256: "4".repeat(64),
      notes_sha256: "",
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: false,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-09-03T07:00:00Z",
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: failedRun,
      current_artifact: previousArtifact,
      deliveries: [],
      action_suggestion: "可重新同步同一条妙记，不会重复上传音频或新建妙记。",
    });
    const retryResult = {
      run: { ...failedRun, id: 282, status: "queued" },
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    };
    let resolveRetry: (result: typeof retryResult) => void = () => undefined;
    apiMocks.retryProcessing.mockReturnValue(
      new Promise((resolve) => {
        resolveRetry = resolve;
      }),
    );
    apiMocks.getArtifactContent.mockResolvedValue({
      kind: "minutes_summary",
      content: "# 纪要\n\n上一成功纪要",
      sha256: previousArtifact.minutes_summary_sha256,
      media_available: false,
    });
    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.click(
      await within(dialog).findByRole("tab", {
        name: "转写，智能纪要同步失败",
      }),
    );
    expect(await within(dialog).findByText("上一成功纪要")).toBeVisible();
    expect(
      within(dialog).getAllByText("智能纪要同步失败").length,
    ).toBeGreaterThan(0);
    fireEvent.click(
      within(dialog).getAllByRole("button", { name: "重新同步" })[0],
    );
    expect(within(dialog).getByText("正在重新同步智能纪要")).toBeVisible();
    expect(
      within(dialog).getByText(
        "正在续取同一条妙记，不会重新上传音频或创建妙记。",
      ),
    ).toBeVisible();
    await waitFor(() =>
      expect(apiMocks.retryProcessing).toHaveBeenCalledWith(failedRun.id),
    );
    await act(async () => {
      resolveRetry(retryResult);
    });
  });

  it("queues missing audio from the transcript and confirms success after re-entry", async () => {
    const completedRun: ProcessingRun = {
      id: 101,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-08-29T08:00:00Z",
      updated_at: "2026-08-29T08:05:00Z",
    };
    const nativeArtifact: EpisodeArtifactSet = {
      id: 102,
      run_id: completedRun.id,
      episode_id: inboxItem.episode_id,
      pipeline_version: completedRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "1".repeat(64),
      minutes_summary_sha256: "2".repeat(64),
      transcript_sha256: "3".repeat(64),
      transcript_timeline_sha256: "4".repeat(64),
      notes_sha256: "",
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: false,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-08-29T08:05:00Z",
    };
    const initialRecovery: AudioRecoverySummary = {
      recoverable: true,
      can_retry: false,
    };
    const queuedResponse: AudioRecoverySummary = {
      recoverable: true,
      status: "queued",
      can_retry: false,
    };
    let mediaAvailable = false;
    let backendRecovery = initialRecovery;
    apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: completedRun,
      current_artifact: nativeArtifact,
      deliveries: [],
    } satisfies ProcessingRunDetail);
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string): Promise<ArtifactContent> =>
        Promise.resolve(
          kind === "minutes_summary"
            ? {
                kind: "minutes_summary",
                content: "# 妙记原生纪要",
                sha256: nativeArtifact.minutes_summary_sha256!,
                media_available: false,
              }
            : {
                kind: "transcript",
                content: "# 可持续阅读的逐字稿",
                sha256: nativeArtifact.transcript_sha256,
                timeline_sha256: nativeArtifact.transcript_timeline_sha256,
                segments: [
                  {
                    order: 1,
                    speaker: "主持人",
                    start_ms: 0,
                    text: "恢复期间正文仍在这里。",
                  },
                ],
                media_available: mediaAvailable,
                audio_recovery: backendRecovery,
              },
        ),
    );
    apiMocks.recoverAudio.mockImplementation(async () => {
      // The write acknowledges a queued task. The following transcript read
      // observes the fake worker's durable completion.
      backendRecovery = {
        recoverable: true,
        status: "completed",
        can_retry: false,
      };
      mediaAvailable = true;
      return {
        artifact_set_id: nativeArtifact.id,
        audio_recovery: queuedResponse,
        queued: true,
        reused: false,
        already_available: false,
      };
    });

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));
    fireEvent.click(await within(dialog).findByRole("tab", { name: "逐字稿" }));

    expect(
      await within(dialog).findByRole("button", { name: "恢复音频" }),
    ).toBeEnabled();
    expect(within(dialog).getByText("恢复期间正文仍在这里。")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("button", { name: "恢复音频" }));

    await waitFor(() =>
      expect(apiMocks.recoverAudio).toHaveBeenCalledWith(nativeArtifact.id),
    );
    // The verified read flips media availability; the armed player replaces
    // the old availability caption.
    await waitFor(() =>
      expect(dialog.querySelector("audio")).not.toBeNull(),
    );
    expect(
      within(dialog).queryByRole("button", { name: "恢复音频" }),
    ).not.toBeInTheDocument();
    expect(within(dialog).getByText("恢复期间正文仍在这里。")).toBeVisible();

    fireEvent.click(
      within(dialog).getByRole("button", { name: "返回列表" }),
    );
    await waitFor(() =>
      expect(screen.queryByRole("main", { name: "可处理单集" })).toBeNull(),
    );
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const reopened = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(await within(reopened).findByRole("tab", { name: "转写" }));
    fireEvent.click(
      await within(reopened).findByRole("tab", { name: "逐字稿" }),
    );
    await waitFor(() =>
      expect(reopened.querySelector("audio")).not.toBeNull(),
    );
    expect(
      within(reopened).queryByRole("button", { name: "恢复音频" }),
    ).not.toBeInTheDocument();
  });

  it("lets a Focus user re-transcribe a completed legacy artifact", async () => {
    const focusItem: ConsumptionItem = {
      ...inboxItem,
      queue_state: "focus",
    };
    const legacyRun: ProcessingRun = {
      id: 89,
      episode_id: focusItem.episode_id,
      pipeline_version: "focus-processing-v1",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-08-28T08:00:00Z",
      updated_at: "2026-08-28T08:05:00Z",
    };
    const legacyArtifact: EpisodeArtifactSet = {
      id: 90,
      run_id: legacyRun.id,
      episode_id: focusItem.episode_id,
      pipeline_version: legacyRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "5".repeat(64),
      transcript_sha256: "6".repeat(64),
      notes_sha256: "7".repeat(64),
      capabilities: {
        minutes_summary: false,
        transcript: true,
        structured_timeline: false,
        matching_audio: false,
        legacy_episode_notes: true,
      },
      is_current: true,
      created_at: "2026-08-28T08:05:00Z",
    };
    const pendingRun: ProcessingRun = {
      ...legacyRun,
      id: 91,
      pipeline_version: "focus-processing-v2",
      status: "queued",
      current_step: "transcription",
      created_at: "2026-08-29T10:00:00Z",
      updated_at: "2026-08-29T10:00:00Z",
    };
    apiMocks.listQueue.mockImplementation(
      async (queue: ConsumptionQueue): Promise<ConsumptionQueuePayload> => ({
        queue_state: queue,
        revision: 1,
        items: queue === "focus" ? [focusItem] : [],
        has_more: false,
      }),
    );
    apiMocks.getItem.mockResolvedValue(focusItem);
    apiMocks.listEpisodeRuns.mockResolvedValue([legacyRun]);
    apiMocks.getProcessingRun
      .mockResolvedValueOnce({
        run: legacyRun,
        current_artifact: legacyArtifact,
        deliveries: [],
      } satisfies ProcessingRunDetail)
      .mockResolvedValue({
        run: pendingRun,
        current_artifact: legacyArtifact,
        deliveries: [],
      } satisfies ProcessingRunDetail);
    apiMocks.startProcessing.mockResolvedValue({
      run: pendingRun,
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    });
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string) =>
        Promise.resolve({
          kind,
          content: kind === "episode_notes" ? "# 旧版纪要" : "# 旧版逐字稿",
          sha256:
            kind === "episode_notes"
              ? legacyArtifact.notes_sha256
              : legacyArtifact.transcript_sha256,
          media_available: false,
        }),
    );

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));

    fireEvent.click(await within(dialog).findByRole("button", { name: "运行日志" }));
    expect(
      await within(dialog).findByRole("button", { name: "重新转写" }),
    ).toBeEnabled();
    fireEvent.click(within(dialog).getByRole("button", { name: "重新转写" }));

    await waitFor(() =>
      expect(apiMocks.startProcessing).toHaveBeenCalledWith(
        focusItem.episode_id,
      ),
    );
    await waitFor(() =>
      expect(apiMocks.getProcessingRun).toHaveBeenCalledWith(pendingRun.id),
    );
    expect(
      within(dialog).queryByRole("button", { name: "重新转写" }),
    ).not.toBeInTheDocument();
  });

  it("starts v2 from the top-level action when a terminal legacy run has no artifact", async () => {
    const focusItem: ConsumptionItem = {
      ...inboxItem,
      queue_state: "focus",
    };
    const legacyRun: ProcessingRun = {
      id: 93,
      episode_id: focusItem.episode_id,
      pipeline_version: "focus-processing-v1",
      trigger_source: "manual",
      status: "failed",
      current_step: "episode_notes",
      attempt_count: 1,
      max_attempts: 3,
      error_code: "RUNTIME_UNAVAILABLE",
      error_message: "旧版加工失败",
      error_retryable: true,
      created_at: "2026-08-29T08:00:00Z",
      updated_at: "2026-08-29T08:05:00Z",
    };
    const pendingRun: ProcessingRun = {
      ...legacyRun,
      id: 95,
      pipeline_version: "focus-processing-v2",
      status: "queued",
      current_step: "transcription",
      error_code: undefined,
      error_message: undefined,
      error_retryable: false,
      created_at: "2026-08-29T10:00:00Z",
      updated_at: "2026-08-29T10:00:00Z",
    };
    const startResult = {
      run: pendingRun,
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    };
    let resolveStart: (result: typeof startResult) => void = () => undefined;
    apiMocks.listQueue.mockImplementation(
      async (queue: ConsumptionQueue): Promise<ConsumptionQueuePayload> => ({
        queue_state: queue,
        revision: 1,
        items: queue === "focus" ? [focusItem] : [],
        has_more: false,
      }),
    );
    apiMocks.getItem.mockResolvedValue(focusItem);
    apiMocks.listEpisodeRuns.mockResolvedValue([legacyRun]);
    apiMocks.getProcessingRun
      .mockResolvedValueOnce({
        run: legacyRun,
        deliveries: [],
      } satisfies ProcessingRunDetail)
      .mockResolvedValue({
        run: pendingRun,
        deliveries: [],
      } satisfies ProcessingRunDetail);
    apiMocks.startProcessing.mockReturnValue(
      new Promise<typeof startResult>((resolve) => {
        resolveStart = resolve;
      }),
    );
    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(
      await within(dialog).findByRole("tab", { name: "转写，转写失败" }),
    );

    const actions = await within(dialog).findAllByRole("button", {
      name: "重新转写",
    });
    expect(actions).toHaveLength(1);
    expect(
      within(dialog).queryByRole("button", { name: "重试" }),
    ).not.toBeInTheDocument();
    fireEvent.click(actions[0]);

    await waitFor(() =>
      expect(apiMocks.startProcessing).toHaveBeenCalledWith(
        focusItem.episode_id,
      ),
    );
    expect(actions[0]).toBeDisabled();
    expect(within(dialog).getByText("正在重试转写")).toBeVisible();
    expect(apiMocks.retryProcessing).not.toHaveBeenCalled();
    await act(async () => {
      resolveStart(startResult);
    });
    await waitFor(() =>
      expect(apiMocks.getProcessingRun).toHaveBeenCalledWith(pendingRun.id),
    );
  });

  it("blocks legacy restart while an external result remains unknown", async () => {
    const focusItem: ConsumptionItem = {
      ...inboxItem,
      queue_state: "focus",
    };
    const unknownRun: ProcessingRun = {
      id: 96,
      episode_id: focusItem.episode_id,
      pipeline_version: "focus-processing-v1",
      trigger_source: "manual",
      status: "cancelled",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_code: "cancelled_external_result_unknown",
      error_message:
        "已取消本机加工；飞书端任务可能继续，已创建的远端资源会保留。",
      error_retryable: false,
      created_at: "2026-08-29T08:00:00Z",
      updated_at: "2026-08-29T08:05:00Z",
    };
    const legacyArtifact: EpisodeArtifactSet = {
      id: 97,
      run_id: 95,
      episode_id: focusItem.episode_id,
      pipeline_version: unknownRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "c".repeat(64),
      transcript_sha256: "d".repeat(64),
      notes_sha256: "e".repeat(64),
      capabilities: {
        minutes_summary: false,
        transcript: true,
        structured_timeline: false,
        matching_audio: false,
        legacy_episode_notes: true,
      },
      is_current: true,
      created_at: "2026-08-28T08:05:00Z",
    };
    apiMocks.listQueue.mockImplementation(
      async (queue: ConsumptionQueue): Promise<ConsumptionQueuePayload> => ({
        queue_state: queue,
        revision: 1,
        items: queue === "focus" ? [focusItem] : [],
        has_more: false,
      }),
    );
    apiMocks.getItem.mockResolvedValue(focusItem);
    apiMocks.listEpisodeRuns.mockResolvedValue([unknownRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: unknownRun,
      current_artifact: legacyArtifact,
      deliveries: [],
      action_suggestion:
        "请先在飞书确认转写是否仍在继续或远端资源是否已创建；确认前不可重新加工。",
    } satisfies ProcessingRunDetail);

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(
      await within(dialog).findByRole("tab", { name: "转写，已取消" }),
    );

    expect(
      await within(dialog).findAllByText(
        "请先在飞书确认转写是否仍在继续或远端资源是否已创建；确认前不可重新加工。",
      ),
    ).not.toHaveLength(0);
    expect(
      within(dialog).queryByRole("button", { name: "重新转写" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "重试" }),
    ).not.toBeInTheDocument();
    expect(apiMocks.startProcessing).not.toHaveBeenCalled();
    expect(apiMocks.retryProcessing).not.toHaveBeenCalled();
  });

  it("keeps a legacy previous success readable when the new run fails", async () => {
    const failedRun: ProcessingRun = {
      id: 91,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "failed",
      current_step: "transcription",
      attempt_count: 1,
      max_attempts: 3,
      error_code: "TRANSCRIPT_TIMELINE_INVALID",
      error_message: "妙记逐字稿时间轴格式无法解析",
      error_retryable: false,
      created_at: "2026-08-29T09:00:00Z",
      updated_at: "2026-08-29T09:05:00Z",
    };
    const legacyArtifact: EpisodeArtifactSet = {
      id: 92,
      run_id: 90,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v1",
      manifest_path: "manifest.json",
      manifest_sha256: "5".repeat(64),
      transcript_sha256: "6".repeat(64),
      notes_sha256: "7".repeat(64),
      capabilities: {
        minutes_summary: false,
        transcript: true,
        structured_timeline: false,
        matching_audio: false,
        legacy_episode_notes: true,
      },
      is_current: true,
      created_at: "2026-08-28T08:00:00Z",
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: failedRun,
      current_artifact: legacyArtifact,
      deliveries: [],
      action_suggestion: "检查妙记格式后重试。",
    } satisfies ProcessingRunDetail);
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string) =>
        Promise.resolve({
          kind,
          content:
            kind === "episode_notes"
              ? "# 仍可阅读的旧版纪要"
              : "# 仍可阅读的旧版逐字稿",
          sha256:
            kind === "episode_notes"
              ? legacyArtifact.notes_sha256
              : legacyArtifact.transcript_sha256,
          media_available: false,
        }),
    );

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(
      await within(dialog).findByRole("tab", { name: "转写，转写失败" }),
    );

    expect(
      within(dialog).queryByText("智能纪要同步失败"),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByText("上一成功版本")).not.toBeInTheDocument();
    expect(
      within(dialog).getByText(
        "这是旧版纪要；重新转写后可获得妙记纪要和同步逐字稿。",
      ),
    ).toBeVisible();
    expect(
      await within(dialog).findByRole("heading", {
        name: "仍可阅读的旧版纪要",
      }),
    ).toBeVisible();
  });

  it("keeps the transcription shell stable while processing detail is slow", async () => {
    const completedRun: ProcessingRun = {
      id: 101,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-08-29T10:00:00Z",
      updated_at: "2026-08-29T10:05:00Z",
    };
    const nativeArtifact: EpisodeArtifactSet = {
      id: 102,
      run_id: completedRun.id,
      episode_id: inboxItem.episode_id,
      pipeline_version: completedRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "8".repeat(64),
      minutes_summary_sha256: "9".repeat(64),
      transcript_sha256: "a".repeat(64),
      transcript_timeline_sha256: "b".repeat(64),
      notes_sha256: "",
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: false,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-08-29T10:05:00Z",
    };
    let resolveDetail: (detail: ProcessingRunDetail) => void = () => undefined;
    apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
    apiMocks.getProcessingRun.mockReturnValue(
      new Promise<ProcessingRunDetail>((resolve) => {
        resolveDetail = resolve;
      }),
    );
    apiMocks.getArtifactContent.mockResolvedValue({
      kind: "minutes_summary",
      content: "# 慢请求完成后的纪要",
      sha256: nativeArtifact.minutes_summary_sha256,
      media_available: false,
    });

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));
    expect(within(dialog).queryByText("自动加工")).not.toBeInTheDocument();
    expect(within(dialog).getByText("正在读取转写内容")).toBeVisible();
    expect(
      within(dialog).queryByRole("tab", { name: "纪要" }),
    ).not.toBeInTheDocument();

    await act(async () => {
      resolveDetail({
        run: completedRun,
        current_artifact: nativeArtifact,
        deliveries: [],
      });
    });
    expect(
      await within(dialog).findByRole("heading", {
        name: "慢请求完成后的纪要",
      }),
    ).toBeVisible();
  });
});
