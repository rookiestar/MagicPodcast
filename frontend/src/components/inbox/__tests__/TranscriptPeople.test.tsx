import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderToString } from "react-dom/server";
import { parseEpisodeRoute, useLocationHref } from "@/lib/navigation";
import TranscriptAudioPlayer from "../TranscriptAudioPlayer";
import { episodeCopilotApi, PersonPreparationFailure } from "@/lib/api/episodeCopilot";
import type {
  EpisodePeoplePayload,
  EpisodePersonCandidate,
} from "@/types/episodeCopilot";

vi.mock("@/lib/api/episodeCopilot", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api/episodeCopilot")>()),
  episodeCopilotApi: {
    getPeople: vi.fn(),
    preparePeople: vi.fn(),
    peopleDrafts: vi.fn(),
    reviewPeople: vi.fn(),
    manualPerson: vi.fn(),
  },
}));
const segments = [
  {
    order: 1,
    speaker: "Speaker 1",
    start_ms: 0,
    text: "我是小林，今天聊工作。",
  },
  { order: 2, speaker: "Speaker 1", start_ms: 5000, text: "应该保持休息。" },
];
const empty: EpisodePeoplePayload = {
  episode_id: 7,
  source_version: "artifact-8",
  revision: 0,
  index_ready: false,
  people: [],
  attributions: [],
};
const proposal: EpisodePeoplePayload = {
  ...empty,
  revision: 1,
  draft: {
    id: 1,
    revision: 1,
    source_version: "artifact-8",
    outdated: false,
    matches: [
      {
        key: "host",
        display_name: "小林",
        role: "host",
        speaker_label: "Speaker 1",
        orders: [1, 2],
        selected: true,
        uncertain: false,
      },
    ],
  },
};
const applied: EpisodePeoplePayload = {
  ...proposal,
  revision: 3,
  index_ready: true,
  people: [
    {
      id: 9,
      display_name: "林老师",
      aliases: [],
      identity_note: "",
      role: "host",
      status: "confirmed",
      status_reason: "",
    },
  ],
  attributions: segments.map((s) => ({
    id: s.order,
    person_id: 9,
    display_name: "林老师",
    source_kind: "transcript",
    source_version: "artifact-8",
    fragment_order: s.order,
    speaker_label: s.speaker,
    start_ms: s.start_ms,
    text: s.text,
    status: "confirmed",
    user_confirmed: true,
  })),
};
function Player({ mediaAvailable = false }: { mediaAvailable?: boolean } = {}) {
  return (
    <TranscriptAudioPlayer
      episodeId={7}
      artifactSetId={8}
      segments={segments}
      mediaAvailable={mediaAvailable}
      playbackRate={1}
      onPlaybackRateChange={() => {}}
    />
  );
}

