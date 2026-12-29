import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { parseEpisodeRoute } from "@/lib/navigation";
import EpisodeProcessingPanel from "../EpisodeProcessingPanel";
import type { ConsumptionItem } from "@/types/consumption";
import type {
  ArtifactContent,
  AudioRecoverySummary,
  EpisodeArtifactSet,
  ProcessingRun,
  ProcessingRunDetail,
} from "@/types/processing";

const apiMocks = vi.hoisted(() => ({
  listEpisodeRuns: vi.fn(),
  getLatestAudio: vi.fn(),
  getScheduleStatus: vi.fn(),
  getRun: vi.fn(),
  getEpisodeArtifact: vi.fn(),
  start: vi.fn(),
  cancel: vi.fn(),
  retry: vi.fn(),
  recoverAudio: vi.fn(),
  getArtifactContent: vi.fn(),
}));

vi.mock("@/lib/api/episodeCopilot",()=>({episodeCopilotApi:{getPeople:vi.fn().mockResolvedValue({episode_id:201,source_version:"",people:[],attributions:[],index_ready:false})}}));

vi.mock("@/lib/api/processing", () => ({
  processingApi: apiMocks,
  getProcessingErrorDetails: vi.fn((error: unknown) => {
    const candidate = error as {
      message?: string;
      response?: {
        status?: number;
        data?: { error?: { code?: string; message?: string } };
      };
    };
    return {
      code: candidate?.response?.data?.error?.code,
      message:
        candidate?.response?.data?.error?.message ||
        candidate?.message ||
        "加工请求失败",
      status: candidate?.response?.status,
    };
  }),
}));

vi.mock("@/components/workflows/MarkdownViewer", () => ({
  default: ({ content }: { content: string }) => <pre>{content}</pre>,
}));

const item: ConsumptionItem = {
  episode_id: 201,
  podcast_id: 20,
  podcast_title: "测试节目",
  podcast_author: "测试作者",
  podcast_cover_url: "",
  episode_title: "加工测试",
  episode_no: "201",
  duration: 2400,
  published_date: "2026-08-10T08:00:00Z",
  show_notes: "<p>正文</p>",
  original_url: "https://example.com/episode/201",
  image_url: "",
  notes: "",
  tags: [],
  queue_state: "focus",
  queue_updated_at: "2026-08-10T08:00:00Z",
};

const failedRun: ProcessingRun = {
  id: 31,
  episode_id: item.episode_id,
  pipeline_version: "focus-processing-v1",
  trigger_source: "manual",
  status: "failed",
  current_step: "episode_notes",
  attempt_count: 1,
  max_attempts: 3,
  error_code: "RUNTIME_UNAVAILABLE",
  error_message: "Codex Runtime 暂不可用",
  error_retryable: true,
  created_at: "2026-08-24T08:00:00Z",
  updated_at: "2026-08-24T08:05:00Z",
};

const artifact: EpisodeArtifactSet = {
  id: 41,
  run_id: 30,
  episode_id: item.episode_id,
  pipeline_version: "focus-processing-v1",
  manifest_path: "manifest.json",
  manifest_sha256: "a".repeat(64),
  transcript_sha256: "b".repeat(64),
  notes_sha256: "c".repeat(64),
  capabilities: {
    minutes_summary: false,
    transcript: true,
    structured_timeline: false,
    matching_audio: false,
    legacy_episode_notes: true,
  },
  is_current: true,
  created_at: "2026-08-24T07:00:00Z",
};

function detail(run: ProcessingRun = failedRun): ProcessingRunDetail {
  return {
    run,
    current_artifact: artifact,
    deliveries: [],
    action_suggestion: "恢复 Runtime 后从检查点重试。",
  };
}

function transcriptContent(
  audioRecovery: AudioRecoverySummary | undefined,
  mediaAvailable = false,
): ArtifactContent {
  return {
    kind: "transcript",
    content: "# 可读逐字稿\n\n音频状态不应遮挡这段正文。",
    sha256: "b".repeat(64),
    media_available: mediaAvailable,
    audio_recovery: audioRecovery,
    segments: [
      { order: 1, speaker: "主持人", start_ms: 0, text: "正文段落" },
    ],
  };
}

async function openProcessingDiagnostics() {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
  });
  const toggle = screen.getByRole("button", { name: "运行日志" });
  if (toggle.getAttribute("aria-expanded") === "false") {
    fireEvent.click(toggle);
  }
}

function renderWithPrimaryAction() {
  return render(<EpisodeProcessingPanel item={item} />);
}

/** The primary command now lives in the panel body (#314). */
async function clickBodyCommand(name: string | RegExp) {
  fireEvent.click(await screen.findByRole("button", { name }));
}

