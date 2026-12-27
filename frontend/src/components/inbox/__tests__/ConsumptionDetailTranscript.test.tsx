import type { ArtifactContent, EpisodeArtifactSet, ProcessingRun } from "@/types/processing";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { parseEpisodeRoute } from "@/lib/navigation";
import {
  render,
  apiMocks,
  item,
  expectBefore,
  renderDetail,
  resetMocks,
} from "./fixtures/ConsumptionDetailPanel";
import ConsumptionDetailPanel from "../ConsumptionDetailPanel";

describe("ConsumptionDetailPanel", () => {
  beforeEach(resetMocks);

  describe("transcript artifact switcher flow", () => {
    const focusRun: ProcessingRun = {
      id: 301,
      episode_id: item.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-09-05T10:00:00Z",
      updated_at: "2026-09-05T10:05:00Z",
    };

    const nativeArtifact: EpisodeArtifactSet = {
      id: 301,
      run_id: focusRun.id,
      episode_id: item.episode_id,
      pipeline_version: focusRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "a".repeat(64),
      minutes_summary_sha256: "b".repeat(64),
      transcript_sha256: "c".repeat(64),
      notes_sha256: "",
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: true,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-09-05T10:05:00Z",
    };

    const visualMinutesContent: ArtifactContent = {
      kind: "minutes_summary",
      content: "# 纪要\n\n正文锚点",
      sha256: nativeArtifact.minutes_summary_sha256 ?? "",
      media_available: false,
      whiteboard: {
        media_id: "whiteboard",
        media_type: "image/png",
        width: 320,
        height: 180,
        sha256: "d".repeat(64),
        alt: "总结画板",
      },
      visual_items: [
        {
          type: "whiteboard",
          media_id: "whiteboard",
          media_type: "image/png",
          width: 320,
          height: 180,
          sha256: "d".repeat(64),
          alt: "总结画板",
        },
        {
          type: "image",
          media_id: "image-1",
          media_type: "image/png",
          width: 240,
          height: 135,
          sha256: "e".repeat(64),
          alt: "正文插图",
        },
      ],
      inline_images: [
        {
          media_id: "image-1",
          section: "body",
          anchor_text: "正文锚点",
          anchor_occurrence: 1,
        },
      ],
    };

    const plainMinutesContent: ArtifactContent = {
      kind: "minutes_summary",
      content: "# 纪要\n\n正文锚点",
      sha256: nativeArtifact.minutes_summary_sha256 ?? "",
      media_available: false,
      visual_items: [
        {
          type: "image",
          media_id: "image-1",
          media_type: "image/png",
          width: 240,
          height: 135,
          sha256: "e".repeat(64),
          alt: "正文插图",
        },
      ],
      inline_images: [
        { media_id: "image-1", anchor_text: "正文锚点", anchor_occurrence: 1 },
      ],
    };

    const transcriptContent: ArtifactContent = {
      kind: "transcript",
      content: "# 妙记逐字稿",
      sha256: nativeArtifact.transcript_sha256,
      media_available: true,
      segments: [
        { order: 1, speaker: "主持人", start_ms: 0, text: "逐字稿正文" },
      ],
    };

    function mockTranscriptFlow(
      currentArtifact: EpisodeArtifactSet = nativeArtifact,
      run: ProcessingRun = focusRun,
      minutes: ArtifactContent = visualMinutesContent,
    ) {
      apiMocks.listEpisodeRuns.mockResolvedValue([run]);
      apiMocks.getRun.mockResolvedValue({
        run,
        current_artifact: currentArtifact,
        deliveries: [],
      });
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) =>
          Promise.resolve(kind === "transcript" ? transcriptContent : minutes),
      );
    }

    it("keeps the list address intact when transcript data finishes after leaving", async () => {
      window.history.replaceState({}, "", "/episodes/201?tab=transcript");
      mockTranscriptFlow();
      let resolveRuns!: (runs: ProcessingRun[]) => void;
      apiMocks.listEpisodeRuns.mockImplementation(() => new Promise((resolve) => { resolveRuns = resolve; }));
      const props = {
        item,
        isQueueBusy: false,
        onClose: vi.fn(),
        onItemChange: vi.fn(),
        onMove: vi.fn(),
        routeState: parseEpisodeRoute("/episodes/201?tab=transcript"),
      };
      const view = render(<ConsumptionDetailPanel {...props} />);
      await waitFor(() => expect(apiMocks.listEpisodeRuns).toHaveBeenCalled());
      window.history.replaceState({}, "", "/discovery?filter=unread");
      view.rerender(<ConsumptionDetailPanel {...props} leaving />);
      await act(async () => { resolveRuns([focusRun]); });
      await waitFor(() => expect(apiMocks.getRun).toHaveBeenCalled());
      await waitFor(() => expect(apiMocks.getArtifactContent).toHaveBeenCalled());
      await act(async () => {
        await apiMocks.getArtifactContent.mock.results[0].value;
      });
      expect(window.location.pathname + window.location.search).toBe("/discovery?filter=unread");
    });

    async function openTranscriptArea() {
      const dialog = screen.getByRole("main", { name: item.episode_title });
      fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));
      return dialog;
    }

    it.each([1280, 390])(
      "keeps the switcher subordinate to the main tabs with stable content ownership at %ipx",
      async (viewportWidth) => {
        const previousWidth = window.innerWidth;
        Object.defineProperty(window, "innerWidth", {
          configurable: true,
          value: viewportWidth,
        });
        window.dispatchEvent(new Event("resize"));
        mockTranscriptFlow();
        const view = render(
          <ConsumptionDetailPanel
            item={item}
            isQueueBusy={false}
            onClose={vi.fn()}
            onItemChange={vi.fn()}
            onMove={vi.fn()}
          />,
        );

        try {
          const dialog = await openTranscriptArea();

          const mainTablist = within(dialog).getByRole("tablist", {
            name: "单集详情内容",
          });
          const subTablist = within(dialog).getByRole("tablist", {
            name: "转写产物",
          });
          expect(within(mainTablist).getByRole("tab", { name: "转写" })).toBeVisible();
          expect(await within(dialog).findByText("飞书智能纪要")).toBeVisible();
          expect(within(dialog).queryByText("上一成功版本")).not.toBeInTheDocument();

          const subTabs = within(subTablist).getAllByRole("tab");
          expect(subTabs.map((tab) => tab.textContent)).toEqual([
            "总结",
            "纪要",
            "逐字稿",
          ]);
          const summaryTab = subTabs[0];
          await waitFor(() =>
            expect(summaryTab).toHaveAttribute("aria-selected", "true"),
          );
          expect(
            await within(dialog).findByRole("img", { name: "总结画板" }),
          ).toBeVisible();
          expect(
            within(dialog).queryByRole("img", { name: "正文插图" }),
          ).not.toBeInTheDocument();

          fireEvent.click(within(dialog).getByRole("tab", { name: "纪要" }));
          expect(
            await within(dialog).findByRole("img", { name: "正文插图" }),
          ).toBeVisible();
          expect(within(dialog).getByText("正文锚点")).toBeVisible();
          expect(
            within(dialog).queryByRole("img", { name: "总结画板" }),
          ).not.toBeInTheDocument();

          fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));
          // Normal completion is quiet: the tab names the product, the armed
          // player expresses audio availability, and the body leads.
          expect(
            await within(dialog).findByText("逐字稿正文"),
          ).toBeVisible();
          expect(
            within(dialog).queryByText(/逐字稿 · \d+ 段/),
          ).not.toBeInTheDocument();
          expect(
            within(dialog).queryByText("音频可用"),
          ).not.toBeInTheDocument();
          expect(
            within(dialog).getByRole("button", { name: "播放音频" }),
          ).toBeEnabled();
          expect(
            within(dialog).queryByText(/暂时显示上一成功内容/),
          ).not.toBeInTheDocument();

          // The toolbar keeps logs collapsed until requested.
          const toggle = within(dialog).getByRole("button", {name: "运行日志"});
          expect(toggle).toHaveAttribute("aria-expanded", "false");
          expectBefore(toggle, within(dialog).getByText("逐字稿正文"));
          fireEvent.click(toggle);
          const diagnostics = within(dialog).getByRole("region", {name: "运行日志"});
          expect(within(diagnostics).getByRole("list")).toBeVisible();
        } finally {
          view.unmount();
          Object.defineProperty(window, "innerWidth", {
            configurable: true,
            value: previousWidth,
          });
          window.dispatchEvent(new Event("resize"));
        }
      },
    );

    it("marks updating products, keeps the previous version readable, and never auto-switches after user selection", async () => {
      const updatingRun: ProcessingRun = {
        ...focusRun,
        id: 311,
        status: "waiting_external",
        current_step: "transcription",
      };
      const nextRun: ProcessingRun = { ...focusRun, id: 312 };
      const nextArtifact: EpisodeArtifactSet = {
        ...nativeArtifact,
        id: 312,
        run_id: nextRun.id,
        created_at: "2026-09-05T11:05:00Z",
      };
      const nextMinutes: ArtifactContent = {
        ...visualMinutesContent,
        content: "# 新版纪要\n\n新版正文锚点",
      };
      const nextTranscript: ArtifactContent = {
        ...transcriptContent,
        segments: [
          { order: 1, speaker: "主持人", start_ms: 0, text: "新版逐字稿正文" },
        ],
      };
      const previousTranscript = Promise.withResolvers<ArtifactContent>();
      apiMocks.listEpisodeRuns
        .mockResolvedValueOnce([updatingRun])
        .mockResolvedValue([nextRun]);
      apiMocks.getRun
        .mockResolvedValueOnce({
          run: updatingRun,
          current_artifact: nativeArtifact,
          deliveries: [],
        })
        .mockResolvedValue({
          run: nextRun,
          current_artifact: nextArtifact,
          deliveries: [],
        });
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) => {
          const isNew = _artifactSetId === nextArtifact.id;
          if (kind === "transcript") {
            return isNew ? Promise.resolve(nextTranscript) : previousTranscript.promise;
          }
          return Promise.resolve(isNew ? nextMinutes : visualMinutesContent);
        },
      );

      // findBy / waitFor 也用 setInterval 重查。手动推进轮询时，用 act 完成读取和渲染。
      vi.useFakeTimers();
      try {
        await act(async () => {
          renderDetail();
        });
        const dialog = screen.getByRole("main", { name: item.episode_title });
        await act(async () => {
          fireEvent.click(within(dialog).getByRole("tab", { name: "转写，等待妙记" }));
        });
        const minutesTab = within(dialog).getByRole("tab", { name: "纪要" });
        fireEvent.click(minutesTab);
        expect(within(dialog).getByText("正文锚点")).toBeVisible();
        expect(
          within(dialog).getByText("正在更新"),
        ).toBeVisible();
        expect(minutesTab.querySelector('[data-state="working"]')).toBeNull();
        expect(
          within(dialog).getByText("纪要，正在更新"),
        ).toBeVisible();

        fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));
        expect(apiMocks.getArtifactContent).toHaveBeenCalledWith(
          nativeArtifact.id,
          "transcript",
        );
        await act(async () => {
          previousTranscript.resolve(transcriptContent);
        });
        expect(within(dialog).getByText("逐字稿正文")).toBeVisible();
        expect(apiMocks.getRun).toHaveBeenCalledTimes(1);

        await act(async () => {
          await vi.advanceTimersByTimeAsync(4000);
        });
        expect(apiMocks.getRun).toHaveBeenNthCalledWith(2, nextRun.id);
        expect(within(dialog).getByText("新版逐字稿正文")).toBeVisible();
        expect(
          within(dialog).getByRole("tab", { name: "逐字稿" }),
        ).toHaveAttribute("aria-selected", "true");
        expect(
          within(dialog).queryByText("正在更新"),
        ).not.toBeInTheDocument();
        expect(within(dialog).getByText("纪要，已可用")).toBeVisible();
        expect(
          within(dialog).getByRole("status", { name: "转写产物状态" }),
        ).toHaveTextContent("逐字稿，已可用");
      } finally {
        vi.useRealTimers();
      }
    });

    it("keeps expected products visible with stable processing states on a first run", async () => {
      const queuedRun: ProcessingRun = {
        ...focusRun,
        id: 321,
        status: "queued",
        current_step: "transcription",
      };
      apiMocks.getRun.mockResolvedValue({ run: queuedRun, deliveries: [] });
      apiMocks.startProcessing.mockResolvedValue({
        run: queuedRun,
        reused_active: false,
        reused_successful: false,
        preparing_audio: false,
      });
      renderDetail();

      // Opening the transcript tab never starts processing by itself.
      const dialog = await openTranscriptArea();
      expect(
        await within(dialog).findByText("尚未转写"),
      ).toBeVisible();
      fireEvent.click(
        within(dialog).getByRole("button", { name: "转写" }),
      );
      await waitFor(() =>
        expect(apiMocks.startProcessing).toHaveBeenCalledWith(item.episode_id),
      );
      const subTablist = await within(dialog).findByRole("tablist", {
        name: "转写产物",
      });
      const subTabs = within(subTablist).getAllByRole("tab");
      expect(subTabs.map((tab) => tab.textContent)).toEqual([
        "总结",
        "纪要",
        "逐字稿",
      ]);
      for (const tab of subTabs) {
        expect(tab.querySelector('[data-state="working"]')).toBeNull();
      }
      expect(
        within(dialog).getByText("总结，生成中"),
      ).toBeVisible();
      expect(
        within(dialog).queryByText("正在读取纪要…"),
      ).not.toBeInTheDocument();

      for (const tab of subTabs) {
        fireEvent.click(tab);
        expect(within(dialog).getByText("转写已排队")).toBeVisible();
      }
    });

    it("isolates a read failure to its own view and keeps the existing retry", async () => {
      let transcriptReads = 0;
      mockTranscriptFlow();
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) => {
          if (kind === "transcript") {
            transcriptReads += 1;
            return transcriptReads === 1
              ? Promise.reject(new Error("逐字稿暂时打不开"))
              : Promise.resolve(transcriptContent);
          }
          return Promise.resolve(visualMinutesContent);
        },
      );
      renderDetail();
      const dialog = await openTranscriptArea();

      fireEvent.click(await within(dialog).findByRole("tab", { name: "纪要" }));
      expect(await within(dialog).findByText("正文锚点")).toBeVisible();
      fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));
      expect(
        await within(dialog).findByText("暂时无法读取逐字稿，请重试。"),
      ).toBeVisible();
      expect(
        within(dialog).getByRole("button", { name: "重试读取逐字稿" }),
      ).toBeEnabled();
      expect(
        within(dialog).getByText("逐字稿，读取失败", {
          selector: '[id^="processing-artifact-tab-state-"]',
        }),
      ).toBeVisible();
      expect(
        within(dialog).getByRole("status", { name: "转写产物状态" }),
      ).toHaveTextContent("逐字稿，读取失败");

      fireEvent.click(
        within(dialog).getByRole("button", { name: "重试读取逐字稿" }),
      );
      expect(await within(dialog).findByText("逐字稿正文")).toBeVisible();
      expect(
        within(dialog).queryByText("暂时无法读取逐字稿，请重试。"),
      ).not.toBeInTheDocument();

      fireEvent.click(within(dialog).getByRole("tab", { name: "纪要" }));
      expect(await within(dialog).findByText("正文锚点")).toBeVisible();
    });

    it("keeps the summary entry during slow reads and hides it only after confirming no managed visuals", async () => {
      mockTranscriptFlow();
      let resolveMinutes!: (content: ArtifactContent) => void;
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) =>
          kind === "transcript"
            ? Promise.resolve(transcriptContent)
            : new Promise<ArtifactContent>((resolve) => {
                resolveMinutes = resolve;
              }),
      );
      renderDetail();
      const dialog = await openTranscriptArea();

      const summaryTab = await within(dialog).findByRole("tab", {
        name: "总结",
      });
      expect(within(dialog).getByText("正在读取纪要…")).toBeVisible();
      fireEvent.click(summaryTab);
      expect(
        within(dialog).getByRole("tabpanel", { name: "总结" }),
      ).toBeVisible();

      await act(async () => {
        resolveMinutes(plainMinutesContent);
      });
      expect(
        await within(dialog).findByText(
          "本版本没有受管画板或图片，视觉总结不存在，已切换到纪要。",
        ),
      ).toBeVisible();
      expect(
        within(dialog).queryByRole("tab", { name: "总结" }),
      ).not.toBeInTheDocument();
      expect(
        within(dialog).getByRole("tab", { name: "纪要" }),
      ).toHaveAttribute("aria-selected", "true");
      expect(
        await within(dialog).findByRole("img", { name: "正文插图" }),
      ).toBeVisible();
    });

    it("keeps every visible state reachable by keyboard", async () => {
      mockTranscriptFlow();
      renderDetail();
      const dialog = await openTranscriptArea();

      const summaryTab = await within(dialog).findByRole("tab", {
        name: "总结",
      });
      await within(dialog).findByRole("img", { name: "总结画板" });
      const minutesTab = within(dialog).getByRole("tab", { name: "纪要" });
      const transcriptTab = within(dialog).getByRole("tab", {
        name: "逐字稿",
      });

      summaryTab.focus();
      fireEvent.keyDown(summaryTab, { key: "ArrowRight" });
      expect(minutesTab).toHaveFocus();
      expect(minutesTab).toHaveAttribute("aria-selected", "true");
      fireEvent.keyDown(minutesTab, { key: "ArrowLeft" });
      expect(summaryTab).toHaveFocus();
      fireEvent.keyDown(summaryTab, { key: "End" });
      expect(transcriptTab).toHaveFocus();
      expect(transcriptTab).toHaveAttribute("aria-selected", "true");
      fireEvent.keyDown(transcriptTab, { key: "Home" });
      expect(summaryTab).toHaveFocus();
      expect(summaryTab).toHaveAttribute("tabindex", "0");
      expect(minutesTab).toHaveAttribute("tabindex", "-1");
      expect(transcriptTab).toHaveAttribute("tabindex", "-1");
    });

    it("keeps completed products quiet: plain tab, no 查看转写, direct reading", async () => {
      mockTranscriptFlow();
      renderDetail();
      const dialog = await openTranscriptArea();

      // Completed work keeps the tab plain — no success badge, no duplicated
      // “查看转写” entry — and the products read directly.
      expect(within(dialog).getByRole("tab", { name: "转写" })).toBeVisible();
      expect(
        screen.queryByRole("button", { name: "查看转写" }),
      ).not.toBeInTheDocument();
      expect(
        await within(dialog).findByText("飞书智能纪要"),
      ).toBeVisible();
      // Opening an already-completed episode never announces completion.
      expect(screen.queryByText("转写已完成")).not.toBeInTheDocument();

      const subTablist = await within(dialog).findByRole("tablist", {
        name: "转写产物",
      });
      fireEvent.click(within(subTablist).getByRole("tab", { name: "逐字稿" }));
      expect(await within(dialog).findByText("逐字稿正文")).toBeVisible();
      expect(
        screen.queryByRole("button", { name: "查看转写" }),
      ).not.toBeInTheDocument();
    });

    it("keeps the compact chapter entry keyboard-expandable and positions text without audio", async () => {
      mockTranscriptFlow();
      const chapterTranscript: ArtifactContent = {
        ...transcriptContent,
        media_available: false,
        chapters: [
          { order: 1, start_ms: 0, title: "开场章节", summary: "引入话题" },
          {
            order: 2,
            start_ms: 30_000,
            title: "中段章节",
            summary: "深入讨论",
          },
        ],
        segments: [
          { order: 1, speaker: "主持人", start_ms: 0, text: "开场正文" },
          { order: 2, speaker: "嘉宾", start_ms: 30_000, text: "中段正文" },
          { order: 3, speaker: "主持人", start_ms: 60_000, text: "尾段正文" },
        ],
      };
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) =>
          Promise.resolve(
            kind === "transcript" ? chapterTranscript : visualMinutesContent,
          ),
      );
      renderDetail();
      const dialog = await openTranscriptArea();
      fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));

      // The entry reads as “章节 N”, stays collapsed by default, and speaker
      // names stay visible as the authoritative identity.
      const chapterNav = await within(dialog).findByText("章节 2", {
        selector: "summary",
      });
      const chapterDetails = chapterNav.closest("details");
      expect(chapterDetails).not.toBeNull();
      expect(chapterDetails).not.toHaveAttribute("open");
      expect(within(dialog).getByText("嘉宾")).toBeVisible();
      expect(within(dialog).getAllByText("主持人").length).toBeGreaterThan(1);

      chapterNav.focus();
      expect(chapterNav).toHaveFocus();
      fireEvent.click(chapterNav);
      expect(chapterDetails).toHaveAttribute("open");

      // Selecting a chapter still positions the text when audio is missing,
      // and the unavailable-audio state explains why the player is idle.
      fireEvent.click(
        within(chapterDetails!).getByRole("button", {
          name: /00:30\s+中段章节/,
        }),
      );
      expect(
        within(dialog).getByText("中段正文").closest("[aria-current='true']"),
      ).toBeTruthy();
      expect(
        within(dialog).getByText("音频不可用，逐字稿仍可阅读。"),
      ).toBeVisible();
      expect(within(dialog).getByText("尾段正文")).toBeVisible();
    });

    it("keeps failure guidance next to the artifact while run details stay in the tail footer", async () => {
      const failedRun: ProcessingRun = {
        ...focusRun,
        id: 331,
        status: "failed",
        current_step: "transcription",
        error_code: "TRANSCRIPTION_FAILED",
        error_message: "飞书妙记转写失败",
      };
      apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
      apiMocks.getRun.mockResolvedValue({
        run: failedRun,
        current_artifact: nativeArtifact,
        deliveries: [],
        action_suggestion: "可从页面顶部重试。",
      });
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) =>
          Promise.resolve(
            kind === "transcript" ? transcriptContent : visualMinutesContent,
          ),
      );
      renderDetail();
      const dialog = await openTranscriptArea();

      // The fixed tab carries a restrained failure marker with an accessible
      // status name — never a success badge.
      expect(
        within(dialog).getByRole("tab", { name: "转写，转写失败" }),
      ).toBeVisible();

      // The failure reason sits with the still-readable previous version and
      // is never displaced into the collapsed diagnostics footer.
      const failureNotice = within(dialog)
        .getAllByText("可从页面顶部重试。")
        .find((node) => !node.closest('[aria-label="运行日志"]'))!;
      fireEvent.click(within(dialog).getByRole("tab", { name: "纪要" }));
      const bodyAnchor = await within(dialog).findByText("正文锚点");
      expectBefore(failureNotice, bodyAnchor);
      const diagnostics = within(dialog).getByRole("region", {name: "运行日志"});
      expectBefore(diagnostics, bodyAnchor);
      expect(within(dialog).getByRole("button", {name: "运行日志"})).toHaveAttribute("aria-expanded", "true");
    });

    it.each(["自动关闭", "手动关闭"])("announces an observed completion once with %s", async (dismissal) => {
      vi.useFakeTimers();
      try {
        const activeRun: ProcessingRun = {
          ...focusRun,
          id: 351,
          status: "waiting_external",
          current_step: "transcription",
        };
        apiMocks.listEpisodeRuns.mockResolvedValue([activeRun]);
        apiMocks.getRun
          .mockResolvedValueOnce({
            run: activeRun,
            current_artifact: nativeArtifact,
            deliveries: [],
          })
          .mockResolvedValue({
            run: focusRun,
            current_artifact: nativeArtifact,
            deliveries: [],
          });
        renderDetail();

        await act(async () => {
          await Promise.resolve();
          await Promise.resolve();
          await Promise.resolve();
          await Promise.resolve();
        });

        const dialog = screen.getByRole("main", { name: item.episode_title });
        expect(
          within(dialog).getByRole("tab", { name: "转写，等待妙记" }),
        ).toBeVisible();
        expect(screen.queryByText("转写已完成")).not.toBeInTheDocument();

        // The background handoff completes; the reading tab never moves.
        await act(async () => {
          await vi.advanceTimersByTimeAsync(4000);
        });
        const notice = screen.getByRole("complementary", { name: "完成提示" });
        expect(notice).toHaveTextContent("转写已完成");
        expect(within(notice).getByRole("status", { name: `${item.episode_title} 转写已完成` })).toBeVisible();
        expect(dialog).not.toContainElement(notice);
        expect(
          within(dialog).getByRole("tab", { name: "Show Notes" }),
        ).toHaveAttribute("aria-selected", "true");
        expect(
          within(dialog).getByRole("tab", { name: "转写" }),
        ).toBeVisible();

        if (dismissal === "手动关闭") {
          fireEvent.click(
            within(notice).getByRole("button", { name: `关闭转写完成提示 ${item.episode_title}` }),
          );
        } else {
          await act(async () => {
            await vi.advanceTimersByTimeAsync(4999);
          });
          expect(notice).toBeVisible();
          await act(async () => {
            await vi.advanceTimersByTimeAsync(1);
          });
        }
        expect(notice).not.toBeInTheDocument();

        // Later polls and tab switches never repeat the announcement.
        await act(async () => {
          await vi.advanceTimersByTimeAsync(12000);
        });
        fireEvent.click(within(dialog).getByRole("tab", { name: "笔记" }));
        fireEvent.click(within(dialog).getByRole("tab", { name: "转写" }));
        expect(screen.queryByText("转写已完成")).not.toBeInTheDocument();
      } finally {
        vi.useRealTimers();
      }
    });
  });
});