function RoutedPlayer() {
  const href = useLocationHref();
  return (
    <TranscriptAudioPlayer
      episodeId={7}
      artifactSetId={8}
      segments={segments}
      mediaAvailable={false}
      playbackRate={1}
      onPlaybackRateChange={() => {}}
      routeState={parseEpisodeRoute(href)}
    />
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(empty);
  vi.mocked(episodeCopilotApi.peopleDrafts).mockResolvedValue([]);
  vi.mocked(episodeCopilotApi.preparePeople).mockResolvedValue(proposal);
});
describe("逐字稿人物确认", () => {
  it("opens and locates a person from URL through reads only", async () => {
    window.history.replaceState(
      {},
      "",
      "/episodes/7?tab=transcript&artifact=transcript&panel=people&person=9",
    );
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(applied);
    render(<RoutedPlayer />);
    expect(
      await screen.findByRole("dialog", { name: "人物与发言核对" }),
    ).toBeVisible();
    await waitFor(() =>
      expect(document.querySelector('[data-person-id="9"]')).toHaveAttribute(
        "aria-current",
        "true",
      ),
    );
    expect(episodeCopilotApi.preparePeople).not.toHaveBeenCalled();
    expect(episodeCopilotApi.reviewPeople).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "关闭人物核对" }));
    await waitFor(() =>
      expect(new URLSearchParams(window.location.search).has("panel")).toBe(
        false,
      ),
    );
    expect(new URLSearchParams(window.location.search).has("person")).toBe(
      false,
    );
    window.history.replaceState({}, "", "/inbox");
  });

  it("keeps suggestions separate, saves edits and applies only on explicit confirmation", async () => {
    const change = vi.fn();
    window.addEventListener("episode-people-changed", change);
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
    fireEvent.click(await screen.findByRole("button", { name: "编辑匹配 小林" }));
    const name = await screen.findByRole("textbox", { name: "姓名 host" });
    expect(screen.getAllByRole("button", { name: "Speaker 1" })).toHaveLength(
      2,
    );
    expect(change).not.toHaveBeenCalled();
    fireEvent.change(name, { target: { value: "林老师" } });
    fireEvent.doubleClick(screen.getAllByRole("button", { name: "Speaker 1" })[0]);
    expect(screen.queryByRole("dialog", { name: "编辑发言人物" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "关闭人物核对" }));
    expect(screen.queryByRole("dialog", { name: "人物与发言核对" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "继续编辑" }));
    expect(screen.getByRole("textbox", { name: "姓名 host" })).toHaveValue("林老师");
    vi.mocked(episodeCopilotApi.reviewPeople).mockResolvedValueOnce({
      ...proposal,
      revision: 2,
      draft: {
        ...proposal.draft!,
        revision: 2,
        matches: [{ ...proposal.draft!.matches[0], display_name: "林老师" }],
      },
    });
    fireEvent.click(screen.getByRole("button", { name: "保存草稿" }));
    await waitFor(() =>
      expect(episodeCopilotApi.reviewPeople).toHaveBeenCalledWith(
        7,
        expect.objectContaining({
          matches: [expect.objectContaining({ display_name: "林老师" })],
        }),
        false,
      ),
    );
    expect(screen.getAllByRole("button", { name: "Speaker 1" })).toHaveLength(
      2,
    );
    vi.mocked(episodeCopilotApi.reviewPeople).mockResolvedValueOnce(applied);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "确认并应用" }),
      ).not.toBeDisabled(),
    );
    fireEvent.click(screen.getByRole("button", { name: "确认并应用" }));
    await waitFor(() =>
      expect(screen.getAllByRole("button", { name: "林老师" })).toHaveLength(2),
    );
    expect(change).toHaveBeenCalledTimes(1);
    window.removeEventListener("episode-people-changed", change);
  });

  it("closes the review modal after a successful apply", async () => {
    vi.mocked(episodeCopilotApi.reviewPeople).mockResolvedValue(applied);
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
    const dialog = await screen.findByRole("dialog", {
      name: "人物与发言核对",
    });

    fireEvent.click(screen.getByRole("button", { name: "确认并应用" }));

    await waitFor(() => expect(episodeCopilotApi.reviewPeople).toHaveBeenCalled());
    await waitFor(() => expect(dialog).not.toBeVisible());
  });

  it("closes a routed dirty review without triggering the discard guard", async () => {
    window.history.replaceState(
      {},
      "",
      "/episodes/7?tab=transcript&artifact=transcript&panel=people",
    );
    const confirm = vi.fn(() => false);
    const originalConfirm = window.confirm;
    Object.defineProperty(window, "confirm", {
      configurable: true,
      value: confirm,
    });
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(proposal);
    vi.mocked(episodeCopilotApi.reviewPeople).mockResolvedValue(applied);
    render(<RoutedPlayer />);
    const dialog = await screen.findByRole("dialog", {
      name: "人物与发言核对",
    });
    fireEvent.click(screen.getByRole("button", { name: "编辑匹配 小林" }));
    fireEvent.change(screen.getByRole("textbox", { name: "姓名 host" }), {
      target: { value: "林老师" },
    });

    fireEvent.click(screen.getByRole("button", { name: "确认并应用" }));

    await waitFor(() => expect(episodeCopilotApi.reviewPeople).toHaveBeenCalled());
    await waitFor(() => expect(dialog).not.toBeVisible());
    expect(confirm).not.toHaveBeenCalled();
    expect(new URLSearchParams(window.location.search).has("panel")).toBe(false);
    Object.defineProperty(window, "confirm", {
      configurable: true,
      value: originalConfirm,
    });
    window.history.replaceState({}, "", "/inbox");
  });

  it("supports direct manual naming, cancellation and fragment scope without a prior recognition", async () => {
    render(<Player />);
    await waitFor(() => expect(episodeCopilotApi.getPeople).toHaveBeenCalled());
    fireEvent.doubleClick(
      screen.getAllByRole("button", { name: "Speaker 1" })[0],
    );
    let dialog = screen.getByRole("dialog", { name: "编辑发言人物" });
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "姓名或称呼" }),
      { target: { value: "小林" } },
    );
    fireEvent.blur(within(dialog).getByRole("textbox", { name: "姓名或称呼" }));
    expect(episodeCopilotApi.manualPerson).not.toHaveBeenCalled();
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    fireEvent.click(
      screen.getByRole("button", { name: "编辑Speaker 1，片段 1" }),
    );
    dialog = screen.getByRole("dialog");
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "姓名或称呼" }),
      { target: { value: "林老师" } },
    );
    fireEvent.click(within(dialog).getByRole("radio", { name: "仅此段" }));
    vi.mocked(episodeCopilotApi.manualPerson).mockResolvedValue({
      ...applied,
      attributions: applied.attributions.slice(0, 1),
    });
    fireEvent.click(
      within(dialog).getByRole("button", { name: "确认应用" }),
    );
    await waitFor(() =>
      expect(episodeCopilotApi.manualPerson).toHaveBeenCalledWith(
        7,
        expect.objectContaining({
          fragment_order: 1,
          scope: "fragment",
          person_id: 0,
          display_name: "林老师",
          revision: 0,
          source_version: "artifact-8",
        }),
      ),
    );
    await screen.findByRole("button", { name: "林老师" });
    expect(
      screen.getByRole("button", { name: "Speaker 1" }),
    ).toBeInTheDocument();
  });
  it("keeps the transcript readable during slow recognition and ignores a cancelled result", async () => {
    let finish!: (p: EpisodePeoplePayload) => void;
    vi.mocked(episodeCopilotApi.preparePeople).mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
    expect(screen.getByText(segments[0].text)).toBeVisible();
    fireEvent.click(await screen.findByRole("button", { name: "取消识别" }));
    await act(async () => finish(proposal));
    expect(
      screen.queryByRole("textbox", { name: "姓名 host" }),
    ).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Speaker 1" })).toHaveLength(
      2,
    );
  });
  it("distinguishes an old applied record from a later manual correction", async () => {
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue({
      ...applied,
      draft: {
        ...proposal.draft!,
        matches: [
          {
            ...proposal.draft!.matches[0],
            person_id: 9,
            display_name: "林老师",
            applied: true,
            selected: false,
          },
        ],
      },
      attributions: [
        { ...applied.attributions[0], person_id: 10, display_name: "另一位" },
        applied.attributions[1],
      ],
    });
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "管理" }));
    expect(screen.getByText(/曾应用，当前归属已有调整/)).toBeInTheDocument();
    expect(screen.getByText(/当前：另一位、林老师/)).toBeInTheDocument();
  });
  it("editing a speaker does not arm or play an available audio stream", async () => {
    const play = vi
      .spyOn(HTMLMediaElement.prototype, "play")
      .mockResolvedValue();
    const { container } = render(<Player mediaAvailable />);
    await waitFor(() => expect(episodeCopilotApi.getPeople).toHaveBeenCalled());
    fireEvent.doubleClick(
      screen.getAllByRole("button", { name: "Speaker 1" })[0],
    );
    expect(
      screen.getByRole("dialog", { name: "编辑发言人物" }),
    ).toBeInTheDocument();
    expect(container.querySelector("audio")).not.toHaveAttribute("src");
    expect(play).not.toHaveBeenCalled();
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    play.mockRestore();
  });
});

it("lists an unknown speaker in a modal and supports manual naming without recognition", async () => {
  render(<Player />);
  fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
  const dialog = screen.getByRole("dialog", { name: "人物与发言核对" });
  expect(dialog).toHaveAttribute("aria-modal", "true");
  expect(within(dialog).getByText("姓名待确认")).toBeVisible();
  expect(episodeCopilotApi.preparePeople).not.toHaveBeenCalled();
  fireEvent.click(within(dialog).getByRole("button", { name: "填写姓名" }));
  expect(screen.getByRole("dialog", { name: "编辑发言人物" })).toBeVisible();
  fireEvent.keyDown(screen.getByRole("dialog", { name: "编辑发言人物" }), { key: "Escape" });
  expect(dialog).toBeVisible();
});
it("keeps a running request alive when closing and reopening the modal", async () => {
  let complete!: (p: EpisodePeoplePayload) => void;
  vi.mocked(episodeCopilotApi.preparePeople).mockImplementation(() => new Promise(resolve => { complete = resolve; }));
  render(<Player />);
  fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
  fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
  const signal = vi.mocked(episodeCopilotApi.preparePeople).mock.calls[0][1];
  fireEvent.keyDown(screen.getByRole("dialog", { name: "人物与发言核对" }), { key: "Escape" });
  expect(signal?.aborted).toBe(false);
  fireEvent.click(screen.getByRole("button", { name: "查看进度" }));
  expect(episodeCopilotApi.preparePeople).toHaveBeenCalledTimes(1);
  await act(async () => complete(proposal));
  expect(screen.getByRole("button", { name: "编辑匹配 小林" })).toBeVisible();
});

