import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { StrictMode, useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { parseEpisodeRoute } from "@/lib/navigation";
import EpisodeCopilotPanel from "../EpisodeCopilotPanel";
import { episodeCopilotApi } from "@/lib/api/episodeCopilot";
import type { ConsumptionItem } from "@/types/consumption";
import type {
  EpisodeCopilotContextScope,
  EpisodeCopilotProfileID,
  EpisodeCopilotStreamEvent,
} from "@/types/episodeCopilot";

const copilotMocks = vi.hoisted(() => ({
  getContext: vi.fn(),
  ask: vi.fn(),
  getPeople: vi.fn(),
  getExpertEvidence: vi.fn(),
  correctName: vi.fn(),
  correctAttribution: vi.fn(),
 correctAppearance: vi.fn(),
 preparePeople: vi.fn(),
  isCancellation: vi.fn(),
  writeText: vi.fn(),
}));

vi.mock("@/lib/api/episodeCopilot", () => ({
  episodeCopilotApi: {
    getContext: copilotMocks.getContext,
    ask: copilotMocks.ask,
    getPeople: copilotMocks.getPeople,
    getExpertEvidence: copilotMocks.getExpertEvidence,
    correctName: copilotMocks.correctName,
    correctAttribution: copilotMocks.correctAttribution,
 correctAppearance: copilotMocks.correctAppearance,
 preparePeople: copilotMocks.preparePeople,
  },
  isEpisodeCopilotCancellation: copilotMocks.isCancellation,
}));

const item: ConsumptionItem = {
  episode_id: 201,
  podcast_id: 20,
  podcast_title: "测试节目",
  podcast_author: "测试作者",
  podcast_cover_url: "",
  episode_title: "单集助手测试",
  episode_no: "201",
  duration: 2400,
  published_date: "2026-08-10T08:00:00Z",
  show_notes: "Runtime permissions are reduced per turn.",
  original_url: "https://example.com/episode/201",
  image_url: "",
  notes: "私有备注",
  tags: [],
  queue_state: "focus",
};

const scopeBase: EpisodeCopilotContextScope = {
  episode_id: 201,
  show_notes_available: true,
  transcript_available: false,
  private_note_available: true,
  profiles: [
    {
      id: "quick",
      model: "gpt-5.6-sol",
      effort: "medium",
      service_tier: "priority",
      service_tier_name: "Fast",
      is_default: false,
    },
    {
      id: "balanced",
      model: "gpt-5.6-luna",
      effort: "max",
      service_tier: "priority",
      service_tier_name: "Fast",
      is_default: true,
    },
    {
      id: "deep",
      model: "gpt-5.6-sol",
      effort: "xhigh",
      service_tier: "",
      service_tier_name: "Standard",
      is_default: false,
    },
  ],
  default_profile_id: "balanced",
};

function scopeForEpisode(episodeId: number, privateNoteAvailable = true) {
  return {
    ...scopeBase,
    episode_id: episodeId,
    private_note_available: privateNoteAvailable,
  };
}

function ControlledCopilotSession({ item }: { item: ConsumptionItem }) {
  const [rejectedProfileIDs, setRejectedProfileIDs] = useState<
    ReadonlySet<EpisodeCopilotProfileID>
  >(() => new Set());
  return (
    <EpisodeCopilotPanel
      item={item}
      rejectedProfileIDs={rejectedProfileIDs}
      onRejectedProfileID={(profileID) =>
        setRejectedProfileIDs((current) => new Set([...current, profileID]))
      }
    />
  );
}

async function openProfileMenu() {
  fireEvent.click(await screen.findByTestId("copilot-profiles"));
  return screen.findByRole("menu", { name: "选择回答档位" });
}

async function chooseProfile(name: string | RegExp) {
  const menu = await openProfileMenu();
  fireEvent.click(within(menu).getByRole("menuitemradio", { name }));
}

async function openContextMenu() {
  fireEvent.click(
    screen.getByRole("button", { name: "本集资料" }),
  );
  return screen.findByRole("group", { name: "本次回答上下文" });
}

function mockSelectionCapture() {
  const source = screen.getByText("Runtime permissions are reduced per turn.");
  const range = document.createRange();
  range.selectNodeContents(source);
  vi.spyOn(window, "getSelection").mockReturnValue({
    isCollapsed: false,
    rangeCount: 1,
    getRangeAt: () => range,
    toString: () => "Runtime permissions are reduced per turn.",
  } as unknown as Selection);
  fireEvent(document, new Event("selectionchange"));
}

describe("EpisodeCopilotPanel", () => {
  beforeEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.clearAllMocks();
    copilotMocks.isCancellation.mockReturnValue(false);
    copilotMocks.writeText.mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: copilotMocks.writeText },
    });
    vi.mocked(episodeCopilotApi.getContext).mockResolvedValue(
      scopeForEpisode(201),
    );
    vi.mocked(episodeCopilotApi.ask).mockImplementation(
      async (_episodeId, _request, onEvent) => {
        onEvent({
          type: "context",
          message: "未使用逐字稿",
          transcript_used: false,
          private_note_included: true,
        });
        onEvent({
          type: "answer_delta",
          message: "## 回答\n\n权限应按次收窄。",
          transcript_used: false,
          private_note_included: true,
        });
        onEvent({
          type: "complete",
          message: "回答完成",
          transcript_used: false,
          private_note_included: true,
          first_content_ms: 120,
          total_ms: 420,
        });
      },
    );
  });

  it.each([
    ["快速", "均衡", "balanced"], ["快速", "深度", "deep"],
    ["均衡", "快速", "quick"], ["均衡", "深度", "deep"],
    ["深度", "快速", "quick"], ["深度", "均衡", "balanced"],
  ])("clears Fast from %s to %s before submission", async (from, to, id) => {
    vi.mocked(episodeCopilotApi.getContext).mockResolvedValue({
      ...scopeBase, profiles: scopeBase.profiles.map(p => ({...p, fast_available:true})),
    });
    render(<EpisodeCopilotPanel item={item} />);
    const checkbox = await screen.findByRole("checkbox", {name:"Fast 加速"});
    expect(checkbox).toHaveAccessibleDescription(/API 单价约为标准的 2 倍，订阅按账户规则计量。切档后关闭/);
    expect(checkbox).not.toBeChecked();
    await chooseProfile(new RegExp("^"+from+"："));
    fireEvent.click(checkbox);
    await chooseProfile(new RegExp("^"+from+"："));
    expect(checkbox).toBeChecked();
    await chooseProfile(new RegExp("^"+to+"："));
    expect(checkbox).not.toBeChecked();
    fireEvent.change(screen.getByRole("textbox",{name:"向单集助手提问"}),{target:{value:"档位测试"}});
    fireEvent.click(screen.getByRole("button",{name:"提问"}));
    await waitFor(()=>expect(vi.mocked(episodeCopilotApi.ask).mock.calls[0]?.[1]).toMatchObject({profile_id:id, fast:false}));
    await chooseProfile(new RegExp("^"+from+"："));
    expect(checkbox).not.toBeChecked();
    fireEvent.click(checkbox);
    fireEvent.change(screen.getByRole("textbox",{name:"向单集助手提问"}),{target:{value:"同档追问"}});
    fireEvent.click(screen.getByRole("button",{name:"提问"}));
    await waitFor(()=>expect(vi.mocked(episodeCopilotApi.ask).mock.calls[1]?.[1].fast).toBe(true));
  });

  it("restores a valid profile and person without asking automatically", async () => {
    window.history.replaceState({},"","/episodes/201?assistant=1&profile=deep&target_person=9");
    copilotMocks.getContext.mockResolvedValue({...scopeBase, people:[{id:9,display_name:"林老师",aliases:[],identity_note:"",role:"host",status:"confirmed",status_reason:""}]});
    render(<EpisodeCopilotPanel item={item} routeState={parseEpisodeRoute(window.location.pathname+window.location.search)} />);
    expect(await screen.findByTestId("copilot-person-chip")).toHaveTextContent("林老师");
    expect(screen.getByTestId("copilot-profiles")).toHaveTextContent("深度");
    expect(copilotMocks.ask).not.toHaveBeenCalled();
  });
  it("blocks an invalid URL person instead of submitting a fallback identity", async () => {
    window.history.replaceState({},"","/episodes/201?assistant=1&target_person=999");
    render(<EpisodeCopilotPanel item={item} routeState={parseEpisodeRoute(window.location.pathname+window.location.search)} />);
    expect(await screen.findByText(/原选人物已失效/)).toBeVisible();
    fireEvent.change(screen.getByRole("textbox",{name:"向单集助手提问"}),{target:{value:"这集怎么看？"}});
    fireEvent.keyDown(screen.getByRole("textbox",{name:"向单集助手提问"}),{key:"Enter"});
    expect(copilotMocks.ask).not.toHaveBeenCalled();
  });

  it("keeps ordinary answer text in view when the sources arrive", async () => {
    const { container } = render(<EpisodeCopilotPanel item={item} />);
    const submit = await screen.findByRole("button", { name: "用三句话总结这期节目" });
    const conversation = container.querySelector<HTMLElement>('[class*="copilotConversation"]')!;
    Object.defineProperty(conversation, "scrollHeight", { get: () => 1200 });
    Object.defineProperty(conversation, "clientHeight", { get: () => 400 });
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(
      function (this: HTMLElement) {
        const top = this.className.toString().includes("copilotAnswer")
          ? 180 - conversation.scrollTop
          : 0;
        return new DOMRect(0, top, 320, 80);
      },
    );

    fireEvent.click(submit);
    await screen.findByText("权限应按次收窄。");
    expect(conversation.scrollTop).toBe(168);
  });

  it("welcomes with quick questions and submits one exactly once as an ordinary question", async () => {
    render(<EpisodeCopilotPanel item={item} />);

    expect(
      await screen.findByText("这期节目，想聊点什么？"),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("group", { name: "快捷问题" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "用三句话总结这期节目" }))
      .toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "向单集助手提问" }))
      .toBeInTheDocument();

    fireEvent.click(
      screen.getByRole("button", { name: "用三句话总结这期节目" }),
    );

    await waitFor(() =>
      expect(episodeCopilotApi.ask).toHaveBeenCalledTimes(1),
    );
    expect(episodeCopilotApi.ask).toHaveBeenCalledWith(
      201,
      expect.objectContaining({
        question: "用三句话总结这期节目",
        selection: "",
        selection_source: "",
        include_private_note: false,
        profile_id: "balanced",
      }),
      expect.any(Function),
      expect.any(AbortSignal),
    );
    // The question moves into the conversation and the next draft starts empty.
    expect(
      await screen.findByText("用三句话总结这期节目", { selector: "p" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("group", { name: "快捷问题" }),
    ).not.toBeInTheDocument();
    expect(
      await screen.findByText("权限应按次收窄。"),
    ).toBeInTheDocument();
  });

  it.each([false, true])("keeps the conversation while excluding private-note replies from follow-up context (private: %s)", async (privateNote) => {
    render(<EpisodeCopilotPanel item={item} />);
    const composer = await screen.findByRole("textbox", { name: "向单集助手提问" });
    if (privateNote) {
      const context = await openContextMenu();
      fireEvent.click(within(context).getByRole("checkbox", { name: /本次包含我的私有备注/ }));
      fireEvent.keyDown(context, { key: "Escape" });
    }
    fireEvent.change(composer, { target: { value: "先解释权限" } });
    fireEvent.keyDown(composer, { key: "Enter" });
    await screen.findByText("权限应按次收窄。");
    expect(composer).toHaveValue("");
    fireEvent.change(composer, { target: { value: "举个例子" } });
    fireEvent.keyDown(composer, { key: "Enter" });
    await waitFor(() => expect(episodeCopilotApi.ask).toHaveBeenCalledTimes(2));

    const followUp = vi.mocked(episodeCopilotApi.ask).mock.calls[1][1];
    expect(followUp).toMatchObject({ question: "举个例子", include_private_note: false });
    expect(followUp.previous_turn).toEqual(privateNote ? undefined : {
      question: "先解释权限", answer: "## 回答\n\n权限应按次收窄。",
    });
    expect(screen.getByText("先解释权限")).toBeVisible();
    expect(screen.getAllByText("权限应按次收窄。")).toHaveLength(2);
  });

  it("describes a transcript-only context without claiming Show Notes", async () => {
    vi.mocked(episodeCopilotApi.getContext).mockResolvedValue({
      ...scopeForEpisode(201),
      show_notes_available: false,
      transcript_available: true,
    });

    render(<EpisodeCopilotPanel item={item} />);

    await screen.findByRole("textbox", { name: "向单集助手提问" });
    const context = await openContextMenu();
    expect(within(context).getByText("Show Notes").closest("li")).toHaveTextContent("不可用");
    expect(within(context).getByText("逐字稿").closest("li")).toHaveTextContent("可用");
  });

  it("captures current-episode Show Notes selection and streams a sourced answer", async () => {
    render(
      <StrictMode>
        <div
          data-copilot-source="show_notes"
          data-copilot-episode-id="201"
        >
          Runtime permissions are reduced per turn.
        </div>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );

    await screen.findByRole("textbox", { name: "向单集助手提问" });
    mockSelectionCapture();

    expect(await screen.findByText("已选 Show Notes")).toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "向单集助手提问" }), {
      target: { value: "为什么需要按次收窄权限？" },
    });
    const contextMenu = await openContextMenu();
    fireEvent.click(
      within(contextMenu).getByRole("checkbox", {
        name: /本次包含我的私有备注/,
      }),
    );
    // The context menu is informational elsewhere; Escape closes only it.
    fireEvent.keyDown(contextMenu, { key: "Escape" });
    expect(
      screen.queryByRole("group", { name: "本次回答上下文" }),
    ).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "提问" }));

    await waitFor(() =>
      expect(episodeCopilotApi.ask).toHaveBeenCalledWith(
        201,
        {
          question: "为什么需要按次收窄权限？",
          selection: "Runtime permissions are reduced per turn.",
          selection_source: "show_notes",
          include_private_note: true,
          profile_id: "balanced",
        },
        expect.any(Function),
        expect.any(AbortSignal),
      ),
    );
    expect(await screen.findByText("权限应按次收窄。")).toBeInTheDocument();
    expect(screen.getByText(/首字 120ms · 总耗时 420ms/)).toBeInTheDocument();
    const reopenedMenu = await openContextMenu();
    expect(
      within(reopenedMenu).getByRole("checkbox", {
        name: /本次包含我的私有备注/,
      }),
    ).not.toBeChecked();
  });

  it("offers the three tiers with task hints, a recommended default, and readable technical info", async () => {
    render(<EpisodeCopilotPanel item={item} />);

    const trigger = await screen.findByTestId("copilot-profiles");
    expect(trigger).toHaveAttribute("aria-label", "回答档位：均衡");
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(trigger);
    const menu = await screen.findByRole("menu", { name: "选择回答档位" });

    const options = within(menu).getAllByRole("menuitemradio");
    expect(options).toHaveLength(3);
    expect(options[1]).toHaveAttribute("aria-checked", "true");
    expect(
      within(menu).getByRole("menuitemradio", {
        name: "快速：快速查找与简短回答",
      }),
    ).toBeInTheDocument();
    expect(
      within(menu).getByRole("menuitemradio", {
        name: "均衡：速度与完整度兼顾（推荐）",
      }),
    ).toBeInTheDocument();
    expect(
      within(menu).getByRole("menuitemradio", {
        name: "深度：复杂问题与深入分析",
      }),
    ).toBeInTheDocument();
    expect(within(menu).getAllByText("推荐")).toHaveLength(1);
    expect(within(menu).getByText("快速查找与简短回答")).toBeInTheDocument();

    // Technical contract stays reachable, one interaction below the surface.
    fireEvent.click(screen.getByText("查看技术信息"));
    expect(screen.getByText(/gpt-5\.6-sol · medium · Fast/))
      .toBeInTheDocument();
    expect(screen.getByText(/gpt-5\.6-luna · max · Fast/))
      .toBeInTheDocument();
    expect(screen.getByText(/gpt-5\.6-sol · xhigh · Standard/))
      .toBeInTheDocument();
    expect(screen.getAllByText(/消耗更多 credits/)).toHaveLength(2);

    fireEvent.keyDown(menu, { key: "Escape" });
    expect(trigger).toHaveFocus();
    expect(
      screen.queryByRole("menu", { name: "选择回答档位" }),
    ).not.toBeInTheDocument();
  });

  it("applies the selected tier per question and locks the choice during the request", async () => {
    let releaseAnswer: (() => void) | null = null;
    vi.mocked(episodeCopilotApi.ask)
      .mockImplementationOnce(
        (_episodeId, request, onEvent, signal) =>
          new Promise((resolve, reject) => {
            expect(request.profile_id).toBe("quick");
            signal.addEventListener("abort", () =>
              reject(new Error("cancelled")),
              { once: true },
            );
            releaseAnswer = () => {
              onEvent({
                type: "answer_delta",
                message: "## 回答\n\n快速档回答。",
                transcript_used: false,
                private_note_included: false,
                profile_id: "quick",
              });
              onEvent({
                type: "complete",
                message: "回答完成",
                transcript_used: false,
                private_note_included: false,
                profile_id: "quick",
                first_content_ms: 60,
                total_ms: 180,
              });
              resolve();
            };
          }),
      );

    render(<EpisodeCopilotPanel item={item} />);
    await screen.findByRole("textbox", { name: "向单集助手提问" });
    await chooseProfile(/快速/);
    const trigger = screen.getByTestId("copilot-profiles");
    expect(trigger).toHaveAttribute("aria-label", "回答档位：快速");
    const questionInput = screen.getByRole("textbox", {
      name: "向单集助手提问",
    });
    fireEvent.change(questionInput, {
      target: { value: "按快速档提问" },
    });
    const openMenu = await openProfileMenu();
    expect(openMenu).toBeInTheDocument();
    questionInput.focus();
    fireEvent.keyDown(questionInput, { key: "Enter", shiftKey: false });

    // Locked while the request runs: the tier cannot drift from the tier the
    // request is using, including when keyboard submission began with an open
    // menu.
    expect(
      screen.queryByRole("menu", { name: "选择回答档位" }),
    ).not.toBeInTheDocument();
    expect(trigger).toBeDisabled();
    expect(
      screen.getByRole("button", { name: "取消" }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "提问" }))
      .not.toBeInTheDocument();

    act(() => {
      releaseAnswer?.();
    });
    expect(
      await screen.findByText("档位 快速 · 首字 60ms · 总耗时 180ms"),
    ).toBeInTheDocument();
    expect(trigger).toBeEnabled();

    // After completion the menu unlocks and a new question carries the
    // newly selected tier.
    await chooseProfile(/深度/);
    expect(trigger).toHaveAttribute("aria-label", "回答档位：深度");
    expect(
      screen.getByRole("button", { name: "提问" }),
    ).toBeDisabled();
  });

  it("supports copy and regenerate without adopting a later-chosen tier", async () => {
    const profileSequence: string[] = [];
    vi.mocked(episodeCopilotApi.ask).mockImplementation(
      async (_episodeId, request, onEvent) => {
        profileSequence.push(request.profile_id);
        onEvent({
          type: "answer_delta",
          message: `## 回答\n\n回答版本 ${profileSequence.length}。`,
          transcript_used: false,
          private_note_included: false,
          profile_id: request.profile_id,
        });
        onEvent({
          type: "complete",
          message: "回答完成",
          transcript_used: false,
          private_note_included: false,
          profile_id: request.profile_id,
          first_content_ms: 90,
          total_ms: 260,
        });
      },
    );

    render(<EpisodeCopilotPanel item={item} />);
    await screen.findByRole("textbox", { name: "向单集助手提问" });
    fireEvent.change(screen.getByRole("textbox", { name: "向单集助手提问" }), {
      target: { value: "第一版问题" },
    });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    expect(
      await screen.findByText("回答版本 1。"),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "复制" }));
    await waitFor(() =>
      expect(copilotMocks.writeText).toHaveBeenCalledWith(
        "## 回答\n\n回答版本 1。",
      ),
    );
    expect(await screen.findByText("已复制")).toBeInTheDocument();

    // The user browses deep but regenerates: the completed request's own
    // tier is reused, not the current selection.
    expect(screen.getByTestId("copilot-run-summary")).toHaveTextContent(
      "档位 均衡",
    );
    await chooseProfile(/深度/);
    expect(screen.getByTestId("copilot-run-summary")).toHaveTextContent(
      "档位 均衡",
    );
    fireEvent.click(screen.getByRole("button", { name: "重新生成" }));
    expect(
      await screen.findByText("回答版本 2。"),
    ).toBeInTheDocument();
    expect(profileSequence).toEqual(["balanced", "balanced"]);
    expect(screen.getByTestId("copilot-profiles")).toHaveAttribute(
      "aria-label",
      "回答档位：均衡",
    );
  });

  it("sends with Enter, keeps Shift+Enter as a newline, and disables an empty send", async () => {
    render(<EpisodeCopilotPanel item={item} />);
    const questionInput = await screen.findByRole("textbox", {
      name: "向单集助手提问",
    });
    const send = screen.getByRole("button", { name: "提问" });
    expect(send).toBeDisabled();

    fireEvent.keyDown(questionInput, { key: "Enter", shiftKey: false });
    expect(episodeCopilotApi.ask).not.toHaveBeenCalled();

    fireEvent.change(questionInput, { target: { value: "第一行" } });
    expect(send).toBeEnabled();
    fireEvent.keyDown(questionInput, {
      key: "Enter",
      shiftKey: true,
    });
    expect(episodeCopilotApi.ask).not.toHaveBeenCalled();
    fireEvent.change(questionInput, { target: { value: "第一行\n第二行" } });
    fireEvent.keyDown(questionInput, { key: "Enter", shiftKey: false });
    await waitFor(() =>
      expect(episodeCopilotApi.ask).toHaveBeenCalledTimes(1),
    );
    expect(episodeCopilotApi.ask).toHaveBeenCalledWith(
      201,
      expect.objectContaining({ question: "第一行\n第二行" }),
      expect.any(Function),
      expect.any(AbortSignal),
    );
  });

  it("hides retry after an unsupported profile and treats a changed tier as a new request", async () => {
    const profileSequence: Array<string | undefined> = [];
    vi.mocked(episodeCopilotApi.ask)
      .mockImplementationOnce(async (_episodeId, request, onEvent) => {
        profileSequence.push(request.profile_id);
        onEvent({
          type: "error",
          message: "当前账号或 Runtime 不支持所选档位，请更换档位后重新提问。",
          code: "profile_unavailable",
          retryable: false,
          transcript_used: false,
          private_note_included: false,
          profile_id: "quick",
        });
        // Mirror the API client: the thrown error carries the SSE error code.
        const failure = new Error(
          "当前账号或 Runtime 不支持所选档位，请更换档位后重新提问。",
        ) as Error & { code?: string };
        failure.code = "profile_unavailable";
        throw failure;
      })
      .mockImplementation(async (_episodeId, request, onEvent) => {
        profileSequence.push(request.profile_id);
        onEvent({
          type: "complete",
          message: "回答完成",
          transcript_used: false,
          private_note_included: false,
          profile_id: request.profile_id,
          first_content_ms: 70,
          total_ms: 210,
        });
      });

    render(<EpisodeCopilotPanel item={item} />);
    await screen.findByRole("textbox", { name: "向单集助手提问" });
    await chooseProfile(/快速/);
    fireEvent.change(screen.getByRole("textbox", { name: "向单集助手提问" }), {
      target: { value: "先快速，再换深度" },
    });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "不支持所选档位",
    );
    expect(screen.getByRole("textbox", { name: "向单集助手提问" })).toHaveValue(
      "先快速，再换深度",
    );
    // Retrying the identical unsupported request is impossible by design:
    // the action is hidden while the work and the tier switch stay usable.
    expect(
      screen.queryByRole("button", { name: "重试" }),
    ).not.toBeInTheDocument();
    const askButton = screen.getByRole("button", { name: "提问" });
    expect(askButton).toBeDisabled();
    fireEvent.click(askButton);
    expect(episodeCopilotApi.ask).toHaveBeenCalledTimes(1);

    // The rejected tier is explicit in the menu, and switching to deep
    // allows a fresh question.
    const menu = await openProfileMenu();
    expect(
      within(menu).getByRole("menuitemradio", {
        name: "快速：快速查找与简短回答，已确认不可用",
      }),
    ).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(within(menu).getByRole("menuitemradio", { name: /深度/ }));
    expect(askButton).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await waitFor(() =>
      expect(episodeCopilotApi.ask).toHaveBeenCalledTimes(2),
    );
    expect(profileSequence[1]).toBe("deep");
  });

  it("hides retry for any SSE failure explicitly marked non-retryable", async () => {
    vi.mocked(episodeCopilotApi.ask).mockImplementation(
      async (_episodeId, _request, onEvent) => {
        onEvent({
          type: "error",
          message: "当前请求不可重试",
          code: "request_rejected",
          retryable: false,
          transcript_used: false,
          private_note_included: false,
        });
        const failure = new Error("当前请求不可重试") as Error & {
          code?: string;
        };
        failure.code = "request_rejected";
        throw failure;
      },
    );

    render(<EpisodeCopilotPanel item={item} />);
    fireEvent.change(
      await screen.findByRole("textbox", { name: "向单集助手提问" }),
      { target: { value: "验证不可重试失败" } },
    );
    fireEvent.click(screen.getByRole("button", { name: "提问" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "当前请求不可重试",
    );
    expect(
      screen.queryByRole("button", { name: "重试" }),
    ).not.toBeInTheDocument();
  });

  it("keeps every unsupported tier blocked until the page session ends", async () => {
    vi.mocked(episodeCopilotApi.ask).mockImplementation(
      async (_episodeId, request, onEvent) => {
        onEvent({
          type: "error",
          message: `${request.profile_id} 不可用`,
          code: "profile_unavailable",
          retryable: false,
          transcript_used: false,
          private_note_included: false,
          profile_id: request.profile_id,
        });
        const failure = new Error(`${request.profile_id} 不可用`) as Error & {
          code?: string;
        };
        failure.code = "profile_unavailable";
        throw failure;
      },
    );

    render(<EpisodeCopilotPanel item={item} />);
    const question = await screen.findByRole("textbox", {
      name: "向单集助手提问",
    });
    fireEvent.change(question, { target: { value: "验证多个不可用档位" } });

    await chooseProfile(/快速/);
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await screen.findByRole("alert");
    expect(screen.getByRole("button", { name: "提问" })).toBeDisabled();

    await chooseProfile(/深度/);
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await waitFor(() =>
      expect(episodeCopilotApi.ask).toHaveBeenCalledTimes(2),
    );
    expect(screen.getByRole("button", { name: "提问" })).toBeDisabled();

    // The rejected tier cannot even be re-selected from the menu.
    const menu = await openProfileMenu();
    expect(
      within(menu).getByRole("menuitemradio", { name: /快速/ }),
    ).toHaveAttribute("aria-disabled", "true");
    expect(
      within(menu).getByRole("menuitemradio", { name: /深度/ }),
    ).toHaveAttribute("aria-disabled", "true");
    expect(
      within(menu).getByRole("menuitemradio", { name: /均衡/ }),
    ).toHaveFocus();
    fireEvent.click(within(menu).getByRole("menuitemradio", { name: /均衡/ }));
    expect(screen.getByRole("button", { name: "提问" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await waitFor(() =>
      expect(episodeCopilotApi.ask).toHaveBeenCalledTimes(3),
    );
  });

  it("keeps rejected tiers blocked when the controlled panel changes episodes", async () => {
    vi.mocked(episodeCopilotApi.getContext).mockImplementation(
      async (episodeId) => scopeForEpisode(episodeId, false),
    );
    vi.mocked(episodeCopilotApi.ask).mockImplementationOnce(
      async (_episodeId, request, onEvent) => {
        onEvent({
          type: "error",
          message: "快速档位不可用",
          code: "profile_unavailable",
          retryable: false,
          transcript_used: false,
          private_note_included: false,
          profile_id: request.profile_id,
        });
        const failure = new Error("快速档位不可用") as Error & {
          code?: string;
        };
        failure.code = "profile_unavailable";
        throw failure;
      },
    );

    const view = render(<ControlledCopilotSession item={item} />);
    await chooseProfile(/快速/);
    fireEvent.change(screen.getByRole("textbox", { name: "向单集助手提问" }), {
      target: { value: "先验证当前单集" },
    });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await screen.findByRole("alert");

    const nextItem = { ...item, episode_id: 202 };
    view.rerender(<ControlledCopilotSession item={nextItem} />);
    await waitFor(() =>
      expect(episodeCopilotApi.getContext).toHaveBeenCalledWith(202),
    );
    expect(
      await screen.findByText(
        "当前选择的快速档位已确认不可用；请切换其他档位后再提问。",
      ),
    ).toBeInTheDocument();
    const nextQuestion = screen.getByRole("textbox", {
      name: "向单集助手提问",
    });
    fireEvent.change(nextQuestion, { target: { value: "切换后仍验证" } });
    const askButton = screen.getByRole("button", { name: "提问" });
    expect(askButton).toBeDisabled();
    fireEvent.click(askButton);
    expect(episodeCopilotApi.ask).toHaveBeenCalledTimes(1);

    await chooseProfile(/深度/);
    expect(askButton).toBeEnabled();
  });

  it("keeps the question, selection, and partial answer after failure, then retries", async () => {
    vi.mocked(episodeCopilotApi.ask)
      .mockImplementationOnce(async (_episodeId, _request, onEvent) => {
        onEvent({
          type: "answer_delta",
          message: "## 回答\n\n已生成的部分。",
          transcript_used: false,
          private_note_included: false,
        });
        throw new Error("连接中断");
      })
      .mockImplementationOnce(async (_episodeId, _request, onEvent) => {
        onEvent({
          type: "answer_delta",
          message: "## 回答\n\n重试后的完整回答。",
          transcript_used: false,
          private_note_included: false,
        });
        onEvent({
          type: "complete",
          message: "回答完成",
          transcript_used: false,
          private_note_included: false,
          first_content_ms: 300,
          total_ms: 900,
        });
      });

    render(
      <StrictMode>
        <div
          data-copilot-source="show_notes"
          data-copilot-episode-id="201"
        >
          Runtime permissions are reduced per turn.
        </div>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    await screen.findByRole("textbox", { name: "向单集助手提问" });
    mockSelectionCapture();

    const question = screen.getByRole("textbox", {
      name: "向单集助手提问",
    });
    fireEvent.change(question, { target: { value: "失败时保留什么？" } });
    const contextMenu = await openContextMenu();
    fireEvent.click(
      within(contextMenu).getByRole("checkbox", {
        name: /本次包含我的私有备注/,
      }),
    );
    fireEvent.keyDown(contextMenu, { key: "Escape" });
    await chooseProfile(/快速/);
    fireEvent.click(screen.getByRole("button", { name: "提问" }));

    expect(await screen.findByText("已生成的部分。")).toBeInTheDocument();
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "问题、选区和已有答案已保留",
    );
    expect(
      screen.queryByText("正在继续生成回答与来源…"),
    ).not.toBeInTheDocument();
    expect(question).toHaveValue("失败时保留什么？");
    expect(screen.getByText("已选 Show Notes")).toBeInTheDocument();
    const reopenedMenu = await openContextMenu();
    expect(
      within(reopenedMenu).getByRole("checkbox", {
        name: /本次包含我的私有备注/,
      }),
    ).not.toBeChecked();
    fireEvent.keyDown(reopenedMenu, { key: "Escape" });

    await chooseProfile(/深度/);
    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    expect(
      await screen.findByText("重试后的完整回答。"),
    ).toBeInTheDocument();
    expect(screen.queryByText("已生成的部分。")).not.toBeInTheDocument();
    expect(question).toHaveValue("失败时保留什么？");
    expect(episodeCopilotApi.ask).toHaveBeenNthCalledWith(
      2,
      201,
      expect.objectContaining({
        include_private_note: true,
        profile_id: "quick",
      }),
      expect.any(Function),
      expect.any(AbortSignal),
    );
    expect(screen.getByTestId("copilot-profiles")).toHaveAttribute(
      "aria-label",
      "回答档位：快速",
    );
  });

  it("keeps the selected tier when navigating to another episode", async () => {
    vi.mocked(episodeCopilotApi.getContext).mockImplementation(
      async (episodeId) => scopeForEpisode(episodeId, false),
    );
    const { rerender } = render(<EpisodeCopilotPanel item={item} />);
    await chooseProfile(/深度/);
    expect(screen.getByTestId("copilot-profiles")).toHaveAttribute(
      "aria-label",
      "回答档位：深度",
    );

    rerender(<EpisodeCopilotPanel item={{ ...item, episode_id: 202 }} />);

    await waitFor(() =>
      expect(episodeCopilotApi.getContext).toHaveBeenCalledWith(202),
    );
    await waitFor(() =>
      expect(screen.getByTestId("copilot-profiles")).toHaveAttribute(
        "aria-label",
        "回答档位：深度",
      ),
    );
  });

  it("keeps a page-session tier when the detail panel remounts", async () => {
    let pageProfileID: EpisodeCopilotProfileID | null = null;
    const onProfileChange = (profileID: EpisodeCopilotProfileID) => {
      pageProfileID = profileID;
    };
    const view = render(
      <EpisodeCopilotPanel
        item={item}
        selectedProfileID={pageProfileID}
        onSelectedProfileIDChange={onProfileChange}
      />,
    );
    await chooseProfile(/深度/);
    expect(pageProfileID).toBe("deep");

    view.rerender(
      <EpisodeCopilotPanel
        item={item}
        selectedProfileID={pageProfileID}
        onSelectedProfileIDChange={onProfileChange}
      />,
    );
    view.unmount();
    render(
      <EpisodeCopilotPanel
        item={{ ...item, episode_id: 202 }}
        selectedProfileID={pageProfileID}
        onSelectedProfileIDChange={onProfileChange}
      />,
    );

    await waitFor(() =>
      expect(screen.getByTestId("copilot-profiles")).toHaveAttribute(
        "aria-label",
        "回答档位：深度",
      ),
    );
  });

  it("keeps reading usable during a slow answer and supports cancellation", async () => {
    copilotMocks.isCancellation.mockImplementation(
      (error: unknown) =>
        error instanceof Error && error.message === "cancelled",
    );
    vi.mocked(episodeCopilotApi.ask).mockImplementation(
      async (_episodeId, _request, _onEvent, signal) =>
        new Promise<void>((_resolve, reject) => {
          signal.addEventListener(
            "abort",
            () => reject(new Error("cancelled")),
            { once: true },
          );
        }),
    );

    render(
      <>
        <div>单集正文仍然可读</div>
        <EpisodeCopilotPanel item={item} />
      </>,
    );
    await screen.findByRole("textbox", { name: "向单集助手提问" });
    fireEvent.change(screen.getByRole("textbox", { name: "向单集助手提问" }), {
      target: { value: "慢请求测试" },
    });
    vi.useFakeTimers();
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2500);
    });

    expect(
      screen.getByText("响应较慢；单集仍可阅读，可随时取消。"),
    ).toBeInTheDocument();
    expect(screen.getByText("单集正文仍然可读")).toBeInTheDocument();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "取消" }));
      await Promise.resolve();
    });
    expect(
      screen.getByText("已取消；问题、选区和已有答案已保留。"),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("textbox", { name: "向单集助手提问" }),
    ).toHaveValue("慢请求测试");
    expect(screen.getByRole("button", { name: "重试" })).toBeEnabled();
    vi.useRealTimers();
  });

  it("shows a short actionable error with retry instead of a blank panel when the context fails", async () => {
    vi.mocked(episodeCopilotApi.getContext).mockRejectedValue(
      new Error("网络中断"),
    );
    render(<EpisodeCopilotPanel item={item} />);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "助手上下文暂时不可用，单集阅读不受影响：网络中断",
    );
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();

    vi.mocked(episodeCopilotApi.getContext).mockResolvedValue(
      scopeForEpisode(201),
    );
    fireEvent.click(
      screen.getByRole("button", { name: "重试读取助手上下文" }),
    );
    expect(
      await screen.findByText("这期节目，想聊点什么？"),
    ).toBeInTheDocument();
  });

  it("rechecks system-verified Wiki quotes and opens the actual speech without requiring a manual confirmation", async () => {
    const person = { id: 41, display_name: "陈晨", aliases: [], identity_note: "", role: "guest", status: "confirmed", status_reason: "" };
    const quote = {
      expert_id: 99, person_id: 41, episode_id: 202, episode_title: "复盘", podcast_title: "测试节目",
      source_version: "artifact-9", fragment_order: 3, start_ms: 72000, published_at: "2025-05-01", text: "每次复盘都先听原话。",
    };
    copilotMocks.getContext.mockResolvedValue({ ...scopeForEpisode(201), people: [person], index_ready: true });
    copilotMocks.getExpertEvidence.mockResolvedValue({
      people: [person], source_version: "artifact-9", episode_id: 202,
      attributions: [{ ...quote, source_kind: "transcript", status: "confirmed", user_confirmed: false, evidence_kind: "expert_verified", speaker_label: "A" }],
    });
    copilotMocks.ask.mockImplementation(async (_id, _request, onEvent: (e: EpisodeCopilotStreamEvent) => void) => {
      const base = { transcript_used: true, private_note_included: false };
      onEvent({ ...base, type: "library_evidence", evidence: [quote] });
      onEvent({ ...base, type: "answer_delta", message: "AI 模拟推演 [1]\n\n## 库内来源\n\n- [库内 S1] 单集 202 · 2025-05-01 · 片段 3 · 版本 artifact-9 · 标题 复盘\n\n## 公开外部来源\n\n机构报道" });
      onEvent({ ...base, type: "complete", message: "回答完成" });
    });
    render(<EpisodeCopilotPanel item={item} />);
    const input = await screen.findByRole("textbox", { name: "向单集助手提问" });
    fireEvent.change(input, { target: { value: "@陈" } });
    fireEvent.click(await screen.findByRole("option", { name: "选择陈晨" }));
    fireEvent.change(input, { target: { value: "你怎么复盘？" } });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    fireEvent.click(await screen.findByRole("button", { name: /每次复盘都先听原话/ }));
    expect(await screen.findByText(/陈晨 · 系统核验/)).toBeInTheDocument();
    expect(copilotMocks.getExpertEvidence).toHaveBeenCalledWith(99, 202);
    expect(screen.queryByText(/库内 S1/)).not.toBeInTheDocument();
    expect(screen.getByText(/机构报道/)).toBeInTheDocument();
  });

  it("shows up to three confirmed excerpts before the answer and retracts them when attribution changes", async () => {
    const person = { id: 41, display_name: "陈晨", aliases: [], identity_note: "", role: "guest" as const, status: "confirmed" as const, status_reason: "" };
    copilotMocks.getContext.mockResolvedValue({ ...scopeForEpisode(201), people: [person], index_ready: true });
    let withdraw: (() => void) | undefined;
    copilotMocks.ask.mockImplementation(async (_id, _request, onEvent: (e: EpisodeCopilotStreamEvent) => void) => {
      const base = { transcript_used: true, private_note_included: false };
      const first = {
        episode_id: 201, episode_title: "复盘", podcast_title: "测试节目", source_version: "artifact-9", fragment_order: 3,
        person_id: 41, start_ms: 72000, published_at: "2025-05-01", text: "每次复盘都先听原话。",
      };
      onEvent({ ...base, type: "library_evidence", semantic_status: "unavailable", evidence: [
        first,
        { ...first, fragment_order: 4, text: "其次核对当时的决定。" },
        { ...first, fragment_order: 5, text: "最后再讨论改进办法。" },
        { ...first, fragment_order: 6, text: "其他相关发言。" },
      ] });
      await new Promise<void>((resolve) => { withdraw = resolve; });
      onEvent({ ...base, type: "error", code: "person_attribution_changed", message: "发言归属已更新，请重新提问。", retryable: true });
    });
    render(<EpisodeCopilotPanel item={item} />);
    const input = await screen.findByRole("textbox", { name: "向单集助手提问" });
    fireEvent.change(input, { target: { value: "@陈" } });
    fireEvent.click(await screen.findByRole("option", { name: "选择陈晨" }));
    fireEvent.change(input, { target: { value: "你怎么复盘？" } });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    const quote = await screen.findByRole("button", { name: /每次复盘都先听原话/ });
    expect(quote).toHaveAttribute("data-source-version", "artifact-9");
    expect(quote).toHaveTextContent("01:12");
    const next = screen.getByRole("button", { name: /其次核对当时的决定/ });
    const last = screen.getByRole("button", { name: /最后再讨论改进办法/ });
    expect(next).toHaveAttribute("data-persona-evidence", "2");
    expect(last).toHaveAttribute("data-persona-evidence", "3");
    expect(screen.queryByRole("button", { name: /其他相关发言/ })).not.toBeInTheDocument();
    expect(screen.getByText(/本地语义检索暂时不可用/)).toBeInTheDocument();
    withdraw!();
    await waitFor(() => expect(quote).not.toBeInTheDocument());
    expect(next).not.toBeInTheDocument();
    expect(last).not.toBeInTheDocument();
    expect(await screen.findByRole("button", { name: /重试/ })).toBeInTheDocument();
  });

  it("shows the supported side with its own original and removes both on correction", async () => {
    const person = { id: 41, display_name: "陈晨", aliases: [], identity_note: "", role: "guest" as const, status: "confirmed" as const, status_reason: "" };
    copilotMocks.getContext.mockResolvedValue({ ...scopeForEpisode(201), people: [person], index_ready: true });
    let withdraw: (() => void) | undefined;
    copilotMocks.ask.mockImplementation(async (_id, _request, onEvent: (e: EpisodeCopilotStreamEvent) => void) => {
      const base = { transcript_used: true, private_note_included: false };
      onEvent({
        ...base,
        type: "library_evidence",
        semantic_status: "ready",
        finding: { text: "他会先听录音再复盘。", source: 2 },
        evidence: [
          {
            episode_id: 201, episode_title: "先前的检索", podcast_title: "测试",
            source_version: "artifact-9", fragment_order: 1, person_id: 41,
            start_ms: 0, published_at: "2025-05-01", text: "另一条原话。",
          },
          {
            episode_id: 201, episode_title: "复盘", podcast_title: "测试节目",
            source_version: "artifact-9", fragment_order: 3, person_id: 41,
            start_ms: 72000, published_at: "2025-05-01", text: "每次复盘都先听原话。",
          },
        ],
      });
      onEvent({ ...base, type: "answer_delta", message: "另一集里，" });
      await new Promise<void>((resolve) => { withdraw = resolve; });
      onEvent({ ...base, type: "error", code: "person_attribution_changed", message: "发言归属已更新，请重新提问。", retryable: true });
    });
    render(<EpisodeCopilotPanel item={item} />);
    const input = await screen.findByRole("textbox", { name: "向单集助手提问" });
    fireEvent.change(input, { target: { value: "@陈" } });
    fireEvent.click(await screen.findByRole("option", { name: "选择陈晨" }));
    fireEvent.change(input, { target: { value: "你怎么复盘？" } });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    const quote = await screen.findByRole("button", { name: /每次复盘都先听原话/ });
    expect(quote).toHaveAttribute("data-source-version", "artifact-9");
    expect(quote).toHaveTextContent("01:12");
    const claim = screen.getByText("他会先听录音再复盘。 [库内 S2]");
    expect(claim).toBeInTheDocument();
    expect(quote).toHaveAttribute("data-persona-evidence", "2");
    expect(quote).toHaveAttribute("data-fragment-order", "3");
    expect(screen.queryByRole("button", { name: /另一条原话/ })).not.toBeInTheDocument();
    withdraw!();
    await waitFor(() => expect(quote).not.toBeInTheDocument());
    expect(claim).not.toBeInTheDocument();
    expect(await screen.findByRole("button", { name: /重试/ })).toBeInTheDocument();
  });

  it("distinguishes namesakes by accessible identity descriptions and sends the selected ID", async () => {
    const people = [
      { id: 41, display_name: "陈晨", aliases: [], identity_note: "建筑师", role: "guest" as const, status: "confirmed" as const, status_reason: "" },
      { id: 42, display_name: "陈晨", aliases: [], identity_note: "急诊医生", role: "guest" as const, status: "confirmed" as const, status_reason: "" },
    ];
    copilotMocks.getContext.mockResolvedValue({ ...scopeForEpisode(201), people, index_ready: true });
    copilotMocks.getPeople.mockResolvedValue({ episode_id: 201, source_version: "v1", index_ready: true, people, attributions: [] });
    render(<EpisodeCopilotPanel item={item} />);
    const composer = await screen.findByRole("textbox", { name: "向单集助手提问" });
    fireEvent.change(composer, { target: { value: "@陈" } });
    expect(await screen.findByRole("option", { name: "选择陈晨", description: "嘉宾 · 建筑师" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("option", { name: "选择陈晨", description: "嘉宾 · 急诊医生" }));
    fireEvent.change(composer, { target: { value: "你如何安排工作顺序？" } });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await waitFor(() => expect(copilotMocks.ask).toHaveBeenCalledWith(201, expect.objectContaining({ target_person_id: 42 }), expect.any(Function), expect.any(AbortSignal)));
  });

  it("selects one @ person, sends a structured id, and blocks pending 模拟回答", async () => {
    const zhang = {
      id: 9,
      display_name: "张三",
      aliases: ["老张"],
      identity_note: "技术漫谈主播",
      role: "host" as const,
      status: "confirmed" as const,
      status_reason: "",
    };
    const pending = {
      id: 4,
      display_name: "匿名工程师",
      aliases: [],
      identity_note: "",
      role: "guest" as const,
      status: "pending" as const,
      status_reason: "anonymous",
    };
    vi.mocked(episodeCopilotApi.getContext).mockResolvedValue({
      ...scopeForEpisode(201),
      people: [zhang, pending],
      index_ready: true,
    });
    copilotMocks.getPeople.mockResolvedValue({
      episode_id: 201,
      source_version: "v1",
      index_ready: true,
      people: [zhang, pending],
      attributions: [
        {
          id: 1,
          source_kind: "transcript",
          source_version: "v1",
          fragment_order: 1,
          speaker_label: "Speaker 1",
          start_ms: 0,
          text: "待确认片段",
          status: "pending",
        },
      ],
    });

    render(<EpisodeCopilotPanel item={item} />);
    const composer = await screen.findByRole("textbox", {
      name: "向单集助手提问",
    });
    fireEvent.change(composer, { target: { value: "@张" } });
    fireEvent.click(await screen.findByRole("option", { name: "选择张三" }));
    expect(screen.getByTestId("copilot-person-chip")).toHaveTextContent("张三");
    fireEvent.change(composer, { target: { value: "加班怎么看" } });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await waitFor(() => expect(episodeCopilotApi.ask).toHaveBeenCalled());
    expect(episodeCopilotApi.ask).toHaveBeenCalledWith(
      201,
      expect.objectContaining({
        question: "加班怎么看",
        target_person_id: 9,
      }),
      expect.any(Function),
      expect.any(AbortSignal),
    );

    fireEvent.click(screen.getByRole("button", { name: "清除人物选择" }));
    fireEvent.change(composer, { target: { value: "@匿" } });
    fireEvent.click(
      await screen.findByRole("option", { name: "选择匿名工程师" }),
    );
    expect(
      screen.getByText(/待确认人物不能提交模拟回答/),
    ).toBeInTheDocument();
    fireEvent.change(composer, { target: { value: "降本方案" } });
    expect(screen.getByRole("button", { name: "提问" })).toBeDisabled();
    fireEvent.keyDown(composer, { key: "Enter" });
    expect(episodeCopilotApi.ask).toHaveBeenCalledTimes(1);
  });

  it("opens transcript people management while preserving the question", async () => {
    copilotMocks.getContext.mockResolvedValue({...scopeForEpisode(201),transcript_available:true});
    const onManagePeople=vi.fn();
    render(<EpisodeCopilotPanel item={item} onManagePeople={onManagePeople}/>);
    const composer=await screen.findByRole("textbox",{name:"向单集助手提问"});
    fireEvent.change(composer,{target:{value:"如何安排工作？"}});
    const context = await openContextMenu();
    fireEvent.click(within(context).getByRole("button",{name:"到逐字稿确认人物"}));
    expect(onManagePeople).toHaveBeenCalledOnce();
    expect(composer).toHaveValue("如何安排工作？");
    expect(screen.queryByRole("button",{name:"识别本集人物"})).not.toBeInTheDocument();
    expect(copilotMocks.correctAppearance).not.toHaveBeenCalled();
  });

  it("invalidates a removed target after transcript edits without rebinding its namesake", async () => {
    const person={id:9,display_name:"张三",aliases:[],identity_note:"本集嘉宾",role:"guest" as const,status:"confirmed" as const,status_reason:""};
    copilotMocks.getContext.mockResolvedValue({...scopeForEpisode(201),people:[person]});
    render(<EpisodeCopilotPanel item={item}/>);
    const composer=await screen.findByRole("textbox",{name:"向单集助手提问"});
    fireEvent.change(composer,{target:{value:"@张"}});
    fireEvent.click(await screen.findByRole("option",{name:"选择张三"}));
    fireEvent.change(composer,{target:{value:"保留这个问题"}});
    copilotMocks.getContext.mockResolvedValue({...scopeForEpisode(201),people:[{...person,id:10}]});
    act(()=>window.dispatchEvent(new CustomEvent("episode-people-changed",{detail:201})));
    await waitFor(()=>expect(screen.queryByTestId("copilot-person-chip")).not.toBeInTheDocument());
    expect(composer).toHaveValue("保留这个问题");
    expect(screen.getByRole("alert")).toHaveTextContent("原选人物已失效");
  });

  it("does not generate suggestions when Copilot is opened", async () => {
    copilotMocks.getContext.mockResolvedValue({...scopeForEpisode(201),transcript_available:true});
    render(<EpisodeCopilotPanel item={item} onManagePeople={vi.fn()} />);
    await screen.findByRole("textbox",{name:"向单集助手提问"});
    const context = await openContextMenu();
    expect(copilotMocks.preparePeople).not.toHaveBeenCalled();
    expect(screen.queryByRole("button",{name:"纠正发言归属"})).not.toBeInTheDocument();
    expect(within(context).getByRole("button",{name:"到逐字稿确认人物"})).toBeInTheDocument();
  });

  it("does not submit while IME is composing", async () => {
    render(<EpisodeCopilotPanel item={item} />);
    const composer = await screen.findByRole("textbox", {
      name: "向单集助手提问",
    });
    fireEvent.change(composer, { target: { value: "加班" } });
    fireEvent.keyDown(composer, { key: "Enter", isComposing: true, keyCode: 229 });
    expect(episodeCopilotApi.ask).not.toHaveBeenCalled();
  });

  it("clears the selected person when switching episodes", async () => {
    vi.mocked(episodeCopilotApi.getContext).mockResolvedValue({
      ...scopeForEpisode(201),
      people: [
        {
          id: 9,
          display_name: "张三",
          aliases: [],
          identity_note: "",
          role: "host",
          status: "confirmed",
          status_reason: "",
        },
      ],
    });
    const { rerender } = render(<EpisodeCopilotPanel item={item} />);
    const composer = await screen.findByRole("textbox", {
      name: "向单集助手提问",
    });
    fireEvent.change(composer, { target: { value: "@张" } });
    fireEvent.click(await screen.findByRole("option", { name: "选择张三" }));
    expect(screen.getByTestId("copilot-person-chip")).toBeInTheDocument();
    rerender(
      <EpisodeCopilotPanel
        item={{ ...item, episode_id: 202, episode_title: "另一集" }}
      />,
    );
    await waitFor(() =>
      expect(screen.queryByTestId("copilot-person-chip")).not.toBeInTheDocument(),
    );
  });

  it("jumps sourced answers to the transcript fragment without editing attribution in Copilot", async () => {
    const zhang = {
      id: 9,
      display_name: "张三",
      aliases: ["老张"],
      identity_note: "技术漫谈主播",
      role: "host" as const,
      status: "confirmed" as const,
      status_reason: "",
    };
    vi.mocked(episodeCopilotApi.getContext).mockResolvedValue({
      ...scopeForEpisode(201),
      people: [zhang],
      index_ready: true,
    });
    copilotMocks.getPeople.mockResolvedValue({
      episode_id: 201,
      source_version: "v1",
      index_ready: true,
      people: [zhang],
      attributions: [
        {
          id: 7,
          source_kind: "transcript",
          source_version: "v1",
          fragment_order: 7,
          speaker_label: "Speaker 2",
          start_ms: 120000,
          text: "待确认片段",
          status: "pending",
        },
      ],
    });
    copilotMocks.correctAttribution.mockResolvedValue({
      episode_id: 201,
      source_version: "v1",
      index_ready: true,
      people: [zhang],
      attributions: [
        {
          id: 7,
          source_kind: "transcript",
          source_version: "v1",
          fragment_order: 7,
          speaker_label: "Speaker 2",
          start_ms: 120000,
          text: "待确认片段",
          status: "confirmed",
        },
      ],
    });
    vi.mocked(episodeCopilotApi.ask).mockImplementation(
      async (_episodeId, _request, onEvent) => {
        onEvent({
          type: "answer_delta",
          message:
            "基于公开表达的 AI 模拟，非本人回复\n\n我不赞成无限制加班 [库内 S1]。\n\n## 库内来源\n\n- [库内 S1] 单集 201 · 2025-03-12 · 片段 3\n",
          transcript_used: true,
          private_note_included: false,
        });
        onEvent({
          type: "complete",
          message: "回答完成",
          transcript_used: true,
          private_note_included: false,
          first_content_ms: 120,
          total_ms: 420,
        });
      },
    );
    const transcriptTab = document.createElement("button");
    transcriptTab.id = "detail-tab-transcript";
    const artifactTab = document.createElement("button");
    artifactTab.id = "processing-artifact-tab-transcript";
    const root = document.createElement("div");
    root.setAttribute("data-copilot-source", "transcript");
    root.setAttribute("data-copilot-episode-id", "201");
    const fragment = document.createElement("article");
    fragment.setAttribute("data-fragment-order", "3");
    fragment.scrollIntoView = vi.fn();
    root.append(fragment);
    document.body.append(transcriptTab, artifactTab, root);
    const clickTranscript = vi.spyOn(transcriptTab, "click");
    const clickArtifact = vi.spyOn(artifactTab, "click");

    render(<EpisodeCopilotPanel item={item} />);
    const composer = await screen.findByRole("textbox", {
      name: "向单集助手提问",
    });
    fireEvent.change(composer, { target: { value: "@张" } });
    fireEvent.click(await screen.findByRole("option", { name: "选择张三" }));
    fireEvent.change(composer, { target: { value: "他对加班怎么看？" } });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开来源 · 单集 201 · 2025-03-12 · 片段 3",
      }),
    );
    expect(clickTranscript).toHaveBeenCalled();
    expect(clickArtifact).toHaveBeenCalled();
    expect(fragment.scrollIntoView).toHaveBeenCalledWith({ block: "center" });

    expect(screen.queryByRole("button", {name:"纠正发言归属"})).not.toBeInTheDocument();
    expect(copilotMocks.correctAttribution).not.toHaveBeenCalled();
  });
});