describe("EpisodeProcessingPanel", () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach((mock) => mock.mockReset());
    apiMocks.listEpisodeRuns.mockResolvedValue([]);
    apiMocks.getLatestAudio.mockRejectedValue({
      response: { status: 404 },
    });
    apiMocks.getScheduleStatus.mockResolvedValue({
      enabled: false,
      cron: "",
      timezone: "",
      batch_size: 0,
    });
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string) =>
        Promise.resolve({
          kind,
          content: kind === "transcript" ? "# 规范逐字稿" : "# 旧版纪要",
          sha256: "d".repeat(64),
          media_available: false,
        }),
    );
  });

  it("shows durable progress, ordered milestones and cancellation while processing long audio", async () => {
    const run: ProcessingRun = {
      ...failedRun, status: "waiting_external", current_step: "transcription",
      part_index: 2, part_count: 2, completed_parts: 1, part_stage: "transcribing",
      error_code: undefined, error_message: undefined,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([run]);
    apiMocks.getRun.mockResolvedValue({
      run, deliveries: [],
      events: [1, 2].map(id => ({
        id, kind: "milestone", step: `part_${id}_of_2`,
        occurred_at: `2026-08-24T08:0${id}:00Z`,
      })),
    });
    renderWithPrimaryAction();
    expect(await screen.findByText("正在转写 · 第 2/2 段")).toBeVisible();
    expect(screen.getByRole("button", { name: "取消任务" })).toBeEnabled();
    await openProcessingDiagnostics();
    expect(screen.getByText("已完成 1/2 段")).toBeVisible();
    expect(screen.getByRole("list", { name: /运行步骤/ }).textContent)
      .toMatch(/开始处理第 2\/2 段.*开始处理第 1\/2 段/);
  });

  it("keeps the text-only whole summary and locates a topic without duplicating the generated minutes", async () => {
    const run: ProcessingRun = { ...failedRun, status: "completed", pipeline_version: "focus-processing-v2" };
    apiMocks.listEpisodeRuns.mockResolvedValue([run]);
    apiMocks.getRun.mockResolvedValue({
      run, deliveries: [], current_artifact: {
        ...artifact, pipeline_version: run.pipeline_version,
        capabilities: { ...artifact.capabilities, minutes_summary: true, structured_timeline: true },
      },
    });
    apiMocks.getArtifactContent.mockImplementation(async (_, kind) => kind === "transcript" ? {
      ...transcriptContent(undefined),
      audio_duration_seconds: 24300,
      segments: [
        { order: 1, start_ms: 0, speaker: "第 1 段 · 说话人 1", reading_speaker: "Speaker 1", text: "开场" },
        { order: 2, start_ms: 12743000, speaker: "第 2 段 · 说话人 1", reading_speaker: "Speaker 2", text: "后半段", needs_review: true },
      ],
    } : {
      kind, content: "不应重复的纪要", sha256: "b".repeat(64), media_available: false,
      episode_summary: "跨段总结正文",
      minute_sources: [
        { start_ms: 0, end_ms: 12158000, summary: "第一段来源" },
        { start_ms: 12143000, end_ms: 24300000, summary: "第二段来源", quotes: [{ quote: "原始引文" }] },
      ],
      topics: [{ title: "主题变化", body: "由提议到修订", start_ms: 12743000 }],
    });
    renderWithPrimaryAction();
    expect(await screen.findByText("跨段总结正文")).toBeVisible();
    expect(screen.getByText("原始引文")).toBeVisible();
    expect(screen.queryByText("3:22:23 – 6:45:00")).toBeNull();
    expect(screen.queryByText("第一段来源")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "原始资料" }));
    expect(screen.getByText("3:22:23 – 6:45:00")).toBeVisible();
    expect(screen.getByText("第一段来源")).toBeVisible();
    expect(screen.getByText("第二段来源")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "原始资料" }));
    expect(screen.queryByText("第一段来源")).toBeNull();
    fireEvent.click(screen.getByRole("tab", { name: "纪要" }));
    expect(await screen.findByText("由提议到修订")).toBeVisible();
    expect(screen.queryByText("不应重复的纪要")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /定位逐字稿 3:32:23/ }));
    expect(await screen.findByText("原话待核对")).toBeVisible();
    expect(screen.queryByText("第 2 段 · 说话人 1")).toBeNull();
    expect(screen.getByRole("button", { name: "Speaker 2" })).toBeVisible();
    expect(await screen.findByText("当前段落")).toBeVisible();
  });

  it("reads a scoped historical version instead of substituting the current artifact", async () => {
    apiMocks.getEpisodeArtifact.mockResolvedValue({...artifact,id:91,is_current:false});
    render(<EpisodeProcessingPanel item={item} routeState={parseEpisodeRoute("/episodes/201?tab=transcript&artifact=transcript&source=artifact-91")} routeArtifact="transcript" />);
    expect(await screen.findByText("# 规范逐字稿")).toBeVisible();
    expect(apiMocks.getEpisodeArtifact).toHaveBeenCalledWith(201,91);
    expect(apiMocks.getArtifactContent).toHaveBeenCalledWith(91,"transcript");
    expect(screen.getByText(/正在查看引用的历史转写/)).toBeVisible();
    expect(apiMocks.start).not.toHaveBeenCalled();
  });
  it("keeps an unavailable version reference without falling back", async () => {
    apiMocks.getEpisodeArtifact.mockRejectedValue({response:{status:404}});
    render(<EpisodeProcessingPanel item={item} routeState={parseEpisodeRoute("/episodes/201?source=artifact-91")} routeArtifact="transcript" />);
    expect(await screen.findByRole("alert")).toHaveTextContent("原引用不可定位");
    expect(apiMocks.getArtifactContent).not.toHaveBeenCalled();
  });

  it("keeps a stable first-visit state while processing status is slow", async () => {
    let resolveRuns: (runs: ProcessingRun[]) => void = () => undefined;
    apiMocks.listEpisodeRuns.mockReturnValue(
      new Promise<ProcessingRun[]>((resolve) => {
        resolveRuns = resolve;
      }),
    );

    const onHeaderStateChange = vi.fn();
    render(
      <EpisodeProcessingPanel
        item={item}
        onHeaderStateChange={onHeaderStateChange}
      />,
    );

    expect(screen.queryByText("自动加工")).not.toBeInTheDocument();
    expect(screen.getByText("正在读取转写内容")).toBeVisible();
    expect(screen.queryByRole("tab", { name: "纪要" })).not.toBeInTheDocument();
    expect(screen.queryByText("运行日志")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "转写" }),
    ).not.toBeInTheDocument();

    await act(async () => {
      resolveRuns([]);
    });
    await waitFor(() =>
      expect(
        screen.getByText("尚未转写"),
      ).toBeVisible(),
    );
    expect(screen.getByRole("button", { name: "转写" })).toBeEnabled();
    expect(onHeaderStateChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ kind: "idle", label: "未转写" }),
    );
  });

  it("clears the previous episode state before a slow identity switch", async () => {
    let resolveSecond: (runs: ProcessingRun[]) => void = () => undefined;
    apiMocks.listEpisodeRuns
      .mockResolvedValueOnce([failedRun])
      .mockReturnValueOnce(
        new Promise<ProcessingRun[]>((resolve) => {
          resolveSecond = resolve;
        }),
      );
    apiMocks.getRun.mockResolvedValue(detail());
    const { rerender } = render(<EpisodeProcessingPanel item={item} />);
    expect(await screen.findByText(/这是旧版纪要/)).toBeVisible();

    rerender(
      <EpisodeProcessingPanel
        item={{ ...item, episode_id: 202, episode_title: "第二集" }}
      />,
    );

    expect(screen.queryByText(/这是旧版纪要/)).not.toBeInTheDocument();
    expect(screen.getByText("正在读取转写内容")).toBeVisible();
    await act(async () => {
      resolveSecond([]);
    });
    await waitFor(() => expect(screen.getByText("尚未转写")).toBeVisible());
  });

  it("ignores a stale processing response after switching episodes", async () => {
    let resolveFirst: (runs: ProcessingRun[]) => void = () => undefined;
    apiMocks.listEpisodeRuns
      .mockReturnValueOnce(
        new Promise<ProcessingRun[]>((resolve) => {
          resolveFirst = resolve;
        }),
      )
      .mockResolvedValueOnce([]);
    apiMocks.getRun.mockResolvedValue(detail());
    const { rerender } = render(<EpisodeProcessingPanel item={item} />);

    rerender(
      <EpisodeProcessingPanel
        item={{ ...item, episode_id: 202, episode_title: "第二集" }}
      />,
    );
    await waitFor(() =>
      expect(apiMocks.listEpisodeRuns).toHaveBeenCalledWith(202),
    );
    resolveFirst([failedRun]);
    await act(async () => {
      await Promise.resolve();
    });

    expect(apiMocks.getRun).not.toHaveBeenCalled();
    expect(screen.getByText("尚未转写")).toBeVisible();
  });

  it("reports status failures without hiding the panel controls", async () => {
    apiMocks.listEpisodeRuns
      .mockRejectedValueOnce(new Error("网络超时"))
      .mockResolvedValueOnce([]);

    render(<EpisodeProcessingPanel item={item} />);

    expect(
      await screen.findByText("加工状态读取失败，单集内容不受影响：网络超时"),
    ).toBeVisible();
    expect(screen.getByText("转写信息暂时不可用")).toBeVisible();
    expect(
      screen.queryByRole("button", { name: "转写" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "重试读取加工状态" }),
    ).toBeEnabled();

    fireEvent.click(screen.getByRole("button", { name: "重试读取加工状态" }));
    expect(await screen.findByText("尚未转写")).toBeVisible();
    expect(
      screen.queryByText("加工状态读取失败，单集内容不受影响：网络超时"),
    ).not.toBeInTheDocument();
  });

  it("shows scheduled state and the selected episode's skip reason", async () => {
    apiMocks.getScheduleStatus.mockResolvedValue({
      enabled: true,
      cron: "0 0 9 * * *",
      timezone: "Asia/Shanghai",
      batch_size: 1,
      next_run_at: "2026-08-25T09:00:00Z",
      latest_run: {
        run: {
          id: 71,
          scheduled_for: "2026-08-25T08:00:00Z",
          cron_expression: "0 0 9 * * *",
          timezone: "Asia/Shanghai",
          batch_size: 1,
          status: "completed",
          candidate_count: 2,
          started_count: 1,
          skipped_count: 1,
          created_at: "2026-08-25T08:00:00Z",
          updated_at: "2026-08-25T08:00:01Z",
        },
        items: [
          {
            id: 72,
            schedule_run_id: 71,
            episode_id: item.episode_id,
            queue_position: 0,
            outcome: "skipped",
            reason: "batch_limit",
            created_at: "2026-08-25T08:00:01Z",
            updated_at: "2026-08-25T08:00:01Z",
          },
        ],
      },
    });

    render(<EpisodeProcessingPanel item={item} />);
    await openProcessingDiagnostics();

    expect(await screen.findByText("已启用 · 每批 1 集")).toBeVisible();
    expect(
      screen.getByText("cron：0 0 9 * * * · 时区：Asia/Shanghai · 每批 1 集"),
    ).toBeVisible();
    expect(screen.getByText("修改主机配置并重启服务后生效。")).toBeVisible();
    expect(screen.getByText("最近定时：已完成")).toBeVisible();
    expect(screen.getByText("此集跳过：本批已达上限")).toBeVisible();
  });

  it("does not present a pending scheduled candidate as skipped", async () => {
    apiMocks.getScheduleStatus.mockResolvedValue({
      enabled: true,
      cron: "0 0 9 * * *",
      timezone: "Asia/Shanghai",
      batch_size: 1,
      latest_run: {
        run: {
          id: 73,
          scheduled_for: "2026-08-25T08:00:00Z",
          cron_expression: "0 0 9 * * *",
          timezone: "Asia/Shanghai",
          batch_size: 1,
          status: "running",
          candidate_count: 1,
          started_count: 0,
          skipped_count: 0,
          created_at: "2026-08-25T08:00:00Z",
          updated_at: "2026-08-25T08:00:01Z",
        },
        items: [
          {
            id: 74,
            schedule_run_id: 73,
            episode_id: item.episode_id,
            queue_position: 0,
            outcome: "skipped",
            reason: "selection_pending",
            created_at: "2026-08-25T08:00:01Z",
            updated_at: "2026-08-25T08:00:01Z",
          },
        ],
      },
    });

    render(<EpisodeProcessingPanel item={item} />);
    await openProcessingDiagnostics();

    expect(await screen.findByText("最近定时：正在选择候选")).toBeVisible();
    expect(screen.getByText("此集正在确认加工资格")).toBeVisible();
    expect(screen.queryByText(/^此集跳过：/)).not.toBeInTheDocument();
  });

  it("keeps the last successful schedule visible while a processing poll refreshes slowly", async () => {
    vi.useFakeTimers();
    try {
      const activeRun: ProcessingRun = {
        ...failedRun,
        status: "waiting_external",
        current_step: "transcription",
        error_code: undefined,
        error_message: undefined,
        error_retryable: false,
      };
      const schedule = {
        enabled: true,
        cron: "0 0 9 * * *",
        timezone: "Asia/Shanghai",
        batch_size: 1,
        next_run_at: "2026-08-25T09:00:00Z",
      };
      let resolveRefresh: (value: typeof schedule) => void = () => undefined;
      apiMocks.listEpisodeRuns.mockResolvedValue([activeRun]);
      apiMocks.getRun.mockResolvedValue(detail(activeRun));
      apiMocks.getScheduleStatus
        .mockResolvedValueOnce(schedule)
        .mockReturnValueOnce(
          new Promise<typeof schedule>((resolve) => {
            resolveRefresh = resolve;
          }),
        );

      render(<EpisodeProcessingPanel item={item} />);
      await openProcessingDiagnostics();
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(screen.getByText("已启用 · 每批 1 集")).toBeVisible();

      await act(async () => {
        await vi.advanceTimersByTimeAsync(4000);
      });
      expect(apiMocks.getScheduleStatus).toHaveBeenCalledTimes(2);
      expect(screen.getByText("已启用 · 每批 1 集")).toBeVisible();
      expect(screen.queryByText("正在读取…")).not.toBeInTheDocument();

      resolveRefresh(schedule);
      await act(async () => {
        await Promise.resolve();
      });
    } finally {
      vi.useRealTimers();
    }
  });

  it("does not overlap slow schedule status polls", async () => {
    vi.useFakeTimers();
    try {
      const activeRun: ProcessingRun = {
        ...failedRun,
        status: "waiting_external",
        current_step: "transcription",
        error_code: undefined,
        error_message: undefined,
        error_retryable: false,
      };
      const schedule = {
        enabled: true,
        cron: "0 0 9 * * *",
        timezone: "Asia/Shanghai",
        batch_size: 1,
        next_run_at: "2026-08-25T09:00:00Z",
      };
      let resolvePoll: (value: typeof schedule) => void = () => undefined;
      apiMocks.listEpisodeRuns.mockResolvedValue([activeRun]);
      apiMocks.getRun.mockResolvedValue(detail(activeRun));
      apiMocks.getScheduleStatus
        .mockResolvedValueOnce(schedule)
        .mockReturnValueOnce(
          new Promise<typeof schedule>((resolve) => {
            resolvePoll = resolve;
          }),
        );

      render(<EpisodeProcessingPanel item={item} />);
      await openProcessingDiagnostics();
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
      });

      await act(async () => {
        await vi.advanceTimersByTimeAsync(4000);
      });
      expect(apiMocks.getScheduleStatus).toHaveBeenCalledTimes(2);

      await act(async () => {
        await vi.advanceTimersByTimeAsync(12000);
      });
      expect(apiMocks.getScheduleStatus).toHaveBeenCalledTimes(2);

      resolvePoll(schedule);
      await act(async () => {
        await Promise.resolve();
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(4000);
      });
      expect(apiMocks.getScheduleStatus).toHaveBeenCalledTimes(3);
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps the last successful schedule visible when a processing poll refresh fails", async () => {
    vi.useFakeTimers();
    try {
      const activeRun: ProcessingRun = {
        ...failedRun,
        status: "waiting_external",
        current_step: "transcription",
        error_code: undefined,
        error_message: undefined,
        error_retryable: false,
      };
      const schedule = {
        enabled: true,
        cron: "0 0 9 * * *",
        timezone: "Asia/Shanghai",
        batch_size: 1,
        next_run_at: "2026-08-25T09:00:00Z",
      };
      apiMocks.listEpisodeRuns.mockResolvedValue([activeRun]);
      apiMocks.getRun.mockResolvedValue(detail(activeRun));
      apiMocks.getScheduleStatus
        .mockResolvedValueOnce(schedule)
        .mockRejectedValueOnce(new Error("定时网络超时"));

      render(<EpisodeProcessingPanel item={item} />);
      await openProcessingDiagnostics();
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(screen.getByText("已启用 · 每批 1 集")).toBeVisible();

      await act(async () => {
        await vi.advanceTimersByTimeAsync(4000);
      });
      expect(
        screen.getByText("定时计划暂时无法读取：定时网络超时"),
      ).toBeVisible();
      expect(screen.getByText("已启用 · 每批 1 集")).toBeVisible();
      expect(screen.queryByText("正在读取…")).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps manual processing available when scheduled status is slow or fails", async () => {
    let rejectSchedule: (reason?: unknown) => void = () => undefined;
    apiMocks.getScheduleStatus.mockReturnValue(
      new Promise((_, reject) => {
        rejectSchedule = reject;
      }),
    );

    const onHeaderStateChange = vi.fn();
    render(
      <EpisodeProcessingPanel
        item={item}
        onHeaderStateChange={onHeaderStateChange}
      />,
    );

    await waitFor(() =>
      expect(onHeaderStateChange).toHaveBeenLastCalledWith(
        expect.objectContaining({ kind: "idle", label: "未转写" }),
      ),
    );
    expect(screen.getByRole("button", { name: "转写" })).toBeEnabled();
    expect(screen.queryByText("运行日志")).not.toBeInTheDocument();

    rejectSchedule(new Error("定时网络超时"));
    await openProcessingDiagnostics();
    expect(
      await screen.findByText("定时计划暂时无法读取：定时网络超时"),
    ).toBeVisible();
    expect(screen.getByText("定时状态暂时不可用")).toBeVisible();
    expect(screen.queryByText("未启用")).not.toBeInTheDocument();
    expect(onHeaderStateChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ kind: "idle", label: "未转写" }),
    );
  });

  it("does not disguise managed-audio read failures as an empty first visit", async () => {
    apiMocks.getLatestAudio.mockRejectedValue({
      response: {
        status: 503,
        data: {
          error: {
            code: "AUDIO_ASSET_READ_FAILED",
            message: "音频状态暂不可用",
          },
        },
      },
    });

    render(<EpisodeProcessingPanel item={item} />);

    expect(
      await screen.findByText(
        "加工状态读取失败，单集内容不受影响：音频状态暂不可用",
      ),
    ).toBeVisible();
  });

  it("keeps a single audio download retry in progress and shows its attempts in the run log", async () => {
    const retryingRun: ProcessingRun = {
      ...failedRun,
      pipeline_version: "focus-processing-v2",
      status: "queued",
      current_step: "audio_prepare",
      attempt_count: 0,
      next_attempt_at: "2026-08-24T08:00:11Z",
      error_code: "audio_download_failed",
      error_message: "episode audio download failed",
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([retryingRun]);
    apiMocks.getRun.mockResolvedValue({
      run: retryingRun,
      deliveries: [],
      events: [
        { id: 3, step: "audio_prepare", kind: "retry_scheduled", occurred_at: "2026-08-24T08:00:03Z" },
        { id: 2, step: "audio_prepare", kind: "retry_scheduled", occurred_at: "2026-08-24T08:00:01Z" },
        { id: 1, step: "audio_prepare", kind: "created", occurred_at: "2026-08-24T08:00:00Z" },
      ],
    } satisfies ProcessingRunDetail);

    render(<EpisodeProcessingPanel item={item} />);
    expect(await screen.findByText("音频下载中断，正在重试")).toBeVisible();
    expect(screen.queryByRole("button", { name: "重试" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "取消任务" })).toBeEnabled();

    await openProcessingDiagnostics();
    const [secondAttempt, firstAttempt] = screen.getAllByText(/音频下载 · 第 . 次失败/);
    expect(secondAttempt).toHaveTextContent("第 2 次失败");
    expect(firstAttempt).toHaveTextContent("第 1 次失败");
    expect(screen.queryByText(/已尝试 0\/3 次/)).not.toBeInTheDocument();
    expect(screen.queryByText("episode audio download failed")).not.toBeInTheDocument();
  });

  it("shows a pending automatic retry without hiding the active run", async () => {
    const retryingRun: ProcessingRun = {
      ...failedRun,
      status: "waiting_external",
      current_step: "transcription",
      next_attempt_at: "2026-08-25T09:15:00Z",
      attempt_count: 2,
      max_attempts: 3,
      error_code: undefined,
      error_message: undefined,
      error_retryable: true,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([retryingRun]);
    apiMocks.getRun.mockResolvedValue(detail(retryingRun));

    render(<EpisodeProcessingPanel item={item} />);
    await openProcessingDiagnostics();

    expect(screen.getAllByText("等待飞书转写").length).toBeGreaterThan(0);
    expect(screen.getByText(/自动重试：.*已尝试 2\/3 次/)).toBeVisible();
    expect(screen.getByRole("button", { name: "取消任务" })).toBeEnabled();
  });

  it.each(["focus", "done"] as const)("preserves and retries a previous artifact in %s", async (queue) => {
    const nativeFailedRun: ProcessingRun = {
      ...failedRun,
      pipeline_version: "focus-processing-v2",
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([nativeFailedRun]);
    apiMocks.getRun.mockResolvedValue(detail(nativeFailedRun));
    apiMocks.retry.mockResolvedValue({
      run: {
        ...nativeFailedRun,
        id: 32,
        status: "queued",
        error_message: undefined,
      },
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    });
    const { container } = render(<EpisodeProcessingPanel item={{ ...item, queue_state: queue }} />);

    expect(await screen.findByText(/这是旧版纪要/)).toBeVisible();
    expect(screen.queryByText("上一成功版本")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "逐字稿" }));
    expect(await screen.findByText("# 规范逐字稿")).toBeVisible();
    expect(
      container.querySelector('[data-copilot-source="transcript"]'),
    ).toHaveAttribute("data-copilot-episode-id", "201");

    // The retry command sits in the run notice next to the failure reason.
    fireEvent.click(await screen.findByRole("button", { name: "重试" }));
    await waitFor(() => expect(apiMocks.retry).toHaveBeenCalledWith(31));
    await waitFor(() => expect(apiMocks.getRun).toHaveBeenCalledWith(32));
  });

  it.each(["focus", "done"] as const)("requires Feishu reconciliation for %s episodes with uncertain uploads", async (queue) => {
    const run: ProcessingRun = {
      ...failedRun,
      pipeline_version: "focus-processing-v2",
      error_code: "lark_drive_result_unknown",
      error_retryable: false,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([run]);
    apiMocks.getRun.mockResolvedValue({
      ...detail(run),
      current_artifact: undefined,
      external_result_unresolved: true,
      feishu_retry_step: "drive_upload_intent",
    });
    apiMocks.retry
      .mockRejectedValueOnce({ response: { data: { error: { message: "未找到对应音频" } } } })
      .mockResolvedValueOnce({
        run: { ...run, id: 32, status: "queued", error_code: undefined },
        reused_active: false,
        reused_successful: false,
        preparing_audio: false,
      });
    render(<EpisodeProcessingPanel item={{ ...item, queue_state: queue }} />);

    fireEvent.click(await screen.findByText("核对飞书并继续"));
    expect(screen.queryByRole("button", { name: "重试" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "查找并继续" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("未找到对应音频");
    expect(apiMocks.retry).toHaveBeenNthCalledWith(1, run.id, {});
    fireEvent.click(screen.getByRole("button", { name: "确认未创建，继续" }));
    await waitFor(() => expect(apiMocks.retry).toHaveBeenNthCalledWith(2, run.id, { confirmed_absent: true }));
    await waitFor(() => expect(apiMocks.getRun).toHaveBeenCalledWith(32));
  });

  it("restarts a failed legacy run while preserving old content on slow failure", async () => {
    let rejectStart: (reason: Error) => void = () => undefined;
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getRun.mockResolvedValue(detail());
    apiMocks.start.mockReturnValue(
      new Promise((_, reject) => {
        rejectStart = reject;
      }),
    );

    renderWithPrimaryAction();

    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    // The legacy restart command lives in the run notice next to the reason.
    const restart = await screen.findByRole("button", { name: "重新转写" });
    fireEvent.click(restart);
    await waitFor(() => expect(apiMocks.start).toHaveBeenCalledTimes(1));
    expect(screen.getByText("# 旧版纪要")).toBeVisible();
    expect(apiMocks.start).toHaveBeenCalledWith(item.episode_id);
    expect(apiMocks.retry).not.toHaveBeenCalled();

    rejectStart(new Error("新转写启动失败"));
    expect(await screen.findByText("新转写启动失败")).toBeVisible();
    expect(screen.getByText("# 旧版纪要")).toBeVisible();
  });

  it.each(["focus", "done"] as const)("starts v2 for a terminal legacy run without an artifact in %s", async (queue) => {
    const pendingRun: ProcessingRun = {
      ...failedRun,
      id: 33,
      pipeline_version: "focus-processing-v2",
      status: "queued",
      current_step: "transcription",
      error_code: undefined,
      error_message: undefined,
      error_retryable: false,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getRun.mockResolvedValue({
      run: failedRun,
      deliveries: [],
    });
    apiMocks.start.mockResolvedValue({
      run: pendingRun,
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    });

    render(<EpisodeProcessingPanel item={{ ...item, queue_state: queue }} />);

    expect(await screen.findByText("转写失败")).toBeVisible();
    // Without a stored artifact the restart command stays in the state card.
    fireEvent.click(await screen.findByRole("button", { name: "重新转写" }));
    await waitFor(() =>
      expect(apiMocks.start).toHaveBeenCalledWith(item.episode_id),
    );
    expect(apiMocks.retry).not.toHaveBeenCalled();
  });

  it("keeps a failed header compact while preserving the reason in details", async () => {
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getRun.mockResolvedValue(detail());
    const onHeaderStateChange = vi.fn();

    render(
      <EpisodeProcessingPanel
        item={item}
        onHeaderStateChange={onHeaderStateChange}
      />,
    );

    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    await waitFor(() =>
      expect(onHeaderStateChange).toHaveBeenLastCalledWith(
        expect.objectContaining({
          kind: "failed",
          label: "转写失败",
        }),
      ),
    );
    expect(
      screen.getAllByText("恢复 Runtime 后从检查点重试。")[0],
    ).toBeVisible();
  });

  it.each([
    ["drive", "飞书云空间"],
    ["minutes", "飞书妙记"],
    ["unknown", "飞书云空间和妙记"],
  ] as const)("保留新转写并提示早前上传待核对，不能从阅读入口重发（%s）", async (stage, place) => {
    const current: ProcessingRun = {
      ...failedRun,
      pipeline_version: "focus-processing-v2",
      status: "completed",
      current_step: "",
      error_code: undefined,
      error_message: undefined,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([current]);
    apiMocks.getRun.mockResolvedValue({
      ...detail(current),
      earlier_unconfirmed_upload: { run_id: 97, stage },
    });
    render(<EpisodeProcessingPanel item={item} />);

    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    expect(screen.getByText(/任务 #97/)).toBeVisible();
    expect(screen.getByText(new RegExp(place))).toBeVisible();
    expect(screen.queryByText("核对飞书并继续")).toBeNull();
    expect(screen.queryByRole("button", { name: /^(重新转写|重试|确认未创建，继续)$/ })).toBeNull();
    expect(apiMocks.retry).not.toHaveBeenCalled();
  });

  it("keeps a completed legacy header compact while retaining its upgrade action", async () => {
    const completedLegacyRun: ProcessingRun = {
      ...failedRun,
      status: "completed",
      current_step: "",
      error_code: undefined,
      error_message: undefined,
      error_retryable: false,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([completedLegacyRun]);
    apiMocks.getRun.mockResolvedValue(detail(completedLegacyRun));
    const onHeaderStateChange = vi.fn();

    render(
      <EpisodeProcessingPanel
        item={item}
        onHeaderStateChange={onHeaderStateChange}
      />,
    );

    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    await waitFor(() =>
      expect(onHeaderStateChange).toHaveBeenLastCalledWith(
        expect.objectContaining({
          kind: "completed",
          label: "转写就绪",
        }),
      ),
    );
    // The legacy upgrade command stays reachable in the run details.
    await openProcessingDiagnostics();
    expect(screen.getByRole("button", { name: "重新转写" })).toBeEnabled();
  });

  it("defaults native Minutes artifacts to visual summary and preserves the selected subtab", async () => {
    const completedRun: ProcessingRun = {
      ...failedRun,
      id: 62,
      pipeline_version: "focus-processing-v2",
      status: "completed",
      current_step: "",
      error_code: undefined,
      error_message: undefined,
      error_retryable: false,
    };
    const nativeArtifact: EpisodeArtifactSet = {
      ...artifact,
      run_id: completedRun.id,
      pipeline_version: completedRun.pipeline_version,
      minutes_summary_sha256: "e".repeat(64),
      notes_sha256: "",
      transcript_timeline_sha256: "f".repeat(64),
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: true,
        legacy_episode_notes: false,
      },
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
    apiMocks.getRun.mockResolvedValue({
      run: completedRun,
      current_artifact: nativeArtifact,
      deliveries: [],
    });
    const summaryContent: ArtifactContent = {
      kind: "minutes_summary",
      content: "# 妙记纪要",
      sha256: nativeArtifact.minutes_summary_sha256 ?? "",
      media_available: false,
      whiteboard: {
        media_id: "whiteboard",
        media_type: "image/png",
        width: 320,
        height: 180,
        sha256: "5".repeat(64),
        alt: "飞书智能纪要画板",
      },
    };
    const transcriptContent: ArtifactContent = {
      kind: "transcript",
      content: "# 妙记逐字稿",
      sha256: nativeArtifact.transcript_sha256,
      timeline_sha256: nativeArtifact.transcript_timeline_sha256,
      segments: [
        {
          order: 1,
          speaker: "说话人",
          start_ms: 195,
          text: "正文",
        },
      ],
      media_available: true,
      audio_duration_seconds: 120,
    };
    let resolveSummary: (content: ArtifactContent) => void = () => undefined;
    let resolveTranscript: (content: ArtifactContent) => void = () => undefined;
    apiMocks.getArtifactContent
      .mockReturnValueOnce(
        new Promise<ArtifactContent>((resolve) => {
          resolveSummary = resolve;
        }),
      )
      .mockReturnValueOnce(
        new Promise<ArtifactContent>((resolve) => {
          resolveTranscript = resolve;
        }),
      )
      .mockResolvedValueOnce(summaryContent);

    const { rerender } = render(<EpisodeProcessingPanel item={item} />);

    expect(await screen.findByText("正在读取纪要…")).toBeVisible();
    expect(screen.getByRole("tab", { name: "总结" })).toHaveAttribute(
      "aria-selected",
      "false",
    );
    expect(screen.getByRole("tab", { name: "纪要" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.queryByText("# 妙记纪要")).not.toBeInTheDocument();
    await act(async () => {
      resolveSummary(summaryContent);
    });
    expect(
      await screen.findByRole("img", { name: "飞书智能纪要画板" }),
    ).toBeVisible();
    const summaryTab = screen.getByRole("tab", { name: "总结" });
    const minutesTab = screen.getByRole("tab", { name: "纪要" });
    const transcriptTab = screen.getByRole("tab", { name: "逐字稿" });
    expect(summaryTab).toHaveAttribute("aria-selected", "true");
    expect(summaryTab).toHaveAttribute(
      "aria-controls",
      "processing-artifact-panel-summary",
    );
    expect(screen.getByRole("tabpanel", { name: "总结" })).toBeVisible();
    expect(apiMocks.getArtifactContent).toHaveBeenCalledWith(
      nativeArtifact.id,
      "minutes_summary",
    );

    summaryTab.focus();
    fireEvent.keyDown(summaryTab, { key: "ArrowRight" });
    expect(minutesTab).toHaveFocus();
    expect(minutesTab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText("# 妙记纪要")).toBeVisible();

    minutesTab.focus();
    fireEvent.keyDown(minutesTab, { key: "ArrowRight" });
    expect(transcriptTab).toHaveFocus();
    expect(transcriptTab).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByText("# 妙记纪要")).not.toBeInTheDocument();
    expect(screen.getByText("正在读取逐字稿…")).toBeVisible();
    await act(async () => {
      resolveTranscript(transcriptContent);
    });
    expect(await screen.findByText("正文")).toBeVisible();
    expect(screen.getByLabelText("逐字稿音频播放器")).toBeVisible();
    expect(screen.getByRole("region", { name: "同步逐字稿" })).toBeVisible();
    // Normal completion stays quiet: no segment census, no availability
    // caption repeating what the working player already expresses.
    expect(screen.queryByText(/逐字稿 · \d+ 段/)).not.toBeInTheDocument();
    expect(screen.queryByText("音频可用")).not.toBeInTheDocument();
    expect(screen.getByRole("tabpanel", { name: "逐字稿" })).toBeVisible();

    const transcriptAudio = document.querySelector("audio");
    expect(transcriptAudio).not.toBeNull();
    expect(transcriptAudio).not.toHaveAttribute("src");
    expect(screen.getByText("00:00 / 02:00")).toBeVisible();
    expect(screen.getByRole("button", { name: "播放音频" })).toBeEnabled();
    expect(screen.getByRole("slider", { name: "音频进度" })).toBeEnabled();
    expect(
      screen.getByRole("button", { name: "播放倍速，当前 1×" }),
    ).toHaveTextContent("1×");
    fireEvent.click(
      screen.getByRole("button", { name: "播放倍速，当前 1×" }),
    );
    fireEvent.click(screen.getByRole("menuitemradio", { name: "1.5×" }));
    expect(
      screen.queryByRole("menu", { name: "选择播放倍速" }),
    ).not.toBeInTheDocument();
    expect(transcriptAudio!.playbackRate).toBe(1.5);

    fireEvent.keyDown(transcriptTab, { key: "Home" });
    expect(summaryTab).toHaveFocus();
    expect(summaryTab).toHaveAttribute("aria-selected", "true");
    expect(
      await screen.findByRole("img", { name: "飞书智能纪要画板" }),
    ).toBeVisible();

    fireEvent.click(screen.getByRole("tab", { name: "逐字稿" }));
    expect(screen.getByText("正文")).toBeVisible();
    expect(apiMocks.getArtifactContent).toHaveBeenCalledTimes(2);
    expect(
      screen.getByRole("button", { name: "播放倍速，当前 1.5×" }),
    ).toHaveTextContent("1.5×");
    expect(document.querySelector("audio")?.playbackRate).toBe(1.5);

    rerender(<EpisodeProcessingPanel item={item} />);
    expect(screen.getByRole("tab", { name: "逐字稿" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.queryByText("来自同一条飞书妙记")).not.toBeInTheDocument();

    const nextItem = {
      ...item,
      episode_id: 202,
      episode_title: "下一集",
    };
    const nextRun: ProcessingRun = {
      ...completedRun,
      id: 63,
      episode_id: nextItem.episode_id,
    };
    const nextArtifact: EpisodeArtifactSet = {
      ...nativeArtifact,
      id: 42,
      run_id: nextRun.id,
      episode_id: nextItem.episode_id,
    };
    const nextSummaryContent: ArtifactContent = {
      ...summaryContent,
      content: "# 新集纪要",
      sha256: nextArtifact.minutes_summary_sha256 ?? "",
    };
    const nextTranscriptContent: ArtifactContent = {
      ...transcriptContent,
      content: "# 新集逐字稿",
      sha256: nextArtifact.transcript_sha256,
      timeline_sha256: nextArtifact.transcript_timeline_sha256,
      segments: [
        {
          order: 1,
          speaker: "说话人",
          start_ms: 195,
          text: "新集正文",
        },
      ],
    };
    apiMocks.listEpisodeRuns.mockImplementation((episodeID: number) =>
      Promise.resolve(episodeID === nextItem.episode_id ? [nextRun] : [completedRun]),
    );
    apiMocks.getRun.mockImplementation((runID: number) =>
      Promise.resolve(
        runID === nextRun.id
          ? {
              run: nextRun,
              current_artifact: nextArtifact,
              deliveries: [],
            }
          : {
              run: completedRun,
              current_artifact: nativeArtifact,
              deliveries: [],
            },
      ),
    );
    apiMocks.getArtifactContent.mockReset();
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string) =>
        Promise.resolve(
          kind === "transcript" ? nextTranscriptContent : nextSummaryContent,
        ),
    );

    rerender(<EpisodeProcessingPanel item={nextItem} />);
    expect(
      await screen.findByRole("img", { name: "飞书智能纪要画板" }),
    ).toBeVisible();
    fireEvent.click(screen.getByRole("tab", { name: "纪要" }));
    expect(await screen.findByText("# 新集纪要")).toBeVisible();
    fireEvent.click(screen.getByRole("tab", { name: "逐字稿" }));
    expect(await screen.findByText("新集正文")).toBeVisible();
    expect(
      screen.getByRole("button", { name: "播放倍速，当前 1×" }),
    ).toHaveTextContent("1×");
  });

  it("does not expose body-only images as a summary tab", async () => {
    const completedRun: ProcessingRun = {
      ...failedRun,
      id: 64,
      pipeline_version: "focus-processing-v2",
      status: "completed",
      current_step: "",
      error_code: undefined,
      error_message: undefined,
      error_retryable: false,
    };
    const nativeArtifact: EpisodeArtifactSet = {
      ...artifact,
      id: 43,
      run_id: completedRun.id,
      pipeline_version: completedRun.pipeline_version,
      minutes_summary_sha256: "e".repeat(64),
      notes_sha256: "",
      transcript_timeline_sha256: "f".repeat(64),
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: true,
        legacy_episode_notes: false,
      },
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
    apiMocks.getRun.mockResolvedValue({
      run: completedRun,
      current_artifact: nativeArtifact,
      deliveries: [],
    });
    apiMocks.getArtifactContent.mockResolvedValue({
      kind: "minutes_summary",
      content: "# 纪要\n\n正文",
      sha256: nativeArtifact.minutes_summary_sha256 ?? "",
      media_available: false,
      visual_items: [
        {
          type: "image",
          media_id: "image-1",
          media_type: "image/png",
          width: 640,
          height: 480,
          sha256: "a".repeat(64),
          alt: "正文图片",
        },
      ],
      inline_images: [{ media_id: "image-1", anchor_text: "正文" }],
    } satisfies ArtifactContent);

    render(<EpisodeProcessingPanel item={item} />);

    expect(await screen.findByText(/正文/)).toBeVisible();
    expect(screen.queryByRole("tab", { name: "总结" })).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "纪要" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("keeps the previous artifact when a replacement read is slow or fails", async () => {
    vi.useFakeTimers();
    try {
      const activeRun: ProcessingRun = {
        ...failedRun,
        status: "waiting_external",
        current_step: "transcription",
        error_code: undefined,
        error_message: undefined,
        error_retryable: false,
      };
      const completedRun: ProcessingRun = {
        ...activeRun,
        status: "completed",
        current_step: "",
      };
      const replacementArtifact: EpisodeArtifactSet = {
        ...artifact,
        id: 42,
        run_id: completedRun.id,
        pipeline_version: "focus-processing-v2",
        minutes_summary_sha256: "e".repeat(64),
        notes_sha256: "",
        transcript_timeline_sha256: "f".repeat(64),
        capabilities: {
          minutes_summary: true,
          transcript: true,
          structured_timeline: true,
          matching_audio: true,
          legacy_episode_notes: false,
        },
      };
      let rejectReplacement: (reason?: unknown) => void = () => undefined;
      apiMocks.listEpisodeRuns.mockResolvedValue([activeRun]);
      apiMocks.getRun
        .mockResolvedValueOnce(detail(activeRun))
        .mockResolvedValueOnce({
          run: completedRun,
          current_artifact: replacementArtifact,
          deliveries: [],
        });
      apiMocks.getArtifactContent
        .mockResolvedValueOnce({
          kind: "episode_notes",
          content: "# 上一成功纪要",
          sha256: artifact.notes_sha256,
          media_available: false,
        } satisfies ArtifactContent)
        .mockReturnValueOnce(
          new Promise<ArtifactContent>((_, reject) => {
            rejectReplacement = reject;
          }),
        )
        .mockResolvedValueOnce({
          kind: "minutes_summary",
          content: "# 重试后的新纪要",
          sha256: replacementArtifact.minutes_summary_sha256 ?? "",
          media_available: false,
        });

      render(<EpisodeProcessingPanel item={item} />);
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(screen.getByText("# 上一成功纪要")).toBeVisible();

      await act(async () => {
        await vi.advanceTimersByTimeAsync(4000);
      });
      expect(apiMocks.getArtifactContent).toHaveBeenCalledWith(
        replacementArtifact.id,
        "minutes_summary",
      );
      expect(screen.getByText("# 上一成功纪要")).toBeVisible();
      expect(
        screen.getByText("正在读取纪要…"),
      ).toBeVisible();

      await act(async () => {
        rejectReplacement(new Error("网络超时"));
      });
      expect(screen.getByText("产物读取失败：网络超时")).toBeVisible();
      expect(screen.getByText("# 上一成功纪要")).toBeVisible();

      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "重试读取纪要" }));
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(screen.getByText("# 重试后的新纪要")).toBeVisible();
      expect(
        screen.queryByText("产物读取失败：网络超时"),
      ).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("clears a failed focus refresh after confirmation without enabling an upload", async () => {
    const pending: ProcessingRun = {
      ...failedRun,
      error_code: "lark_drive_result_unknown",
      error_retryable: false,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([pending]);
    apiMocks.getRun.mockResolvedValue({
      ...detail(pending),
      external_result_unresolved: true,
      feishu_retry_step: "drive_upload_intent",
    });
    render(<EpisodeProcessingPanel item={item} />);
    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    apiMocks.listEpisodeRuns.mockRejectedValueOnce(new Error("offline"));
    fireEvent.focus(window);
    const warning = await screen.findByText("转写状态读取失败，请重试。");
    expect(screen.getByText("核对飞书并继续")).toBeVisible();
    expect(screen.getByText("# 旧版纪要")).toBeVisible();
    fireEvent.focus(window);
    await waitFor(() => expect(apiMocks.getRun).toHaveBeenCalledTimes(2));
    expect(warning).not.toBeInTheDocument();
    expect(screen.getByText("核对飞书并继续")).toBeVisible();
    expect(apiMocks.start).not.toHaveBeenCalled();
    expect(apiMocks.retry).not.toHaveBeenCalled();
  });

  it("keeps the verified run when a pre-click focus refresh finishes late", async () => {
    const pending: ProcessingRun = {
      ...failedRun,
      error_code: "lark_drive_result_unknown",
      error_message: "飞书音频上传结果待核实",
      error_retryable: false,
    };
    apiMocks.getRun.mockResolvedValue({
      ...detail(pending),
      external_result_unresolved: true,
      feishu_retry_step: "drive_upload_intent",
    });
    apiMocks.start.mockResolvedValue({
      run: pending,
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    });
    render(<EpisodeProcessingPanel item={item} />);
    const start = await screen.findByRole("button", { name: "转写" });
    let reply: (runs: ProcessingRun[]) => void = () => undefined;
    const previous = new Promise<ProcessingRun[]>((resolve) => {
      reply = resolve;
    });
    apiMocks.listEpisodeRuns.mockReturnValueOnce(previous);
    const reads = apiMocks.listEpisodeRuns.mock.calls.length;
    fireEvent.focus(window);
    expect(apiMocks.listEpisodeRuns).toHaveBeenCalledTimes(reads + 1);
    fireEvent.click(start);
    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    await act(async () => {
      reply([]);
      await previous;
    });
    expect(screen.getByText("# 旧版纪要")).toBeVisible();
    expect(screen.getByText("核对飞书并继续")).toBeVisible();
    expect(
      screen.queryByRole("button", { name: /^(转写|重新转写|重试)$/ }),
    ).not.toBeInTheDocument();
    expect(apiMocks.start).toHaveBeenCalledTimes(1);
    expect(apiMocks.retry).not.toHaveBeenCalled();
  });

  it("does not offer an unsafe retry when an external write result is unknown", async () => {
    const unknownRun: ProcessingRun = {
      ...failedRun,
      error_code: "LARK_MINUTES_RESULT_UNKNOWN",
      error_message: "飞书妙记创建结果未知",
      error_retryable: false,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([unknownRun]);
    apiMocks.getRun.mockResolvedValue(detail(unknownRun));

    render(<EpisodeProcessingPanel item={item} />);

    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    expect(
      screen.queryByRole("button", { name: "重试" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "重新转写" }),
    ).not.toBeInTheDocument();
    expect(apiMocks.start).not.toHaveBeenCalled();
  });

  it("allows v2 restart after a legacy local Runtime result is unknown", async () => {
    const runtimeUnknownRun: ProcessingRun = {
      ...failedRun,
      error_code: "RUNTIME_RESULT_UNKNOWN",
      error_message: "本地 Codex Runtime 结果未知",
      error_retryable: false,
    };
    const pendingRun: ProcessingRun = {
      ...runtimeUnknownRun,
      id: 64,
      pipeline_version: "focus-processing-v2",
      status: "queued",
      current_step: "transcription",
      error_code: undefined,
      error_message: undefined,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([runtimeUnknownRun]);
    apiMocks.getRun.mockResolvedValue(detail(runtimeUnknownRun));
    apiMocks.start.mockResolvedValue({
      run: pendingRun,
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    });

    renderWithPrimaryAction();

    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    fireEvent.click(await screen.findByRole("button", { name: "重新转写" }));
    await waitFor(() =>
      expect(apiMocks.start).toHaveBeenCalledWith(item.episode_id),
    );
    expect(apiMocks.retry).not.toHaveBeenCalled();
  });

  it("shows a pending knowledge delivery separately from local completion", async () => {
    const completedRun: ProcessingRun = {
      ...failedRun,
      id: 61,
      status: "completed",
      current_step: "",
      error_code: undefined,
      error_message: undefined,
      error_retryable: false,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
    apiMocks.getRun.mockResolvedValue({
      run: completedRun,
      current_artifact: { ...artifact, run_id: completedRun.id },
      deliveries: [
        {
          id: 71,
          artifact_set_id: artifact.id,
          target: "archive",
          destination: "library",
          adapter_version: "v2",
          status: "pending",
          attempt_count: 1,
          error_retryable: false,
          created_at: "2026-08-24T08:06:00Z",
          updated_at: "2026-08-24T08:06:00Z",
        },
      ],
    });

    render(<EpisodeProcessingPanel item={item} />);
    await openProcessingDiagnostics();

    expect((await screen.findAllByText("已完成")).length).toBeGreaterThan(0);
    expect(screen.getByText("知识交付")).toBeVisible();
    expect(screen.getByText("archive · library · 未交付")).toBeVisible();
  });

  it("shows a cancellation warning and blocks retry while external work may continue", async () => {
    const cancelledRun: ProcessingRun = {
      ...failedRun,
      status: "cancelled",
      current_step: "",
      error_code: "cancelled_external_result_unknown",
      error_message:
        "已取消本机加工；飞书端任务可能继续，已创建的远端资源会保留。",
      error_retryable: false,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([cancelledRun]);
    apiMocks.getRun.mockResolvedValue(detail(cancelledRun));

    render(<EpisodeProcessingPanel item={item} />);
    await openProcessingDiagnostics();

    expect((await screen.findAllByText("已取消")).length).toBeGreaterThan(0);
    expect(
      screen.getByText("飞书端任务可能继续", { exact: false }),
    ).toBeVisible();
    expect(
      screen.queryByRole("button", { name: "重试" }),
    ).not.toBeInTheDocument();
  });

  it("allows a legacy restart when the backend confirms the transcript was stored", async () => {
    const cancelledRun: ProcessingRun = {
      ...failedRun,
      status: "cancelled",
      current_step: "",
      error_code: "cancelled_external_result_unknown",
      error_message: "旧版取消提示",
      error_retryable: false,
    };
    const pendingRun: ProcessingRun = {
      ...cancelledRun,
      id: 65,
      pipeline_version: "focus-processing-v2",
      status: "queued",
      current_step: "transcription",
      error_code: undefined,
      error_message: undefined,
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([cancelledRun]);
    apiMocks.getRun.mockResolvedValue({
      ...detail(cancelledRun),
      external_result_unresolved: false,
      action_suggestion: "飞书逐字稿已完整保存，可重新转写。",
    });
    apiMocks.start.mockResolvedValue({
      run: pendingRun,
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    });

    renderWithPrimaryAction();

    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    fireEvent.click(await screen.findByRole("button", { name: "重新转写" }));
    await waitFor(() =>
      expect(apiMocks.start).toHaveBeenCalledWith(item.episode_id),
    );
    expect(apiMocks.retry).not.toHaveBeenCalled();
  });

  it.each(["focus", "done"] as const)("tracks audio preparation after manual start in %s", async (queue) => {
    const pendingRun: ProcessingRun = {
      ...failedRun,
      id: 51,
      status: "queued",
      current_step: "audio_prepare",
      error_code: undefined,
      error_message: undefined,
      error_retryable: false,
    };
    apiMocks.getRun.mockResolvedValue({
      run: pendingRun,
      deliveries: [],
    });
    apiMocks.start.mockResolvedValue({
      run: pendingRun,
      reused_active: false,
      reused_successful: false,
      preparing_audio: true,
      audio_asset: {
        id: 51,
        episode_id: item.episode_id,
        status: "queued",
        size_bytes: 0,
        duration_seconds: 0,
        queued_at: "2026-08-24T09:00:00Z",
        created_at: "2026-08-24T09:00:00Z",
        updated_at: "2026-08-24T09:00:00Z",
      },
    });

    render(<EpisodeProcessingPanel item={{ ...item, queue_state: queue }} />);
    expect(await screen.findByText("尚未转写")).toBeVisible();

    fireEvent.click(await screen.findByRole("button", { name: "转写" }));
    await openProcessingDiagnostics();

    expect(screen.getAllByText("等待准备音频").length).toBeGreaterThan(0);
    expect(screen.getByText("正在准备音频")).toBeVisible();
    expect(screen.queryByText("你可以继续阅读 Show Notes。")).toBeNull();
    expect(screen.getByRole("button", { name: "取消任务" })).toBeEnabled();
    expect(apiMocks.start).toHaveBeenCalledWith(item.episode_id);
    expect(apiMocks.getRun).toHaveBeenCalledWith(pendingRun.id);
  });

  it("keeps all expected product entries visible while audio is preparing without a run yet", async () => {
    apiMocks.start.mockResolvedValue({
      reused_active: false,
      reused_successful: false,
      preparing_audio: true,
      audio_asset: {
        id: 52,
        episode_id: item.episode_id,
        status: "queued",
        size_bytes: 0,
        duration_seconds: 0,
        queued_at: "2026-08-24T09:00:00Z",
        created_at: "2026-08-24T09:00:00Z",
        updated_at: "2026-08-24T09:00:00Z",
      },
    });
    renderWithPrimaryAction();

    expect(await screen.findByText("尚未转写")).toBeVisible();
    fireEvent.click(await screen.findByRole("button", { name: "转写" }));

    expect(await screen.findByRole("tab", { name: "总结" })).toBeVisible();
    expect(screen.getByRole("tab", { name: "纪要" })).toBeVisible();
    expect(screen.getByRole("tab", { name: "逐字稿" })).toBeVisible();
    expect(screen.getByText("正在准备音频")).toBeVisible();
    expect(
      screen.getByText("总结，生成中", {
        selector: '[id^="processing-artifact-tab-state-"]',
      }),
    ).toBeVisible();
    expect(
      screen.getByText("纪要，生成中", {
        selector: '[id^="processing-artifact-tab-state-"]',
      }),
    ).toBeVisible();
    expect(
      screen.getByText("逐字稿，生成中", {
        selector: '[id^="processing-artifact-tab-state-"]',
      }),
    ).toBeVisible();
  });

  it("queues recoverable missing audio once and keeps the transcript readable", async () => {
    const initialRecovery: AudioRecoverySummary = {
      recoverable: true,
      can_retry: false,
    };
    const queuedRecovery: AudioRecoverySummary = {
      recoverable: true,
      status: "queued",
      can_retry: false,
      updated_at: "2026-09-01T05:00:00Z",
    };
    let transcriptReads = 0;
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getRun.mockResolvedValue(detail());
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string) =>
        Promise.resolve(
          kind === "transcript"
            ? transcriptContent(
                transcriptReads++ === 0 ? initialRecovery : queuedRecovery,
              )
            : {
                kind,
                content: "# 旧版纪要",
                sha256: "c".repeat(64),
                media_available: false,
              },
        ),
    );
    apiMocks.recoverAudio.mockResolvedValue({
      artifact_set_id: artifact.id,
      audio_recovery: queuedRecovery,
      queued: true,
      reused: false,
      already_available: false,
    });

    render(<EpisodeProcessingPanel item={item} />);
    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    fireEvent.click(screen.getByRole("tab", { name: "逐字稿" }));

    const recoverButton = await screen.findByRole("button", {
      name: "恢复音频",
    });
    expect(screen.getByText("正文段落")).toBeVisible();
    fireEvent.click(recoverButton);

    await waitFor(() =>
      expect(apiMocks.recoverAudio).toHaveBeenCalledWith(artifact.id),
    );
    expect(
      await screen.findByRole("button", { name: "已排队" }),
    ).toBeDisabled();
    expect(screen.getByText("恢复已排队")).toBeVisible();
    expect(screen.getByText("正文段落")).toBeVisible();

    fireEvent.click(screen.getByRole("button", { name: "已排队" }));
    expect(apiMocks.recoverAudio).toHaveBeenCalledTimes(1);
  });

  it("shows downloading and terminal failure without replacing transcript text", async () => {
    const cases: Array<{
      name: string;
      recovery: AudioRecoverySummary;
      button?: string;
      label: string;
    }> = [
      {
        name: "downloading",
        recovery: {
          recoverable: true,
          status: "downloading",
          can_retry: false,
        },
        button: "恢复中",
        label: "正在恢复音频",
      },
      {
        name: "terminal failure",
        recovery: {
          recoverable: true,
          status: "failed",
          error_code: "AUDIO_RECOVERY_DIGEST_MISMATCH",
          error_message: "远端音频与目标产物不一致，无法恢复。",
          can_retry: false,
        },
        label: "音频恢复失败",
      },
      {
        name: "unavailable",
        recovery: {
          recoverable: false,
          error_code: "AUDIO_RECOVERY_CHECKPOINT_MISSING",
          error_message: "没有可用的受保护恢复来源。",
          can_retry: false,
        },
        label: "音频暂不可恢复",
      },
	    ];

	    for (const testCase of cases) {
	      apiMocks.listEpisodeRuns.mockReset();
	      apiMocks.getRun.mockReset();
	      apiMocks.getArtifactContent.mockReset();
	      apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
	      apiMocks.getRun.mockResolvedValue(detail());
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) =>
          Promise.resolve(
            kind === "transcript"
              ? transcriptContent(testCase.recovery)
              : {
                  kind,
                  content: "# 旧版纪要",
                  sha256: "c".repeat(64),
                  media_available: false,
	              },
	          ),
	      );

	      const { unmount } = render(<EpisodeProcessingPanel item={item} />);
      expect(await screen.findByText("# 旧版纪要")).toBeVisible();
      fireEvent.click(screen.getByRole("tab", { name: "逐字稿" }));
      expect(await screen.findByText(testCase.label)).toBeVisible();
      expect(screen.getByText("正文段落")).toBeVisible();
      if (testCase.button) {
        expect(
          screen.getByRole("button", { name: testCase.button }),
        ).toBeDisabled();
      } else {
        expect(
          screen.queryByRole("button", { name: "重试恢复" }),
        ).not.toBeInTheDocument();
      }
      unmount();
    }
  });

  it("offers an explicit retry and adopts media only after the transcript read confirms it", async () => {
    const failedRecovery: AudioRecoverySummary = {
      recoverable: true,
      status: "failed",
      error_code: "AUDIO_RECOVERY_DOWNLOAD_FAILED",
      error_message: "下载暂时失败，请稍后重试。",
      can_retry: true,
    };
    const queuedRecovery: AudioRecoverySummary = {
      recoverable: true,
      status: "queued",
      can_retry: false,
    };
    let transcriptReads = 0;
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getRun.mockResolvedValue(detail());
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string) =>
        Promise.resolve(
          kind === "transcript"
            ? transcriptContent(
                transcriptReads++ === 0 ? failedRecovery : queuedRecovery,
              )
            : {
                kind,
                content: "# 旧版纪要",
                sha256: "c".repeat(64),
                media_available: false,
              },
        ),
    );
    apiMocks.recoverAudio.mockResolvedValue({
      artifact_set_id: artifact.id,
      audio_recovery: queuedRecovery,
      queued: true,
      reused: false,
      already_available: false,
    });

    render(<EpisodeProcessingPanel item={item} />);
    expect(await screen.findByText("# 旧版纪要")).toBeVisible();
    fireEvent.click(screen.getByRole("tab", { name: "逐字稿" }));
    expect(await screen.findByText("音频恢复失败")).toBeVisible();
    expect(screen.getByText("下载暂时失败，请稍后重试。")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "重试恢复" }));
    await waitFor(() =>
      expect(apiMocks.recoverAudio).toHaveBeenCalledTimes(1),
    );
    expect(
      await screen.findByRole("button", { name: "已排队" }),
    ).toBeDisabled();
    expect(screen.getByText("正文段落")).toBeVisible();
  });

  it.each([
    ["disabled", "自动压缩已关闭 · 已跳过"],
    ["low_bitrate", "自动压缩已开启 · 已跳过，原音频码率已较低"],
    ["completed:15172129:8123456", "自动压缩已开启 · 压缩成功，15.17 MB → 8.12 MB"],
  ])("shows the recorded compression decision %s", async (outcome, label) => {
    const events = [{ id: 8, kind: "milestone", step: `audio_compression_${outcome}`, occurred_at: failedRun.updated_at }];
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getRun.mockResolvedValue({ ...detail(), events });
    render(<EpisodeProcessingPanel item={item} />);
    const list = await screen.findByRole("list", { name: /运行步骤/ });
    expect(list).toHaveTextContent(label);
  });

  it("opens a failed run at its newest event and preserves distinct attempts", async () => {
    const events = [
      { id: 7, kind: "created", step: "", occurred_at: failedRun.created_at },
      { id: 9, kind: "failed", step: "transcription", occurred_at: failedRun.updated_at, error_code: "result_unknown" },
      { id: 8, kind: "started", step: "transcription", occurred_at: "2026-08-24T08:03:10Z", attempt: 2 },
    ];
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getRun.mockResolvedValue({ ...detail(), events });
    render(<EpisodeProcessingPanel item={item} />);
    const list = await screen.findByRole("list", { name: "运行步骤，最新在前" });
    expect([...list.querySelectorAll("time")].map(time => time.dateTime)).toEqual([
      events[1].occurred_at, events[2].occurred_at, events[0].occurred_at,
    ]);
    expect(list).toHaveTextContent("result_unknown");
    expect(list).toHaveTextContent("第 2 次尝试");
    const toggle = screen.getByRole("button", { name: "运行日志" });
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "false");
  });
});