describe("人物识别进度与恢复", () => {
  it("shows real phases, keeps the same request when hidden and cancels before readback", async () => {
    let report!: NonNullable<Parameters<typeof episodeCopilotApi.preparePeople>[2]>;
    let resolve!: (value: EpisodePeoplePayload) => void;
    let signal!: AbortSignal;
    vi.mocked(episodeCopilotApi.preparePeople).mockImplementation((_id, s, callback) => {
      report = callback!; signal = s!;
      return new Promise(done => { resolve = done; });
    });
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    expect(episodeCopilotApi.preparePeople).not.toHaveBeenCalled();
    const start = screen.getByRole("button", { name: "开始识别" });
    fireEvent.click(start); fireEvent.click(start);
    expect(episodeCopilotApi.preparePeople).toHaveBeenCalledTimes(1);
    act(() => report({ type: "stage", episode_id: 7, request_id: "a", source_version: "artifact-8", stage: "identify" }));
    expect(screen.getByText("正在连接识别服务")).toBeInTheDocument();
    expect(within(screen.getByRole("region", { name: "人物识别进度" })).getAllByRole("listitem")).toHaveLength(3);
    expect(screen.queryByText("核对发言归属")).not.toBeInTheDocument();
    act(() => report({ type: "runtime", episode_id: 7, request_id: "a", source_version: "artifact-8", runtime: { phase: "ready", last_activity_age_ms: 0 } }));
    expect(screen.getByText("已提交，等待识别结果")).toBeInTheDocument();
    act(() => report({ type: "heartbeat", episode_id: 7, request_id: "a", source_version: "artifact-8" }));
    expect(screen.getByText("已提交，等待识别结果")).toBeInTheDocument();
    act(() => report({ type: "runtime", episode_id: 7, request_id: "a", source_version: "artifact-8", runtime: { phase: "reconnecting", will_retry: true } }));
    expect(screen.getByText("连接暂时中断，正在重连")).toBeInTheDocument();
    act(() => report({ type: "runtime", episode_id: 7, request_id: "a", source_version: "artifact-8", runtime: { phase: "generating" } }));
    expect(screen.getByText("正在生成建议")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "关闭人物核对" }));
    expect(signal.aborted).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "查看进度" }));
    expect(screen.getByText("正在生成建议")).toBeInTheDocument();
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValueOnce(empty);
    fireEvent.click(screen.getByRole("button", { name: "取消识别" }));
    expect(signal.aborted).toBe(true);
    await screen.findByText(/已请求取消/);
    await act(async () => resolve(proposal));
    expect(screen.queryByRole("button", { name: "编辑匹配 小林" })).not.toBeInTheDocument();
    expect(episodeCopilotApi.preparePeople).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["stalled_before_output", "上次识别迟迟没有开始输出"],
    ["stalled_during_output", "上次识别输出中途停住了"],
  ])("explains %s while retrying and keeps the request number after failure", async (classification, reason) => {
    let report!: NonNullable<Parameters<typeof episodeCopilotApi.preparePeople>[2]>;
    let reject!: (error: Error) => void;
    vi.mocked(episodeCopilotApi.preparePeople).mockImplementation((_id, _signal, callback) => {
      report = callback!;
      return new Promise((_resolve, fail) => { reject = fail; });
    });
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
    const event = { type: "runtime" as const, episode_id: 7, request_id: "req-retry", source_version: "artifact-8" };
    act(() => report({ ...event, runtime: { phase: "retrying", classification } }));
    expect(screen.getByText("正在自动重试")).toBeVisible();
    expect(screen.getByText(reason)).toBeVisible();
    expect(screen.getByText("识别编号 req-retry")).toBeVisible();
    act(() => report({ ...event, runtime: { phase: "ready" } }));
    expect(screen.getByText(reason)).toBeVisible();

    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValueOnce(empty);
    await act(async () => reject(new PersonPreparationFailure({
      message: "识别输出中途停住了，请核对已保存结果后重试。",
      classification: "stalled_during_output",
      requestId: event.request_id,
    })));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("识别输出中途停住了");
    expect(alert).toHaveTextContent("本次已自动重试");
    expect(alert).toHaveTextContent("识别编号 req-retry");
    expect(screen.getByText("已核对：本次未生成新草稿，已有结果保留。")).toBeVisible();
    expect(episodeCopilotApi.preparePeople).toHaveBeenCalledTimes(1);
  });

  it("recovers a committed draft after losing completion without applying or rerunning", async () => {
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    vi.mocked(episodeCopilotApi.preparePeople).mockRejectedValueOnce(new Error("disconnected"));
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValueOnce(proposal);
    fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
    await screen.findByText("已核对：草稿已保存，等待你确认");
    expect(screen.getAllByRole("button", { name: "Speaker 1" })).toHaveLength(2);
    expect(episodeCopilotApi.reviewPeople).not.toHaveBeenCalled();
    expect(episodeCopilotApi.preparePeople).toHaveBeenCalledTimes(1);
  });

  it("keeps the specific failure and its request id while the readback proves no new draft", async () => {
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    vi.mocked(episodeCopilotApi.preparePeople).mockRejectedValueOnce(
      new PersonPreparationFailure({
        message: "识别服务暂时无法连接，已有结果保留，可稍后重试。",
        code: "PERSON_RUNTIME_UNAVAILABLE",
        classification: "runtime_unavailable",
        retryable: true,
        requestId: "abc123def4567890",
      }),
    );
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValueOnce(empty);
    fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
    await screen.findByText(/识别服务暂时无法连接，已有结果保留，可稍后重试。/);
    expect(screen.getByText(/识别编号 abc123def4567890/)).toBeInTheDocument();
    await screen.findByText("已核对：本次未生成新草稿，已有结果保留。");
    expect(screen.queryByText("已核对：草稿已保存，等待你确认")).not.toBeInTheDocument();
    expect(episodeCopilotApi.preparePeople).toHaveBeenCalledTimes(1);
  });

  it("reports stale waiting honestly instead of fabricating progress", async () => {
    let report!: NonNullable<Parameters<typeof episodeCopilotApi.preparePeople>[2]>;
    vi.mocked(episodeCopilotApi.preparePeople).mockImplementation((_id, _signal, callback) => {
      report = callback!;
      return new Promise(() => {});
    });
    const view = render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
    await screen.findByText("正在连接识别服务");
    act(() => report({ type: "stage", episode_id: 7, request_id: "a", source_version: "artifact-8", stage: "identify" }));
    const runtime = (phase: "ready" | "generating" | "reconnecting") => act(() => report({
      type: "runtime", episode_id: 7, request_id: "a", source_version: "artifact-8",
      runtime: { phase, last_activity_age_ms: 0 },
    }));
    runtime("ready");
    act(() => report({ type: "heartbeat", episode_id: 7, request_id: "a", source_version: "artifact-8" }));
    expect(screen.getByText("已提交，等待识别结果")).toBeVisible();
    runtime("generating");
    expect(screen.getByText("正在生成建议")).toBeVisible();
    expect(screen.queryByText(/最近收到服务活动/)).not.toBeInTheDocument();
    runtime("reconnecting");
    expect(screen.getByText("连接暂时中断，正在重连")).toBeVisible();
    view.unmount();
  });

  it("blocks retry until uncertain persistence is read back successfully", async () => {
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    vi.mocked(episodeCopilotApi.preparePeople).mockRejectedValueOnce(new Error("disconnected"));
    vi.mocked(episodeCopilotApi.getPeople).mockRejectedValueOnce(new Error("offline"));
    fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
    await screen.findByText(/结果状态尚未确认/);
    expect(screen.getByRole("button", { name: "开始识别" })).toBeDisabled();
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValueOnce(empty);
    fireEvent.click(screen.getByRole("button", { name: "重新读取" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "开始识别" })).toBeEnabled());
    expect(episodeCopilotApi.preparePeople).toHaveBeenCalledTimes(1);
  });

  it("cancels on leaving an episode and ignores its late completion", async () => {
    let resolve!: (value: EpisodePeoplePayload) => void;
    let signal!: AbortSignal;
    vi.mocked(episodeCopilotApi.preparePeople).mockImplementation((_id, s) => {
      signal = s!; return new Promise(done => { resolve = done; });
    });
    const view = render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue({ ...empty, episode_id: 9, source_version: "artifact-10" });
    view.rerender(<TranscriptAudioPlayer episodeId={9} artifactSetId={10} segments={segments} mediaAvailable={false} playbackRate={1} onPlaybackRateChange={() => {}} />);
    expect(signal.aborted).toBe(true);
    await act(async () => resolve(proposal));
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    expect(screen.queryByRole("button", { name: "编辑匹配 小林" })).not.toBeInTheDocument();
  });
});

it("keeps recognition running when collapsed and opens the finished draft", async () => {
  let finish!: (value: EpisodePeoplePayload) => void;
  vi.mocked(episodeCopilotApi.preparePeople).mockImplementation(
    () => new Promise(resolve => { finish = resolve; }),
  );
  render(<Player />);
  fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
  fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
  fireEvent.click(screen.getByRole("button", { name: "收起" }));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  await act(async () => { finish(proposal); });
  fireEvent.click(await screen.findByRole("button", { name: "继续核对" }));
  expect(screen.getByRole("button", { name: "确认并应用" })).toBeEnabled();
});

it("cannot apply or edit a current server draft while displaying another source version", async () => {
  vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue({ ...proposal,
    source_version: "artifact-99", draft: { ...proposal.draft!, source_version: "artifact-99" } });
  render(<Player />);
  fireEvent.click(await screen.findByRole("button", { name: "继续核对" }));
  expect(screen.getByRole("button", { name: "确认并应用" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "编辑匹配 小林" })).toBeDisabled();
  expect(screen.getByText(/来源已变化/)).toBeInTheDocument();
  expect(screen.getByText("本次将更新 0 段发言")).toBeInTheDocument();
  expect(episodeCopilotApi.reviewPeople).not.toHaveBeenCalled();
});

it("keeps manual entry available when identification saves an empty draft", async () => {
  vi.mocked(episodeCopilotApi.preparePeople).mockResolvedValue({ ...proposal, draft: { ...proposal.draft!, matches: [] } });
  render(<Player />);
  fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
  expect(episodeCopilotApi.preparePeople).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "开始识别" }));
  await screen.findByText("没有识别出可核对的人物，可直接编辑逐字稿中的 Speaker。");
  expect(screen.getByRole("button", { name: "填写姓名" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "确认并应用" })).toBeDisabled();
});

it("submits only the selected fragments and preserves edits after a revision conflict", async () => {
  vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(proposal);
  vi.mocked(episodeCopilotApi.reviewPeople).mockRejectedValue(new Error("人物资料已更新，请重新核对"));
  render(<Player />);
  fireEvent.click(await screen.findByRole("button", { name: "继续核对" }));
  fireEvent.click(screen.getByText("核对匹配范围 · 主持人 · 2 段"));
  fireEvent.click(screen.getByRole("checkbox", { name: "应该保持休息。" }));
  expect(screen.getByText("本次将更新 1 段发言")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "确认并应用" }));
  await screen.findByText("人物资料已更新，请重新核对");
  expect(episodeCopilotApi.reviewPeople).toHaveBeenCalledWith(7, expect.objectContaining({ matches: [expect.objectContaining({ orders: [1] })] }), true);
  fireEvent.click(screen.getByRole("button", { name: "重新读取" }));
  await screen.findByText("草稿尚未保存，请先保存或放弃修改。");
  expect(screen.getByText("本次将更新 1 段发言")).toBeInTheDocument();
  expect(episodeCopilotApi.getPeople).toHaveBeenCalledTimes(1);
});

it("retains expanded evidence when locating the transcript and reopening review", async () => {
  vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(proposal);
  render(<Player />);
  fireEvent.click(await screen.findByRole("button", { name: "继续核对" }));
  const summary = screen.getByText("核对匹配范围 · 主持人 · 2 段");
  fireEvent.click(summary);
  expect(summary.closest("details")).toHaveAttribute("open");
  fireEvent.click(screen.getAllByRole("button", { name: "定位 / 试听" })[0]);
  expect(screen.queryByRole("dialog", { name: "人物与发言核对" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "继续核对" }));
  expect(screen.getByText("核对匹配范围 · 主持人 · 2 段").closest("details")).toHaveAttribute("open");
});

it("refreshes history after recovering a newly persisted draft", async () => {
  const recovered = { ...proposal, revision: 2, draft: { ...proposal.draft!, id: 2, revision: 2 } };
  vi.mocked(episodeCopilotApi.getPeople).mockResolvedValueOnce(proposal).mockResolvedValue(recovered);
  vi.mocked(episodeCopilotApi.peopleDrafts).mockResolvedValueOnce([proposal.draft!]).mockResolvedValue([recovered.draft, proposal.draft!]);
  vi.mocked(episodeCopilotApi.preparePeople).mockRejectedValueOnce(new Error("lost completion"));
  render(<Player />);
  fireEvent.click(await screen.findByRole("button", { name: "继续核对" }));
  fireEvent.click(screen.getByRole("button", { name: "重新识别" }));
  await screen.findByText("已核对：草稿已保存，等待你确认");
  await waitFor(() => expect(screen.getByRole("combobox", { name: "选择识别记录" })).toHaveValue("2"));
  expect(screen.getByRole("option", { name: "记录 1" })).toBeInTheDocument();
  expect(episodeCopilotApi.preparePeople).toHaveBeenCalledTimes(1);
});

it("does not mistake the existing latest draft for a new result when reviewing history", async () => {
  const latest = { ...proposal, revision: 2, draft: { ...proposal.draft!, id: 2, revision: 2 } };
  vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(latest);
  vi.mocked(episodeCopilotApi.peopleDrafts).mockResolvedValue([latest.draft, proposal.draft!]);
  vi.mocked(episodeCopilotApi.preparePeople).mockRejectedValueOnce(new Error("recognition failed before saving"));
  render(<Player />);
  fireEvent.click(await screen.findByRole("button", { name: "继续核对" }));
  fireEvent.change(await screen.findByRole("combobox", { name: "选择识别记录" }), { target: { value: "1" } });
  expect(screen.getByRole("combobox", { name: "选择识别记录" })).toHaveValue("1");
  fireEvent.click(screen.getByRole("button", { name: "重新识别" }));
  await screen.findByText("识别连接中断，请核对已保存结果。");
  await screen.findByText("已核对：本次未生成新草稿，已有结果保留。");
  expect(screen.queryByText("已核对：草稿已保存，等待你确认")).not.toBeInTheDocument();
  expect(screen.getByRole("combobox", { name: "选择识别记录" })).toHaveValue("2");
  expect(episodeCopilotApi.preparePeople).toHaveBeenCalledTimes(1);
});

describe("局部匹配的管理入口与初始服务端渲染", () => {
  const person = (id: number, display_name: string): EpisodePersonCandidate => ({
    id,
    display_name,
    aliases: [],
    identity_note: "",
    role: "host",
    status: "confirmed",
    status_reason: "",
  });
  const attribution = (id: number, person_id: number, display_name: string, order: number) => ({
    id,
    person_id,
    display_name,
    source_kind: "manual",
    source_version: "artifact-8",
    fragment_order: order,
    speaker_label: "Speaker 1",
    start_ms: segments[order - 1].start_ms,
    text: segments[order - 1].text,
    status: "confirmed",
    user_confirmed: true,
  });
  const partial: EpisodePeoplePayload = {
    ...empty,
    revision: 2,
    index_ready: true,
    people: [person(9, "林老师")],
    attributions: [attribution(2, 9, "林老师", 2)],
  };
  const split: EpisodePeoplePayload = {
    ...empty,
    revision: 2,
    index_ready: true,
    people: [person(9, "林老师"), person(10, "王老师")],
    attributions: [attribution(1, 9, "林老师", 1), attribution(2, 10, "王老师", 2)],
  };

  it("renders the player server-side while people management is closed", () => {
    const html = renderToString(<Player />);
    expect(html).toContain("人物与发言");
    expect(html).not.toContain("人物与发言核对");
    expect(html).not.toContain("dialog");
  });

  it("opens the applied fragment when editing a partially matched speaker row", async () => {
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(partial);
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "管理" }));
    expect(screen.getByText("局部已应用")).toBeInTheDocument();
    expect(screen.getByText("2 段发言 · 已应用 1 段，其余 1 段待确认")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "修改「林老师」" }));
    const dialog = screen.getByRole("dialog", { name: "编辑发言人物" });
    expect(within(dialog).getByText("Speaker 1 · 片段 2")).toBeInTheDocument();
    expect(within(dialog).getByRole("textbox", { name: "姓名或称呼" })).toHaveValue("林老师");
    expect(within(dialog).getByRole("radio", { name: "仅此段" })).toBeChecked();
    const unmatch = within(dialog).getByRole("button", { name: "解除匹配" });
    expect(unmatch).toBeEnabled();
    vi.mocked(episodeCopilotApi.manualPerson).mockResolvedValue({ ...empty, revision: 3 });
    fireEvent.click(unmatch);
    await waitFor(() =>
      expect(episodeCopilotApi.manualPerson).toHaveBeenCalledWith(
        7,
        expect.objectContaining({
          fragment_order: 2,
          scope: "fragment",
          clear: true,
        }),
      ),
    );
    await screen.findByRole("button", { name: "填写姓名" });
    expect(screen.queryByRole("dialog", { name: "编辑发言人物" })).not.toBeInTheDocument();
  });

  it("edits the chosen person when one speaker maps to several applied people", async () => {
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(split);
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "管理" }));
    expect(screen.getByText("Speaker 1 → 林老师、王老师")).toBeInTheDocument();
    expect(screen.getByText("2 段发言 · 可修改或解除匹配")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "修改「王老师」" }));
    let dialog = screen.getByRole("dialog", { name: "编辑发言人物" });
    expect(within(dialog).getByText("Speaker 1 · 片段 2")).toBeInTheDocument();
    expect(within(dialog).getByRole("textbox", { name: "姓名或称呼" })).toHaveValue("王老师");
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "编辑发言人物" })).not.toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: "人物与发言核对" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "修改「林老师」" }));
    dialog = screen.getByRole("dialog", { name: "编辑发言人物" });
    expect(within(dialog).getByText("Speaker 1 · 片段 1")).toBeInTheDocument();
    expect(within(dialog).getByRole("textbox", { name: "姓名或称呼" })).toHaveValue("林老师");
    expect(within(dialog).getByRole("button", { name: "解除匹配" })).toBeEnabled();
  });
  it.each([false, true])("distinguishes namesake identities in management with empty draft=%s", async (withDraft) => {
    const namesakes = {
      ...split,
      people: [person(9, "林老师"), person(10, "林老师")],
      attributions: [attribution(1, 9, "林老师", 1), attribution(2, 10, "林老师", 2)],
      ...(withDraft ? { draft: { ...proposal.draft!, matches: [] } } : {}),
    };
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(namesakes);
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: /^(管理|继续核对)$/ }));
    expect(screen.getByRole("button", { name: "修改「林老师」（片段 1）" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "修改「林老师」（片段 2）" }));
    const editor = screen.getByRole("dialog", { name: "编辑发言人物" });
    expect(within(editor).getByRole("combobox", { name: "选择本集人物" })).toHaveValue("10");
    expect(within(editor).getByText("Speaker 1 · 片段 2")).toBeVisible();
    expect(within(editor).getByRole("radio", { name: "仅此段" })).toBeChecked();
    vi.mocked(episodeCopilotApi.manualPerson).mockResolvedValue({ ...empty, revision: 3 });
    fireEvent.click(within(editor).getByRole("button", { name: "解除匹配" }));
    await waitFor(() => expect(episodeCopilotApi.manualPerson).toHaveBeenCalledWith(7,
      expect.objectContaining({ person_id: 10, fragment_order: 2, scope: "fragment", clear: true })));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "编辑发言人物" })).not.toBeInTheDocument());
  });

  it("hydrates initial transcript markup and retains the client review portal on reopen", async () => {
    const container = document.createElement("div");
    container.innerHTML = renderToString(<Player />);
    document.body.appendChild(container);
    const onRecoverableError = vi.fn();
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(proposal);
    render(<Player />, { container, hydrate: true, onRecoverableError });
    fireEvent.click(await screen.findByRole("button", { name: "继续核对" }));
    const dialog = screen.getByRole("dialog", { name: "人物与发言核对" });
    const summary = within(dialog).getByText("核对匹配范围 · 主持人 · 2 段");
    fireEvent.click(summary);
    const details = summary.closest("details")!;
    expect(details.open).toBe(true);
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(dialog.isConnected).toBe(true);
    expect(dialog).not.toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "继续核对" }));
    expect(screen.getByRole("dialog", { name: "人物与发言核对" })).toBe(dialog);
    expect(details.open).toBe(true);
    expect(onRecoverableError).not.toHaveBeenCalled();
  });

});

describe("多证据 Speaker 核对", () => {
  it.each(["rename", "manual"])("does not label a %s decision as direct evidence", async (kind) => {
    const payload = withRelation();
    payload.draft!.matches[0].relation!.state = "direct";
    payload.draft!.matches[0].relation!.candidates[0].level = "direct";
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(payload);
    render(<Player />);
    fireEvent.click(await screen.findByRole("button", { name: "继续核对" }));
    fireEvent.click(screen.getByRole("button", { name: "更换人物" }));
    if (kind === "manual") fireEvent.change(screen.getByRole("combobox", { name: "Speaker 1 人物" }), { target: { value: "manual" } });
    fireEvent.change(screen.getByRole("textbox", { name: "Speaker 1 姓名" }), { target: { value: "另一位" } });
    const region = screen.getByRole("region", { name: "核对 Speaker 1" });
    expect(within(region).getByText(/人工选择 · 待确认/)).toBeVisible();
    expect(within(region).queryByText(/直接证据/)).not.toBeInTheDocument();
    expect(within(region).getByText("查看原始建议依据")).toBeVisible();
    expect(episodeCopilotApi.reviewPeople).not.toHaveBeenCalled();
  });
  function withRelation(conflict = false): EpisodePeoplePayload {
    const candidate = {id: "person:0", display_name: "小林", role: "host", status: "confirmed", identity_note: "主持人", level: "inferred", reason: "名单与持续主持关系一致", evidence_locator: "{}", evidence: [{source: "transcript", fragment: 1, quote: segments[0].text}], counter_evidence: []};
    return {...proposal, draft: {...proposal.draft!, matches: [{...proposal.draft!.matches[0], key: "speaker:Speaker 1", selected: false, choice: conflict ? "" : candidate.id, display_name: conflict ? "Speaker 1" : "小林", relation: {version: 1, state: conflict ? "conflict" : "inferred", reason: "请核对对应关系", candidates: conflict ? [candidate, {...candidate,id:"person:1", display_name:"小周"}] : [candidate]}}]}};
  }
  it("presents the episode alias in historical reasons while retaining immutable quotes", async () => {
    const data = withRelation();
    const raw = "第 2 段 · Speaker 2";
    const match = data.draft!.matches[0];
    match.speaker_label = raw;
    match.relation!.reason = raw + " 在开场介绍了自己";
    match.relation!.candidates[0].reason = raw + " 提到了主持工作";
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValueOnce(data);
    render(<TranscriptAudioPlayer episodeId={7} artifactSetId={8}
      segments={segments.map(s => ({...s, speaker: raw, reading_speaker: "Speaker 1"}))}
      mediaAvailable={false} playbackRate={1} onPlaybackRateChange={() => {}} />);
    fireEvent.click(await screen.findByRole("button", {name: "继续核对"}));
    const panel = screen.getByRole("dialog", {name: "人物与发言核对"});
    fireEvent.click(within(panel).getByText("查看依据"));
    expect(within(panel).getByText("Speaker 1 在开场介绍了自己")).toBeVisible();
    expect(within(panel).getByText("Speaker 1 提到了主持工作")).toBeVisible();
    expect(panel.textContent).not.toContain(raw);
    expect(match.relation!.reason).toContain(raw);
  });

  it("keeps an inferred whole group visible and unchecked until explicitly selected", async () => {
    const payload = withRelation();
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(payload);
    vi.mocked(episodeCopilotApi.reviewPeople).mockResolvedValue(payload);
    render(<Player />);
    fireEvent.click(await screen.findByRole("button",{name:"继续核对"}));
    const group = screen.getByRole("region",{name:"核对 Speaker 1"});
    expect(within(group).getByText(/2 段 · 全部发言/)).toBeVisible();
    expect(screen.queryByRole("button",{name:"填写姓名"})).not.toBeInTheDocument();
    const checkbox = screen.getByRole("checkbox",{name:"应用 Speaker 1"});
    expect(checkbox).not.toBeChecked();
    expect(screen.getByRole("button",{name:"确认并应用"})).toBeDisabled();
    fireEvent.click(checkbox);
    fireEvent.click(screen.getByRole("button",{name:"确认并应用"}));
    await waitFor(()=>expect(episodeCopilotApi.reviewPeople).toHaveBeenCalled());
    const [,request,apply]=vi.mocked(episodeCopilotApi.reviewPeople).mock.calls[0];
    expect(apply).toBe(true);expect(request.matches[0]).toMatchObject({choice:"person:0",orders:[1,2],selected:true});
    expect(request.matches[0].relation).toEqual(payload.draft!.matches[0].relation);
  });
  it("requires choosing a conflict candidate and retains the immutable proposal when saving",async()=>{
    const payload=withRelation(true);
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(payload);
    vi.mocked(episodeCopilotApi.reviewPeople).mockResolvedValue(payload);
    render(<Player />);fireEvent.click(await screen.findByRole("button",{name:"继续核对"}));
    expect(screen.getByRole("checkbox",{name:"应用 Speaker 1"})).toBeDisabled();
    fireEvent.click(screen.getByRole("button",{name:"选择人物"}));
    fireEvent.change(screen.getByRole("combobox",{name:"Speaker 1 人物"}),{target:{value:"person:1"}});
    expect(screen.getByRole("checkbox",{name:"应用 Speaker 1"})).not.toBeChecked();
    fireEvent.click(screen.getByRole("button",{name:"保存草稿"}));
    await waitFor(()=>expect(episodeCopilotApi.reviewPeople).toHaveBeenCalled());
    const [,request,apply]=vi.mocked(episodeCopilotApi.reviewPeople).mock.calls[0];
    expect(apply).toBe(false);expect(request.matches[0]).toMatchObject({choice:"person:1",display_name:"小周",selected:false});
    expect(request.matches[0].relation).toEqual(payload.draft!.matches[0].relation);
  });
  it("keeps supporting evidence collapsed and locates the cited transcript",async()=>{
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(withRelation());
    render(<Player />);fireEvent.click(await screen.findByRole("button",{name:"继续核对"}));
    const region=screen.getByRole("region",{name:"核对 Speaker 1"});
    const summary=within(region).getByText("查看依据");
    expect(summary.closest("details")).not.toHaveAttribute("open");
    fireEvent.click(summary);
    fireEvent.click(within(region).getByRole("button",{name:"查看原文片段 1"}));
    await waitFor(()=>expect(screen.queryByRole("dialog",{name:"人物与发言核对"})).not.toBeInTheDocument());
  });
});

describe("长范围吸顶与收起", () => {
  // 145 段的真实长列表滚动/吸顶由浏览器验收覆盖（Issue #445 Testing Decisions）；
  // 这里用较小的多段列表验证同一组行为断言，保证 CI 机器上的稳定耗时。
  const longSegments = [
    ...Array.from({ length: 45 }, (_, i) => ({
      order: i + 1,
      speaker: "Speaker 1",
      start_ms: i * 15000,
      text: `第 ${i + 1} 段：这一段发言来自第一位说话人，用来构造需要滚动核对的长列表场景，文本足够长以检查换行与遮挡表现。`,
    })),
    ...Array.from({ length: 5 }, (_, i) => ({
      order: 46 + i,
      speaker: "Speaker 2",
      start_ms: 675000 + i * 15000,
      text: `第 ${46 + i} 段：第二位说话人的补充发言，用于验证收起后可以继续核对后续人物。`,
    })),
  ];
  function relationPayload(): EpisodePeoplePayload {
    const relation = (id: string, name: string) => ({
      version: 1, state: "inferred", reason: "请核对对应关系",
      candidates: [{ id, display_name: name, role: "host", status: "confirmed", identity_note: "", level: "inferred", reason: "名单匹配", evidence_locator: "{}", evidence: [], counter_evidence: [] }],
    });
    return { ...proposal, draft: { ...proposal.draft!, matches: [
      { key: "speaker:Speaker 1", display_name: "小林", role: "host", speaker_label: "Speaker 1",
        orders: longSegments.filter(s => s.speaker === "Speaker 1").map(s => s.order),
        selected: true, uncertain: false, choice: "person:0", relation: relation("person:0", "小林") },
      { key: "speaker:Speaker 2", display_name: "Speaker 2", role: "guest", speaker_label: "Speaker 2",
        orders: [46, 47, 48, 49, 50], selected: false, uncertain: false, choice: "", relation: relation("person:1", "小周") },
    ] } };
  }
  function LongPlayer() {
    return (
      <TranscriptAudioPlayer
        episodeId={7}
        artifactSetId={8}
        segments={longSegments}
        mediaAvailable={false}
        playbackRate={1}
        onPlaybackRateChange={() => {}}
      />
    );
  }
  async function openRelationPanel() {
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(relationPayload());
    render(<LongPlayer />);
    fireEvent.click(await screen.findByRole("button", { name: "继续核对" }));
  }
  function rangeDetails(region: HTMLElement) {
    return within(region).getByText(/^调整范围 ·/).closest("details")!;
  }
  function rangeBar(region: HTMLElement) {
    return within(region).getByRole("button", { name: "收起范围" }).closest("div")!;
  }

  it("shows the sticky identity bar when expanded and collapses in one click", async () => {
    await openRelationPanel();
    const region = screen.getByRole("region", { name: "核对 Speaker 1" });
    fireEvent.click(within(region).getByText(/^调整范围 ·/));
    expect(rangeDetails(region)).toHaveAttribute("open");
    expect(rangeBar(region).textContent).toContain("Speaker 1→小林");
    expect(within(rangeBar(region)).getByText("已选 45 / 45 段")).toBeVisible();
    fireEvent.click(within(region).getByRole("button", { name: "收起范围" }));
    expect(rangeDetails(region)).not.toHaveAttribute("open");
    expect(within(region).getByText(/^调整范围 ·/)).toBeVisible();
  }, 30000);

  it("keeps edits and unsaved state across collapse and re-expand without write requests", async () => {
    await openRelationPanel();
    const region = screen.getByRole("region", { name: "核对 Speaker 1" });
    fireEvent.click(within(region).getByText(/^调整范围 ·/));
    fireEvent.click(within(region).getByRole("button", { name: "更换人物" }));
    fireEvent.change(within(region).getByRole("textbox", { name: "Speaker 1 姓名" }), { target: { value: "林老师" } });
    fireEvent.click(within(region).getByRole("checkbox", { name: "选择片段 3" }));
    expect(within(region).getByText("已选 44 / 45 段")).toBeVisible();
    fireEvent.click(within(region).getByRole("button", { name: "收起范围" }));
    expect(rangeDetails(region)).not.toHaveAttribute("open");
    expect(episodeCopilotApi.reviewPeople).not.toHaveBeenCalled();
    expect(episodeCopilotApi.manualPerson).not.toHaveBeenCalled();
    expect(episodeCopilotApi.preparePeople).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "保存草稿" })).toBeEnabled();
    expect(screen.getByText("修改尚未保存")).toBeVisible();
    fireEvent.click(within(region).getByText(/^调整范围 ·/));
    expect(within(region).getByRole("textbox", { name: "Speaker 1 姓名" })).toHaveValue("林老师");
    expect(within(region).getByRole("checkbox", { name: "选择片段 3" })).not.toBeChecked();
    expect(within(region).getByText("已选 44 / 45 段")).toBeVisible();
  }, 30000);

  it("returns focus to the range summary after collapsing and supports re-expand", async () => {
    await openRelationPanel();
    const region = screen.getByRole("region", { name: "核对 Speaker 1" });
    const summary = within(region).getByText(/^调整范围 ·/);
    fireEvent.click(summary);
    fireEvent.click(within(region).getByRole("button", { name: "收起范围" }));
    expect(summary).toHaveFocus();
    fireEvent.click(summary);
    expect(rangeDetails(region)).toHaveAttribute("open");
  }, 30000);

  it("collapses one expanded group without touching another group's state", async () => {
    await openRelationPanel();
    const first = screen.getByRole("region", { name: "核对 Speaker 1" });
    const second = screen.getByRole("region", { name: "核对 Speaker 2" });
    fireEvent.click(within(first).getByText(/^调整范围 ·/));
    fireEvent.click(within(second).getByText(/^调整范围 ·/));
    expect(rangeDetails(second)).toHaveAttribute("open");
    expect(rangeBar(second).textContent).toContain("Speaker 2→未匹配");
    expect(within(rangeBar(second)).getByText("已选 5 / 5 段")).toBeVisible();
    fireEvent.click(within(first).getByRole("button", { name: "收起范围" }));
    expect(rangeDetails(first)).not.toHaveAttribute("open");
    expect(rangeDetails(second)).toHaveAttribute("open");
    expect(within(second).getByRole("button", { name: "收起范围" })).toBeVisible();
  }, 30000);
});

describe("整集人物与发言", () => {
  const originals = ["第 1 段 · Speaker 1", "第 2 段 · Speaker 2"];
  const timeline = segments.map((segment, i) => ({
    ...segment, speaker: originals[i], reading_speaker: "Speaker 1", needs_review: i === 1,
  }));
  function LongPlayer() {
    return <TranscriptAudioPlayer episodeId={7} artifactSetId={8} segments={timeline}
      mediaAvailable={false} playbackRate={1} onPlaybackRateChange={() => {}} />;
  }

  it("previews one group and requires an explicit decision before applying across original labels", async () => {
    render(<LongPlayer />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    const panel = await screen.findByRole("dialog", { name: "人物与发言核对" });
    expect(within(panel).getByText("1 位说话人")).toBeInTheDocument();
    expect(within(panel).getByText("1 条发言需要核对")).toBeInTheDocument();
    expect(panel.textContent).not.toMatch(/第 [12] 段 ·/);
    fireEvent.click(within(panel).getByText("填写姓名"));
    let dialog = screen.getByRole("dialog", { name: "编辑发言人物" });
    expect(within(dialog).getByText(/预览 2 条发言/)).toBeInTheDocument();
    fireEvent.click(within(dialog).getByText("取消"));
    expect(episodeCopilotApi.manualPerson).not.toHaveBeenCalled();
    fireEvent.click(within(panel).getByText("填写姓名"));
    dialog = screen.getByRole("dialog", { name: "编辑发言人物" });
    fireEvent.change(within(dialog).getByRole("textbox"), { target: { value: "访谈嘉宾" } });
    vi.mocked(episodeCopilotApi.manualPerson).mockResolvedValueOnce(empty);
    fireEvent.click(within(dialog).getByText("确认应用"));
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(episodeCopilotApi.manualPerson).toHaveBeenCalledWith(7, expect.objectContaining({
      scope: "reading", expected_orders: [1, 2], display_name: "访谈嘉宾",
    }));
  });

  it("separates a time range, then restores inference without assigning a name", async () => {
    const split = { ...empty, revision: 1, split_speakers: { [originals[1]]: true },
      reading_speakers: { [originals[0]]: "Speaker 1", [originals[1]]: "Speaker 2" } };
    vi.mocked(episodeCopilotApi.manualPerson).mockResolvedValueOnce(split).mockResolvedValueOnce(empty);
    render(<LongPlayer />);
    fireEvent.click(await screen.findByRole("button", { name: "识别人物" }));
    fireEvent.click(screen.getByText("调整说话人分组"));
    fireEvent.click(screen.getAllByText("拆为独立说话人")[1]);
    await screen.findByText("2 位说话人");
    expect(episodeCopilotApi.manualPerson).toHaveBeenCalledWith(7, expect.objectContaining({
      scope: "split", expected_orders: [2], display_name: "",
    }));
    fireEvent.click(screen.getByText("调整说话人分组"));
    fireEvent.click(screen.getByText("撤销拆分"));
    await screen.findByText("1 位说话人");
    expect(episodeCopilotApi.manualPerson).toHaveBeenLastCalledWith(7, expect.objectContaining({
      scope: "restore", revision: 1, expected_orders: [2],
    }));
  });

  it("leaves a single confirmed name untouched when applying a saved draft", async () => {
    const matches = originals.map((speaker_label, i) => ({
      ...proposal.draft!.matches[0], key: String(i), orders: [i + 1], speaker_label,
    }));
    const payload = {
      ...applied, draft: { ...proposal.draft!, matches },
      attributions: [{ ...applied.attributions[0], speaker_label: originals[0] }],
    };
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValueOnce(payload);
    vi.mocked(episodeCopilotApi.reviewPeople).mockResolvedValueOnce(payload);
    render(<LongPlayer />);
    await screen.findByRole("button", { name: "林老师" });
    expect(screen.getAllByRole("button", {name: "Speaker 1"})).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "继续核对" }));
    const panel = screen.getByRole("dialog", {name: "人物与发言核对"});
    expect(panel.textContent).not.toMatch(/第 [12] 段 ·/);
    expect(panel.textContent).toContain("本次将更新 1 段发言");
    fireEvent.click(within(panel).getByText("确认并应用"));
    await waitFor(() => expect(episodeCopilotApi.reviewPeople).toHaveBeenCalledWith(7, expect.objectContaining({
      matches: [{...matches[0], selected: false}, matches[1]],
    }), true));
  });
});
