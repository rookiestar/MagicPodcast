import {
  act,
  fireEvent,
  render as testingRender,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { useState, type ReactElement } from "react";
import { renderToString } from "react-dom/server";
import { SWRConfig } from "swr";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { navigate } from "@/lib/navigation";
import DiscoveryDesk from "../DiscoveryDesk";
import { availableTagCache } from "@/lib/tagAvailabilityCache";
import type { Tag } from "@/types";
import type { DiscoveryCandidate, DiscoveryConsumptionResponse } from "@/types/discovery";

const apiMocks = vi.hoisted(() => ({
  episodeGetTags: vi.fn(),
  episodeGetNotes: vi.fn(),
  episodeAddTag: vi.fn(),
  episodeRemoveTag: vi.fn(),
  episodeUpdateNotes: vi.fn(),
  podcastGetTags: vi.fn(),
  podcastGetNotes: vi.fn(),
  podcastAddTag: vi.fn(),
  podcastRemoveTag: vi.fn(),
  podcastUpdateNotes: vi.fn(),
  tagList: vi.fn(),
  tagCreate: vi.fn(),
}));

vi.mock("@/lib/api", () => ({
  episodeApi: {
    getTags: apiMocks.episodeGetTags,
    getNotes: apiMocks.episodeGetNotes,
    addTag: apiMocks.episodeAddTag,
    removeTag: apiMocks.episodeRemoveTag,
    updateNotes: apiMocks.episodeUpdateNotes,
  },
  podcastApi: {
    getTags: apiMocks.podcastGetTags,
    getNotes: apiMocks.podcastGetNotes,
    addTag: apiMocks.podcastAddTag,
    removeTag: apiMocks.podcastRemoveTag,
    updateNotes: apiMocks.podcastUpdateNotes,
  },
  tagApi: {
    list: apiMocks.tagList,
    create: apiMocks.tagCreate,
  },
}));

vi.mock("@/lib/toast", () => ({
  toast: {
    error: vi.fn(),
  },
}));

const aiTag: Tag = { id: 1, name: "AI", color: "#7a2f27" };
const productTag: Tag = { id: 2, name: "产品", color: "#1768d0" };
const queueLabelsForTest = {
  focus: "Focus",
  someday: "Someday",
  done: "Done",
} as const;

function render(ui: ReactElement) {
  return testingRender(
    <SWRConfig value={{ provider: () => new Map() }}>{ui}</SWRConfig>,
  );
}

function openPreview(episodeID: number) {
  act(() => {
    navigate(`/discovery?episode=${episodeID}`);
  });
}

function setWindowViewport(width: number, height: number) {
  Object.defineProperty(window, "innerWidth", {
    configurable: true,
    value: width,
  });
  Object.defineProperty(window, "innerHeight", {
    configurable: true,
    value: height,
  });
}

function makePagedCandidates(count: number) {
  return Array.from({ length: count }, (_, index) => ({
    ...candidates[0],
    episode_id: 100 + index,
    episode_title: `分页单集 ${index + 1}`,
    candidate_time: new Date(
      Date.UTC(2026, 6, 29, 8, 0, 0) - index * 60_000,
    ).toISOString(),
  }));
}

const candidates: DiscoveryCandidate[] = [
  {
    episode_id: 11,
    podcast_id: 1,
    podcast_title: "声东击西",
    podcast_author: "声动活泼",
    podcast_cover_url: "https://example.com/cover-a.jpg",
    episode_title: "模型能力如何转向真实应用",
    episode_no: "E11",
    duration: 3120,
    candidate_time: "2026-07-29T08:00:00Z",
    time_basis: "fetched_at",
    source: "最近更新",
    show_notes: "<p>第一条可核对内容</p>",
    show_notes_status: "available",
    original_url: "https://example.com/episodes/11",
    image_url: "",
    decision_state: "pending",
    pre_reads: [
      {
        kind: "summary",
        label: "摘要",
        status: "available",
        content: "这是一段基于 Show Notes 的摘要。",
        sources: [
          { kind: "show_notes", label: "Show Notes" },
          {
            kind: "original_link",
            label: "原始链接",
            url: "https://example.com/episodes/11",
          },
        ],
        generated_at: "2026-07-29T08:05:00Z",
        version: "evidence-v1",
      },
      {
        kind: "viewpoints",
        label: "观点",
        status: "available",
        content: "Show Notes 中可核对的观点。",
        sources: [{ kind: "show_notes", label: "Show Notes" }],
        generated_at: "2026-07-29T08:05:00Z",
        version: "evidence-v1",
      },
      {
        kind: "relevant",
        label: "与我相关",
        status: "available",
        content: "个人标签「AI 工具」与标题直接重合。",
        relation_strength: "明确相关",
        sources: [{ kind: "episode_tag", label: "单集标签：AI 工具" }],
        generated_at: "2026-07-29T08:05:00Z",
        version: "evidence-v1",
      },
      {
        kind: "challenge",
        label: "值得质疑",
        status: "available",
        content: "关键主张仍需回到原始链接或音频核对。",
        sources: [{ kind: "show_notes", label: "Show Notes" }],
        generated_at: "2026-07-29T08:05:00Z",
        version: "evidence-v1",
      },
    ],
  },
  {
    episode_id: 12,
    podcast_id: 2,
    podcast_title: "商业就是这样",
    podcast_author: "商业就是这样",
    podcast_cover_url: "https://example.com/cover-b.jpg",
    episode_title: "缺少 Show Notes 的边界项",
    episode_no: "E12",
    duration: 1800,
    candidate_time: "2026-07-28T08:00:00Z",
    time_basis: "fetched_at",
    source: "最近更新",
    show_notes: "",
    show_notes_status: "missing",
    original_url: "",
    image_url: "",
    decision_state: "pending",
    pre_reads: [
      {
        kind: "summary",
        label: "摘要",
        status: "missing",
        content: "Show Notes 暂缺，无法生成摘要。",
        sources: [],
        generated_at: "2026-07-29T08:05:00Z",
        version: "evidence-v1",
      },
      {
        kind: "viewpoints",
        label: "观点",
        status: "pending",
        content: "观点预读尚未完成。",
        sources: [],
        generated_at: "2026-07-29T08:05:00Z",
        version: "evidence-v1",
      },
      {
        kind: "relevant",
        label: "与我相关",
        status: "insufficient",
        content: "未发现个人标签或备注证据，不生成个人关联。",
        sources: [],
        generated_at: "2026-07-29T08:05:00Z",
        version: "evidence-v1",
      },
      {
        kind: "challenge",
        label: "值得质疑",
        status: "failed",
        content: "预读失败，请直接核对原始信息。",
        sources: [],
        generated_at: "2026-07-29T08:05:00Z",
        version: "evidence-v1",
      },
    ],
  },
];

describe("DiscoveryDesk", () => {
  beforeEach(() => {
    setWindowViewport(1024, 768);
    Object.defineProperty(window, "visualViewport", {
      configurable: true,
      value: undefined,
    });
    window.history.replaceState(null, "", "/discovery");
    vi.clearAllMocks();
    availableTagCache.clear();
    apiMocks.episodeGetTags.mockImplementation(async (id: number) =>
      id === 11 ? [aiTag] : [],
    );
    apiMocks.episodeGetNotes.mockImplementation(async (id: number) =>
      id === 11 ? "单集旧备注" : "",
    );
    apiMocks.podcastGetTags.mockResolvedValue([productTag]);
    apiMocks.podcastGetNotes.mockResolvedValue("节目旧备注");
    apiMocks.episodeAddTag.mockResolvedValue(undefined);
    apiMocks.episodeRemoveTag.mockResolvedValue(undefined);
    apiMocks.episodeUpdateNotes.mockResolvedValue(undefined);
    apiMocks.podcastAddTag.mockResolvedValue(undefined);
    apiMocks.podcastRemoveTag.mockResolvedValue(undefined);
    apiMocks.podcastUpdateNotes.mockResolvedValue(undefined);
    apiMocks.tagList.mockResolvedValue([aiTag, productTag]);
    apiMocks.tagCreate.mockImplementation(
      async ({ name }: { name: string }) => ({
        id: 3,
        name,
        color: "#746b60",
      }),
    );
  });

  it("uses the episode thumbnail before falling back to the podcast cover once", () => {
    const candidate = {
      ...candidates[0],
      image_url: "https://image.xyzcdn.net/wrong-content-type.jpg",
    };
    render(<DiscoveryDesk candidates={[candidate]} />);
    const cover = () => screen.getByRole("img", { name: "声东击西封面" });
    expect(new URL(cover().getAttribute("src") ?? "", location.origin).searchParams.get("url")).toMatch(/^\/images\/covers\/episodes\/11\/[0-9a-f]{8}\/small$/);

    fireEvent.error(cover());
    expect(new URL(cover().getAttribute("src") ?? "", location.origin).searchParams.get("url")).toMatch(/^\/images\/covers\/podcasts\/1\/[0-9a-f]{8}\/small$/);

    fireEvent.error(cover());
    expect(screen.getByText("暂无封面")).toBeInTheDocument();
    expect(screen.queryByRole("img", { name: "声东击西封面" })).not.toBeInTheDocument();
  });

  it("falls back when the episode thumbnail already failed before hydration", () => {
    const complete = vi.spyOn(HTMLImageElement.prototype, "complete", "get");
    complete.mockImplementation(function (this: HTMLImageElement) {
      return new URL(this.getAttribute("src") ?? "", location.origin).searchParams.get("url")?.startsWith("/images/covers/episodes/") ?? false;
    });

    try {
      render(<DiscoveryDesk candidates={[{
        ...candidates[0],
        image_url: "https://image.xyzcdn.net/missing-before-hydration.jpg",
      }]} />);
      const cover = screen.getByRole("img", { name: "声东击西封面" });
      expect(new URL(cover.getAttribute("src") ?? "", location.origin).searchParams.get("url")).toMatch(/^\/images\/covers\/podcasts\/1\/[0-9a-f]{8}\/small$/);
    } finally {
      complete.mockRestore();
    }
  });

  it("leaves IME and child-handled Escape alone before normal draft and preview dismissal", async () => {
    const discard = vi.fn(() => false);
    vi.stubGlobal("confirm", discard);
    window.history.replaceState({}, "", "/discovery?episode=11");
    render(<DiscoveryDesk candidates={candidates} />);
    fireEvent.click(screen.getByRole("button", { name: "编辑标签与备注" }));
    const panel = await screen.findByRole("complementary", { name: "标签与备注编辑" });
    const editor = within(panel);
    await waitFor(() => expect(editor.queryByText("正在加载标签与备注…")).not.toBeInTheDocument());
    fireEvent.click(editor.queryByRole("button", { name: "编辑" }) ?? editor.getByRole("button", { name: "＋ 添加备注" }));
    const input = editor.getByPlaceholderText("添加备注...");
    input.focus();
    fireEvent.change(input, { target: { value: "abcd 待确认" } });
    fireEvent.compositionStart(input);
    const ime = { key: "Escape", isComposing: true };
    expect(fireEvent.keyDown(input, ime)).toBe(true);
    fireEvent.compositionEnd(input, { data: "" });
    // Some engines end composition before delivering the last IME key.
    expect(fireEvent.keyDown(input, { key: "Escape", keyCode: 229 })).toBe(true);
    input.addEventListener("keydown", (event) => event.preventDefault(), { once: true });
    fireEvent.keyDown(input, { key: "Escape" });
    expect(discard).not.toHaveBeenCalled();
    expect(input).toHaveFocus();
    expect(input).toHaveValue("abcd 待确认");
    expect(apiMocks.episodeUpdateNotes).not.toHaveBeenCalled();

    fireEvent.keyDown(input, { key: "Escape" });
    expect(discard).toHaveBeenCalledTimes(1);
    expect(input).toHaveFocus();
    expect(input).toHaveValue("abcd 待确认");
    discard.mockReturnValueOnce(true);
    fireEvent.keyDown(input, { key: "Escape" });
    expect(panel).not.toBeInTheDocument();
    const trigger = screen.getByRole("button", { name: "编辑标签与备注" });
    expect(fireEvent.keyDown(trigger, ime)).toBe(true);
    expect(trigger).toBeInTheDocument();
    fireEvent.keyDown(trigger, { key: "Escape" });
    await waitFor(() => expect(trigger).not.toBeInTheDocument());
    expect(apiMocks.episodeUpdateNotes).not.toHaveBeenCalled();
  });

  it("keeps preview focus and the draft through a failed save and retry", async () => {
    window.history.replaceState({}, "", "/discovery?episode=11");
    apiMocks.episodeUpdateNotes.mockRejectedValueOnce(new Error("连接中断"));
    render(<DiscoveryDesk candidates={candidates} />);
    fireEvent.click(screen.getByRole("button", { name: "编辑标签与备注" }));
    const editor = await screen.findByRole("complementary", { name: "标签与备注编辑" });
    await waitFor(() => expect(within(editor).queryByText("正在加载标签与备注…")).not.toBeInTheDocument());
    fireEvent.click(within(editor).queryByRole("button", { name: "编辑" }) ?? within(editor).getByRole("button", { name: "＋ 添加备注" }));
    const input = within(editor).getByPlaceholderText("添加备注...");
    input.focus();
    for (const value of ["a", "ab", "abcd", "abcd 中文"]) {
      fireEvent.change(input, { target: { value } });
      expect(input).toHaveFocus();
    }
    input.blur();
    fireEvent.click(within(editor).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(within(editor).getByRole("button", { name: "保存" })).toBeEnabled());
    expect(input).toHaveValue("abcd 中文");
    expect(input).toHaveFocus();
    expect(within(editor).getByRole("alert")).toHaveTextContent("连接中断");
    expect(within(editor).getByRole("alert")).toHaveTextContent("草稿已保留");
    fireEvent.click(within(editor).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(input).not.toBeInTheDocument());
    expect(within(editor).getByText("abcd 中文")).toBeVisible();
    expect(apiMocks.episodeUpdateNotes).toHaveBeenCalledTimes(2);
  });

  it("keeps the podcast draft available when both saving and refreshing fail offline", async () => {
    window.history.replaceState({}, "", "/discovery?episode=11");
    render(<DiscoveryDesk candidates={candidates} />);
    fireEvent.click(screen.getByRole("button", { name: "编辑标签与备注" }));
    const editor = within(screen.getByLabelText("标签与备注编辑"));
    await editor.findByText("单集旧备注");
    fireEvent.click(editor.getByRole("tab", { name: "Podcast" }));
    await editor.findByText("节目旧备注");
    fireEvent.click(editor.getByRole("button", { name: "编辑" }));
    const input = editor.getByPlaceholderText("添加备注...");
    fireEvent.change(input, { target: { value: "节目离线草稿" } });

    apiMocks.podcastUpdateNotes.mockRejectedValueOnce(new Error("offline"));
    apiMocks.podcastGetNotes.mockRejectedValueOnce(new Error("offline"));
    fireEvent.click(editor.getByRole("button", { name: "保存" }));
    await editor.findByRole("alert");
    expect(input).toBeVisible();
    expect(input).toHaveValue("节目离线草稿");
    fireEvent.click(editor.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(input).not.toBeInTheDocument());
    expect(editor.getByText("节目离线草稿")).toBeVisible();
    expect(apiMocks.podcastUpdateNotes).toHaveBeenCalledTimes(2);
    expect(apiMocks.podcastUpdateNotes).toHaveBeenLastCalledWith(
      candidates[0].podcast_id, "节目离线草稿", "节目旧备注",
    );
  });

  it("keeps unsaved preview notes when closing the editor is rejected", async () => {
    window.history.replaceState({}, "", "/discovery?episode=11");
    vi.stubGlobal("confirm", vi.fn(() => false));
    render(<DiscoveryDesk candidates={candidates} />);
    fireEvent.click(screen.getByRole("button", { name: "编辑标签与备注" }));
    const editor = await screen.findByRole("complementary", { name: "标签与备注编辑" });
    await waitFor(() => expect(within(editor).queryByText("正在加载标签与备注…")).not.toBeInTheDocument());
    const edit = within(editor).queryByRole("button", { name: "编辑" }) ?? within(editor).getByRole("button", { name: "＋ 添加备注" });
    fireEvent.click(edit);
    const textarea = editor.querySelector("textarea")!;
    fireEvent.change(textarea, { target: { value: "未保存预读备注" } });
    const close = within(editor).getByRole("button", { name: "收起编辑" });
    textarea.focus();
    textarea.setSelectionRange(2, 4);
    for (const control of [close, within(editor).getByRole("tab", { name: "Podcast" })]) {
      control.focus();
      fireEvent.click(control);
      expect(textarea).toHaveFocus();
      expect(textarea.selectionStart).toBe(2);
      expect(textarea.selectionEnd).toBe(4);
    }
    expect(textarea).toHaveValue("未保存预读备注");
    expect(editor).toBeInTheDocument();
    expect(window.location.search).toBe("?episode=11");
    vi.unstubAllGlobals();
  });

  it("restores a URL preview outside the supplied list without marking it read", async () => {
    window.history.replaceState({}, "", "/discovery?filter=unread&episode=12");
    const read = vi.fn();
    const load = vi.fn().mockResolvedValue(candidates[1]);
    render(<DiscoveryDesk candidates={[candidates[0]]} onRead={read} onLoadCandidateDetails={load} />);
    await screen.findByRole("dialog");
    expect(load).toHaveBeenCalledWith(12);
    expect(screen.getByRole("dialog")).toHaveTextContent(candidates[1].episode_title);
    expect(read).not.toHaveBeenCalled();
    act(() => { navigate("/discovery?episode=11"); });
    expect(screen.getByRole("dialog")).toHaveTextContent(candidates[0].episode_title);
    expect(read).not.toHaveBeenCalled();
  });

  it("leads with recent podcast content without duplicating global navigation", () => {
    const { container } = render(<DiscoveryDesk candidates={candidates} />);

    expect(
      screen.getByRole("region", { name: "工作流最近更新" }),
    ).toBeInTheDocument();
    expect(screen.queryByText("个人播客知识库")).not.toBeInTheDocument();
    expect(screen.queryByText("你的播客书架")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("navigation", { name: "知识管理入口" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("今日初筛工作区")).not.toBeInTheDocument();
    expect(screen.queryByText("先看 1 分钟")).not.toBeInTheDocument();
    expect(screen.queryByText("正在预览")).not.toBeInTheDocument();
    expect(screen.getByTestId("candidate-excerpt-11")).toHaveTextContent(
      "这是一段基于 Show Notes 的摘要。",
    );
    expect(screen.getByText("模型能力如何转向真实应用")).toHaveAttribute(
      "data-editorial-display-text",
      "true",
    );
    expect(container.querySelectorAll(".discovery-unread-dot")).toHaveLength(2);
    expect(
      container
        .querySelector(".discovery-index")
        ?.querySelector(".discovery-unread-dot"),
    ).not.toBeNull();
    expect(container.querySelector(".discovery-unread-indicator")).toBeNull();
  });

  it("states that recent updates are limited to workflow syncs", () => {
    render(<DiscoveryDesk candidates={[]} />);

    expect(
      screen.getByRole("region", { name: "工作流最近更新" }),
    ).toHaveTextContent("按工作流同步时间 · 最近 14 天");
    expect(
      screen.getByRole("heading", {
        name: "工作流暂时没有同步到新单集",
      }),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        "工作流抓取到的新单集会按系统同步时间显示在这里。",
      ),
    ).toBeInTheDocument();
  });

  it("uses Discovery as the section title and explains the rolling window", () => {
    render(<DiscoveryDesk candidates={candidates} />);

    const sidebar = screen.getByRole("complementary", {
      name: "Discovery 导航与筛选",
    });

    expect(
      screen.queryByText("订阅单集，按发布时间排序。"),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByText(
        "订阅更新、单集摘录、标签与备注，按原始内容留在同一处。",
      ),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByText("按发布时间陈列；日期缺失时，以更新时间补位。"),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Discovery" })).toHaveClass(
      "editorial-section-title",
    );
    expect(screen.getByText("最近更新 · 14 天")).toBeInTheDocument();
    expect(
      screen.getByText("按工作流同步时间 · 最近 14 天"),
    ).toBeInTheDocument();
    expect(sidebar.querySelector(".discovery-workbench-copy")).toHaveClass(
      "editorial-title-group",
    );
  });

  it("keeps Focus beside the filters in the shared left rail", () => {
    const { container } = render(
      <DiscoveryDesk
        candidates={candidates}
        reportContent={<section aria-label="精选报告">报告</section>}
        focusContent={<section aria-label="Focus 快捷摘要">Focus</section>}
      />,
    );

    expect(screen.getByText("共 02 集")).toBeInTheDocument();
    expect(screen.getByText("1 / 1")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "上一页" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "下一页" })).toBeDisabled();
    expect(screen.getByLabelText("精选报告")).toBeInTheDocument();
    const sidebar = screen.getByRole("complementary", {
      name: "Discovery 导航与筛选",
    });
    const focusRail = screen.getByRole("region", {
      name: "Focus 快捷区域",
    });
    expect(sidebar).toContainElement(focusRail);
    expect(focusRail).toContainElement(
      screen.getByLabelText("Focus 快捷摘要"),
    );
    expect(container.querySelector(".discovery-stream")).not.toContainElement(
      focusRail,
    );
    expect(screen.queryByRole("separator")).not.toBeInTheDocument();
  });


  it("rechecks the first batch when returning from a filtered view", async () => {
    const rows = makePagedCandidates(12);
    const request = vi.fn(async (url: string) => {
      const params = new URL(url, "http://local").searchParams;
      if (params.get("view") === "counts") {
        return Response.json({ success: true, counts: { all: 10, unread: 10, uncollected: 10 } });
      }
      return Response.json({ success: true, data: rows.slice(2, 6) });
    });
    vi.stubGlobal("fetch", request);
    try {
      render(<DiscoveryDesk candidates={rows.slice(0,8)} recentUntil={1711000100224} recentThroughID="41" />);
      const unread = await screen.findByRole("button", { name: "未读 10" });
      fireEvent.click(unread);
      await waitFor(() => expect(screen.queryByText("分页单集 1")).not.toBeInTheDocument());
      fireEvent.click(screen.getByRole("button", { name:"全部 10" }));
      await waitFor(() => expect(request.mock.calls.some(([url])=>{
        const params = new URL(url,"http://local").searchParams;
        return params.get("view")==="summary" && params.get("filter")==="all" &&
          params.get("offset")==="0" && params.get("through_id")==="41" &&
          !params.has("after") && !params.has("before");
      })).toBe(true));
      expect(screen.queryByText("分页单集 1")).not.toBeInTheDocument();
      expect(screen.getByText("分页单集 3")).toBeVisible();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("keeps page four and adjusts known saved states without reloading its rows", async () => {
    window.history.replaceState({}, "", "/discovery?page=4");
    const rows = makePagedCandidates(20);
    const request = vi.fn(async (url: string) => Response.json(url.includes("view=counts")
      ? { success: true, counts: { all: 20, unread: 20, uncollected: 20 } }
      : { success: true, data: rows.slice(12, 16) }));
    vi.stubGlobal("fetch", request);
    try {
      const props = { candidates: rows.slice(0, 4), recentUntil: 1711000100223, recentThroughID: "201" };
      const cache = new Map();
      const view = (state: "inbox" | null, read_at?: string) => (
        <SWRConfig value={{ provider: () => cache }}>
          <DiscoveryDesk {...props} changes={{ 112: { episode_id: 112, queue_state: state, read_at } }} />
        </SWRConfig>
      );
      const desk = testingRender(view(null));
      expect(await screen.findByText("4 / 5")).toBeVisible();
      expect(await screen.findByText("分页单集 13")).toBeVisible();
      request.mockClear();
      desk.rerender(view("inbox"));
      expect(await screen.findByRole("button", { name: "未收集 19" })).toBeVisible();
      expect(screen.getByRole("button", { name: "从 Inbox 移除" })).toBeVisible();
      desk.rerender(view(null));
      expect(await screen.findByRole("button", { name: "未收集 20" })).toBeVisible();
      desk.rerender(view(null, "2026-07-29T08:00:00Z"));
      expect(await screen.findByRole("button", { name: "未读 19" })).toBeVisible();
      expect(screen.getByText("4 / 5")).toBeVisible();
      expect(request).not.toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it.each([5, 10])("refills the uncollected page in one read after saving among %i rows", async (size) => {
    window.history.replaceState({}, "", "/discovery?filter=uncollected&page=2");
    let rows = makePagedCandidates(size);
    const request = vi.fn(async (url: string) => {
      const params = new URL(url, "http://local").searchParams;
      const offset = Number(params.get("offset"));
      return Response.json(params.get("view") === "counts"
        ? { success: true, counts: { all: size, unread: size, uncollected: size } }
        : { success: true, data: rows.slice(offset, offset + 4) });
    });
    vi.stubGlobal("fetch", request);
    try {
      const cache = new Map();
      const view = (saved: boolean) => (
        <SWRConfig value={{ provider: () => cache }}>
          <DiscoveryDesk candidates={rows.slice(0, 4)} recentUntil={1711000100223}
            recentThroughID="201" changes={saved ? { 104: { episode_id: 104, queue_state: "inbox" } } : {}} />
        </SWRConfig>
      );
      const desk = testingRender(view(false));
      expect(await screen.findByText("分页单集 5")).toBeVisible();
      expect(await screen.findByRole("button", { name: "未收集 " + size })).toBeVisible();
      request.mockClear();
      rows = rows.filter(item => item.episode_id !== 104);
      desk.rerender(view(true));
      expect(await screen.findByText(size === 5 ? "1 / 1" : "2 / 3")).toBeVisible();
      await waitFor(() => expect(screen.queryByText("分页单集 5")).toBeNull());
      expect(screen.getByText(size === 5 ? "分页单集 1" : "分页单集 9")).toBeVisible();
      expect(request).toHaveBeenCalledTimes(1);
      expect(request.mock.calls[0][0]).toContain("view=summary&filter=uncollected&offset=" + (size === 5 ? 0 : 4));
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("uses the last confirmed state during an outstanding filtered refill", async () => {
    window.history.replaceState({}, "", "/discovery?filter=uncollected&page=2");
    const rows = makePagedCandidates(12);
    const request = vi.fn(async (url: string) => {
      if (url.includes("view=counts")) {
        return Response.json({ counts: { all: 12, unread: 12, uncollected: 12 } });
      }
      if (url.includes("rows=")) return new Promise<Response>(() => {});
      return Response.json({ success: true, data: rows.slice(4, 8) });
    });
    vi.stubGlobal("fetch", request);
    try {
      const cache = new Map();
      const view = (state: "inbox" | null) => (
        <SWRConfig value={{ provider: () => cache }}>
          <DiscoveryDesk candidates={rows.slice(0, 4)} recentUntil={1711000100228}
            changes={{ 104: { episode_id: 104, queue_state: state } }} />
        </SWRConfig>
      );
      const desk = testingRender(view(null));
      expect(await screen.findByText("分页单集 5")).toBeVisible();
      expect(await screen.findByRole("button", { name: "未收集 12" })).toBeVisible();
      request.mockClear();
      for (const state of ["inbox", null, "inbox"] as const) {
        desk.rerender(view(state));
        expect(await screen.findByRole("button", { name: state ? "未收集 11" : "未收集 12" })).toBeVisible();
      }
      expect(request).toHaveBeenCalledTimes(3);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("keeps newer saves when an earlier recalibration returns late", async () => {
    window.history.replaceState({}, "", "/discovery?page=2");
    const rows = makePagedCandidates(12);
    let release!: (value: Response) => void;
    const delayed = new Promise<Response>((resolve) => { release = resolve; });
    const request = vi.fn(async (url: string) => {
      if (url.includes("view=counts")) {
        if (!url.includes("v=0")) {
          return Response.json({ counts: { all: 12, unread: 11, uncollected: 11 } });
        }
        return delayed;
      }
      return Response.json({ success: true, data: rows.slice(4, 8) });
    });
    vi.stubGlobal("fetch", request);
    try {
      const cache = new Map();
      const view = (saved: boolean) => (
        <SWRConfig value={{ provider: () => cache }}>
          <DiscoveryDesk candidates={rows.slice(0,4)} recentUntil={1711000100223}
            changes={saved ? { 104: { episode_id: 104, queue_state: "inbox" } } : {}} />
        </SWRConfig>
      );
      const desk = testingRender(view(false));
      expect(await screen.findByText("分页单集 5")).toBeVisible();
      request.mockClear();
      // Another tab invalidates the old count while the first read is pending.
      desk.rerender(view(false));
      expect(await screen.findByRole("button", { name: "未读 11" })).toBeVisible();
      expect(request).toHaveBeenCalledTimes(2);
      desk.rerender(view(true));
      expect(await screen.findByRole("button", { name: "未收集 10" })).toBeVisible();
      await act(async () => {
        release(Response.json({ counts: { all: 12, unread: 12, uncollected: 12 } }));
        await delayed;
      });
      expect(screen.getByRole("button", { name: "未读 11" })).toBeVisible();
      expect(screen.getByRole("button", { name: "未收集 10" })).toBeVisible();
      expect(screen.getByRole("button", { name: "从 Inbox 移除" })).toBeVisible();
      expect(request).toHaveBeenCalledTimes(2);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it.each(["counts", "summary", "both"])("retries only failed reads together (%s)", async (failure) => {
    window.history.replaceState({}, "", "/discovery?page=2");
    const rows = makePagedCandidates(12);
    let failing = true;
    const request = vi.fn(async (url: string) => {
      const view = new URL(url, "http://local").searchParams.get("view");
      if (failing && (failure === "both" || failure === view)) return new Response(null, { status: 500 });
      return Response.json(view === "counts"
        ? { success: true, counts: { all: 12, unread: 12, uncollected: 12 } }
        : { success: true, data: rows.slice(4, 8) });
    });
    vi.stubGlobal("fetch", request);
    try {
      render(<DiscoveryDesk candidates={rows.slice(0,4)} recentUntil={1711000100223} recentThroughID="201" />);
      expect(await screen.findByRole("alert")).toBeVisible();
      expect(screen.getAllByRole("button", { name: "重试" })).toHaveLength(1);
      if (failure === "counts") {
        expect(await screen.findByText("分页单集 5")).toBeVisible();
        expect(screen.getByRole("button", { name: "下一页" })).toBeEnabled();
      } else {
        expect(screen.getByText("分页单集 1")).toBeVisible();
      }
      failing = false;
      request.mockClear();
      fireEvent.click(screen.getByRole("button", { name: "重试" }));
      expect(await screen.findByText("2 / 3")).toBeVisible();
      await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
      expect(request.mock.calls.map(([url]) => new URL(url,"http://local").searchParams.get("view")).sort())
        .toEqual(failure === "both" ? ["counts", "summary"] : [failure]);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("waits for a slow count instead of walking backward through every empty page", async () => {
    window.history.replaceState({}, "", "/discovery?page=251");
    const rows = makePagedCandidates(4);
    let resolveCount!: (response: Response) => void;
    const counts = new Promise<Response>((resolve) => { resolveCount = resolve; });
    const offsets: number[] = [];
    vi.stubGlobal("fetch", async (url: string) => {
      const params = new URL(url, "http://local").searchParams;
      if (params.get("view") === "counts") return counts;
      const offset = Number(params.get("offset"));
      offsets.push(offset);
      return Response.json({ success: true, data: rows.slice(offset) });
    });
    try {
      render(<DiscoveryDesk candidates={rows} recentUntil={1711000100223} recentThroughID="1001" />);
      await waitFor(() => expect(offsets).toContain(1000));
      const n = rows.length;
      resolveCount(Response.json({ success: true, counts: { all: n, unread: n, uncollected: n } }));
      expect(await screen.findByText("1 / 1")).toBeVisible();
      expect(offsets.filter(offset => offset > 0)).toEqual([1000]);
      expect(screen.getByText("分页单集 4")).toBeVisible();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it.each([5, 9])("recovers the last readable page when the tail of %i episodes disappears", async (total) => {
    const rows = makePagedCandidates(total).map((item, index) => ({
      ...item, recent_after: `1711000100000:${total - index}`,
    }));
    let live = rows;
    vi.stubGlobal("fetch", async (url: string) => {
      const params = new URL(url, "http://local").searchParams;
      if (params.get("view") === "counts") {
        const n = live.length;
        return Response.json({ success: true, counts: { all: n, unread: n, uncollected: n } });
      }
      const offset = Number(params.get("offset"));
      const limit = Number(params.get("limit"));
      return Response.json({ success: true, data: live.slice(offset, offset + limit) });
    });
    try {
      render(<DiscoveryDesk candidates={rows.slice(0, 4)} recentUntil={1711000100223} recentThroughID={String(total)} />);
      const next = screen.getByRole("button", { name: "下一页" });
      await waitFor(() => expect(next).toBeEnabled());
      if (total === 9) {
        fireEvent.click(next);
        expect(await screen.findByText("分页单集 5")).toBeVisible();
      }
      live = rows.slice(0, -1);
      fireEvent.click(next);
      const last = live.length / 4;
      expect(await screen.findByText(`${last} / ${last}`)).toBeVisible();
      expect(next).toBeDisabled();
      expect(screen.getByText(`分页单集 ${live.length}`)).toBeVisible();
      expect(screen.queryByText("工作流暂时没有同步到新单集")).toBeNull();
      await waitFor(() => {
        expect(new URLSearchParams(window.location.search).get("page")).toBe(last > 1 ? String(last) : null);
      });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  function movingWindow(total: number, hasTail: boolean) {
    const rows = makePagedCandidates(9).map((item, index) => ({
      ...item, recent_after: `1711000100000:${9 - index}`,
    }));
    const live = rows.filter((_, index) => index !== 0 && index !== 3 && (hasTail || index !== 8));
    const request = vi.fn(async (url: string) => {
      const params = new URL(url, "http://local").searchParams;
      if (params.get("view") === "counts") {
        const position = live.findIndex(row => row.episode_id === Number(params.get("focus_id"))) + 1;
        return Response.json({ success: true, position, counts: { all: total, unread: total, uncollected: total } });
      }
      const after = params.get("after");
      const before = params.get("before");
      const limit = Number(params.get("limit"));
      const id = (row: typeof rows[number]) => Number(row.recent_after.split(":")[1]);
      const data = after
        ? live.filter(row => id(row) < Number(after.split(":")[1])).slice(0, limit)
        : before
          ? live.filter(row => id(row) > Number(before.split(":")[1])).slice(-limit)
          : live.slice(Number(params.get("offset")), Number(params.get("offset")) + limit);
      return Response.json({ success: true, data });
    });
    vi.stubGlobal("fetch", request);
    return rows;
  }

  it.each([
    { total: 7, hasTail: true },
    { total: 9, hasTail: false },
  ])("uses the next row when the count says $total and earlier episodes leave the window", async ({ total, hasTail }) => {
    const rows = movingWindow(total, hasTail);
    try {
      render(<DiscoveryDesk candidates={rows.slice(0, 4)} recentUntil={1711000100223} recentThroughID="9" />);
      const next = screen.getByRole("button", { name: "下一页" });
      await waitFor(() => expect(next).toBeEnabled());
      fireEvent.click(next);
      expect(await screen.findByText("分页单集 5")).toBeInTheDocument();
      expect(screen.getByText("分页单集 8")).toBeInTheDocument();
      expect(screen.queryByText("分页单集 9")).not.toBeInTheDocument();
      if (!hasTail) {
        expect(next).toBeDisabled();
        expect(screen.getByText("2 / 2")).toBeVisible();
        return;
      }
      expect(next).toBeEnabled();
      fireEvent.click(next);
      expect(await screen.findByText("分页单集 9")).toBeInTheDocument();
      expect(next).toBeDisabled();
      expect(window.location.search).toContain("page=3");
      fireEvent.click(screen.getByRole("button", { name: "上一页" }));
      expect(await screen.findByText("分页单集 5")).toBeInTheDocument();
      expect(next).toBeEnabled();
      fireEvent.click(next);
      expect(await screen.findByText("分页单集 9")).toBeInTheDocument();
      expect(next).toBeDisabled();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("keeps the page totals when a preview step marks the next row read", async () => {
    openPreview(100);
    const rows = makePagedCandidates(4);
    const request = vi.fn(async () => Response.json({
      success: true, counts: { all: 4, unread: 4, uncollected: 4 }, position: 1,
    }));
    const saved = { episode_id: 101, read_at: "2026-07-29T08:00:00Z", queue_state: null };
    const read = vi.fn(async () => saved);
    vi.stubGlobal("fetch", request);
    try {
      const cache = new Map();
      const view = (done: boolean) => (
        <SWRConfig value={{ provider: () => cache }}>
          <DiscoveryDesk candidates={rows} recentUntil={1711000100776} recentThroughID="103"
            changes={done ? { 101: saved } : {}} onRead={read} />
        </SWRConfig>
      );
      const desk = testingRender(view(false));
      expect(await screen.findByRole("button", { name: "未读 4" })).toBeVisible();
      request.mockClear();
      fireEvent.click(screen.getByRole("button", { name: "下一项" }));
      expect(await screen.findByRole("dialog", { name: "分页单集 2" })).toBeVisible();
      expect(read).toHaveBeenCalledExactlyOnceWith(101);
      desk.rerender(view(true));
      expect(await screen.findByRole("button", { name: "未读 3" })).toBeVisible();
      expect(request).not.toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("shares one summary with the next preview even when the read receipt arrives immediately", async () => {
    const rows = makePagedCandidates(7).map((row, index) => ({
      ...row, recent_after: `1711000100000:${7 - index}`,
    }));
    openPreview(103);
    const request = vi.fn(async (url: string) => Response.json(url.includes("view=counts")
      ? { success: true, position: 4, counts: { all: 7, unread: 7, uncollected: 7 } }
      : { success: true, data: rows.slice(4) }));
    vi.stubGlobal("fetch", request);
    try {
      function Preview() {
        const [changes, setChanges] = useState<Record<number, DiscoveryConsumptionResponse>>({});
        return <DiscoveryDesk candidates={rows.slice(0, 4)} recentUntil={1711000100229}
          recentThroughID="9" changes={changes}
          onRead={async (id) => {
            const saved = { episode_id: id, queue_state: null, read_at: new Date().toISOString() };
            setChanges({ [id]: saved });
            return saved;
          }} />;
      }
      render(<Preview />);
      expect(await screen.findByRole("button", { name: "未读 7" })).toBeVisible();
      request.mockClear();
      fireEvent.click(screen.getByRole("button", { name: "下一项" }));
      expect(await screen.findByRole("dialog", { name: "分页单集 5" })).toBeVisible();
      expect(await screen.findByRole("button", { name: "未读 6" })).toBeVisible();
      expect(await screen.findByText("分页单集 7")).toBeVisible();
      expect(new URLSearchParams(window.location.search).get("page")).toBe("2");
      expect(request.mock.calls.map(([url]) => url)).toEqual([
        expect.stringContaining("offset=4&limit=5&after="),
      ]);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("walks across a changed boundary in preview without skipping episodes or resetting to the rank page", async () => {
    const rows = movingWindow(7, true);
    try {
      openPreview(103);
      render(<DiscoveryDesk candidates={rows.slice(0, 4)} recentUntil={1711000100223} recentThroughID="9" />);
      const next = () => screen.getByRole("button", { name: "下一项" });
      const back = () => screen.getByRole("button", { name: "上一项" });
      await waitFor(() => expect(next()).toBeEnabled());
      for (const n of [5, 6, 7, 8, 9]) {
        fireEvent.click(next());
        expect(await screen.findByRole("dialog", { name: "分页单集 " + n })).toBeVisible();
      }
      expect(next()).toBeDisabled();
      expect(await screen.findByText("7 / 7")).toBeVisible();
      expect(within(screen.getByRole("dialog")).getByText("7 / 7")).toBeInTheDocument();
      for (const n of [8, 7, 6, 5, 3, 2]) {
        fireEvent.click(back());
        expect(await screen.findByRole("dialog", { name: "分页单集 " + n })).toBeVisible();
      }
      await waitFor(() => expect(back()).toBeDisabled());
      expect(screen.getByText("1 / 7")).toBeVisible();
      fireEvent.click(next());
      expect(await screen.findByRole("dialog", { name: "分页单集 3" })).toBeVisible();
      fireEvent.click(next());
      expect(await screen.findByRole("dialog", { name: "分页单集 5" })).toBeVisible();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("keeps the last usable page through slow reads, failure and retry", async () => {
    const rows = makePagedCandidates(12).map((row, i) => ({ ...row, recent_after: `1711000100000:${12 - i}` }));
    let rejectPage!: (error: Error) => void;
    const slow = new Promise<Response>((_, reject) => { rejectPage = reject; });
    let requests = 0;
    const request = vi.fn(async (url: string) => {
      if (url.includes("view=counts")) return Response.json({ success: true, counts: { all: 12, unread: 12, uncollected: 12 } });
      const params = new URL(url, "http://local").searchParams;
      const start = Number(params.get("offset"));
      if (start === 8 && ++requests === 1) return slow;
      return Response.json({ success: true, data: rows.slice(start, start + Number(params.get("limit"))) });
    });
    vi.stubGlobal("fetch", request);
    try {
      render(<DiscoveryDesk candidates={rows.slice(0,8)} recentUntil={1711000100223} recentThroughID="9007199254740993" />);
      const next = screen.getByRole("button", { name: "下一页" });
      await waitFor(() => expect(next).toBeEnabled());
      fireEvent.click(next);
      expect(await screen.findByText("分页单集 5")).toBeInTheDocument();
      fireEvent.click(next);
      await waitFor(() => expect(requests).toBe(1));
      const touched = request.mock.calls.map(([url]) => new URL(url, "http://local").searchParams);
      expect(touched.some((q) => q.get("view") === "counts")).toBe(true);
      expect(touched.some((q) => q.get("offset") === "8" && q.get("after") === "1711000100000:5")).toBe(true);
      expect(touched.every((q) => q.get("view") !== "counts" || !q.has("after"))).toBe(true);
      expect(touched.every((q) => q.get("through_id") === "9007199254740993")).toBe(true);

      expect(screen.getByText("分页单集 5")).toBeVisible();
      expect(screen.getByText("2 / 3")).toBeVisible();
      rejectPage(new Error("offline"));
      expect(await screen.findByText(/本页读取失败/)).toBeInTheDocument();
      expect(screen.getByText("分页单集 5")).toBeVisible();
      fireEvent.click(screen.getByRole("button", { name: "重试" }));
      expect(await screen.findByText("分页单集 9")).toBeVisible();
      expect(screen.getByText("3 / 3")).toBeVisible();
      expect(screen.queryByText("分页单集 5")).not.toBeInTheDocument();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("keeps a cached page visible when its background refresh fails", async () => {
    const rows = makePagedCandidates(12);
    const request = vi.fn(async (url: string) => url.includes("view=counts")
      ? Response.json({ success: true, counts: { all: 12, unread: 12, uncollected: 12 } })
      : new Response(null, { status: 503 }));
    vi.stubGlobal("fetch", request);
    const until = 1711000300333;
    const key = `/api/v1/discovery/candidates?paged=1&until=${until}&v=0&view=summary&filter=all&offset=4&limit=4`;
    try {
      window.history.replaceState({}, "", "/discovery?page=2");
      render(
        <SWRConfig value={{ fallback: { [key]: rows.slice(4, 8) } }}>
          <DiscoveryDesk candidates={rows.slice(0, 8)} recentUntil={until} />
        </SWRConfig>,
      );
      expect(await screen.findByText(/本页读取失败/)).toBeVisible();
      expect(screen.getByText("分页单集 5")).toBeVisible();
      expect(screen.getByText("2 / 3")).toBeVisible();
      expect(screen.queryByText("分页单集 1")).not.toBeInTheDocument();
    } finally {
      vi.unstubAllGlobals();
    }
  });


  it("locates a selected episode under the current filter before loading the target page", async () => {
    const anchor = { ...candidates[0], episode_id: 971, episode_title: "定位第 1001 项" };
    const request = vi.fn(async (url: string) => {
      const q = new URL(url, "http://local").searchParams;
      if (q.get("view") === "counts") {
        return Response.json({ success: true, counts: { all: 1101, unread: 1001, uncollected: 802 }, position: 1001 });
      }
      return Response.json({ success: true, data: q.get("offset") === "1000" ? [anchor] : makePagedCandidates(4) });
    });
    vi.stubGlobal("fetch", request);
    try {
      const href = "/discovery?filter=unread&episode=971&page=3";
      window.history.replaceState({}, "", href);
      render(
        <DiscoveryDesk candidates={makePagedCandidates(8)} recentUntil={1711000100429}
          recentThroughID="1101" initialHref={href} />
      );
      expect(await screen.findByText("251 / 251")).toBeInTheDocument();
      await waitFor(() => expect(new URL(window.location.href).searchParams.get("page")).toBe("251"));
      const windows = request.mock.calls.map(([url]) => new URL(url, "http://local").searchParams);
      expect(windows.some((q) => q.get("view")==="counts" && q.get("focus_id")==="971" && q.get("filter")==="unread")).toBe(true);
      expect(windows.some((q) => q.get("view")==="summary" && q.get("offset")==="1000" && q.get("limit")==="4")).toBe(true);
      expect(windows.every((q) => q.get("through_id")==="1101")).toBe(true);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("loads a page beyond episode 1000 inside the original window", async () => {
    const request = vi.fn(async (url: string) => Response.json(url.includes("view=counts")
      ? { success: true, counts: { all: 1001, unread: 999, uncollected: 997 } }
      : { success: true, data: [{ ...candidates[0], episode_title: "末页单集" }] }));
    vi.stubGlobal("fetch", request);
    try {
      window.history.replaceState({}, "", "/discovery?page=251");
      render(<DiscoveryDesk candidates={makePagedCandidates(8)} recentUntil={1711000100222} initialHref="/discovery?page=251" />);
      expect(await screen.findByText("末页单集")).toBeInTheDocument();
      expect(await screen.findByText("251 / 251")).toBeInTheDocument();
      expect(request.mock.calls.some(([path]) => path.includes("until=1711000100222") && path.includes("offset=1000&limit=4"))).toBe(true);
      expect(screen.getByRole("button", { name: "下一页" })).toBeDisabled();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("paginates four at a time in a 1024 by 768 viewport", () => {
    const pagedCandidates = makePagedCandidates(5);

    render(<DiscoveryDesk candidates={pagedCandidates} />);

    expect(screen.getByTestId("discovery-candidate-viewport")).toBeInTheDocument();
    expect(screen.getByText("分页单集 1")).toBeInTheDocument();
    expect(screen.getByText("分页单集 4")).toBeInTheDocument();
    expect(screen.queryByText("分页单集 5")).not.toBeInTheDocument();
    expect(screen.getByText("1 / 2")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "下一页" }));

    expect(screen.queryByText("分页单集 1")).not.toBeInTheDocument();
    expect(screen.getByText("分页单集 5")).toBeInTheDocument();
    expect(screen.getByText("2 / 2")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "下一页" })).toBeDisabled();
  });

  it.each([
    [1280, 699, 3],
    [390, 844, 4],
    [1024, 768, 4],
    [1440, 900, 5],
    [1920, 1080, 6],
    [1920, 1200, 8],
    [480, 1200, 4],
    [1100, 1200, 5],
  ])(
    "shows the responsive page capacity at %i by %i",
    async (width, height, expectedCount) => {
      setWindowViewport(width, height);

      render(<DiscoveryDesk candidates={makePagedCandidates(9)} />);

      await waitFor(() =>
        expect(
          screen.getAllByRole("link", { name: /^打开单集工作台：分页单集/ }),
        ).toHaveLength(expectedCount),
      );
    },
  );

  it("uses visual viewport changes and keeps the open episode restorable", async () => {
    const visualViewport = Object.assign(new EventTarget(), {
      width: 1440,
      height: 900,
    });
    Object.defineProperty(window, "visualViewport", {
      configurable: true,
      value: visualViewport,
    });
    const pagedCandidates = makePagedCandidates(12);
    render(<DiscoveryDesk candidates={pagedCandidates} />);

    await waitFor(() =>
      expect(
        screen.getAllByRole("link", { name: /^打开单集工作台：分页单集/ }),
      ).toHaveLength(5),
    );
    fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    openPreview(109);

    visualViewport.width = 700;
    visualViewport.height = 650;
    act(() => {
      visualViewport.dispatchEvent(new Event("resize"));
    });

    await waitFor(() => {
      expect(screen.getByText("4 / 4")).toBeInTheDocument();
      expect(
        screen.getByRole("link", { name: "打开单集工作台：分页单集 10" }),
      ).toBeInTheDocument();
    });

    fireEvent.click(
      document.querySelector<HTMLButtonElement>(".discovery-preview-close")!,
    );
    await waitFor(() =>
      expect(
        screen.getByRole("link", { name: "打开单集工作台：分页单集 10" }),
      ).toHaveFocus(),
    );
  });

  it("keeps the current page anchor through consecutive viewport changes", async () => {
    setWindowViewport(1440, 900);
    render(<DiscoveryDesk candidates={makePagedCandidates(12)} />);

    await waitFor(() =>
      expect(
        screen.getAllByRole("link", { name: /^打开单集工作台：分页单集/ }),
      ).toHaveLength(5),
    );
    fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    screen.getByRole("button", { name: "下一页" }).focus();
    expect(
      screen.getByRole("link", { name: "打开单集工作台：分页单集 6" }),
    ).toBeInTheDocument();

    setWindowViewport(1280, 699);
    act(() => window.dispatchEvent(new Event("resize")));

    await waitFor(() => {
      expect(screen.getByText("2 / 4")).toBeInTheDocument();
      expect(
        screen.getByRole("link", { name: "打开单集工作台：分页单集 6" }),
      ).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "下一页" })).toHaveFocus();
    });

    setWindowViewport(1920, 1200);
    act(() => window.dispatchEvent(new Event("resize")));

    await waitFor(() => {
      expect(screen.getByText("1 / 2")).toBeInTheDocument();
      expect(
        screen.getByRole("link", { name: "打开单集工作台：分页单集 6" }),
      ).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "下一页" })).toHaveFocus();
    });
  });

  it("restores focus to a row action after responsive repagination", async () => {
    setWindowViewport(1440, 900);
    render(
      <DiscoveryDesk
        candidates={makePagedCandidates(6)}
        onDecision={vi.fn()}
      />,
    );

    await waitFor(() =>
      expect(
        screen.getAllByRole("link", { name: /^打开单集工作台：分页单集/ }),
      ).toHaveLength(5),
    );
    const fifthCandidate = screen
      .getByRole("link", { name: "打开单集工作台：分页单集 5" })
      .closest("article")!;
    within(fifthCandidate)
      .getByRole("button", { name: "收集到 Inbox" })
      .focus();

    setWindowViewport(1280, 699);
    act(() => window.dispatchEvent(new Event("resize")));

    await waitFor(() => {
      const resizedCandidate = screen
        .getByRole("link", { name: "打开单集工作台：分页单集 5" })
        .closest("article")!;
      expect(
        within(resizedCandidate).getByRole("button", {
          name: "收集到 Inbox",
        }),
      ).toHaveFocus();
    });
  });

  it("announces filter and total changes even when page count is unchanged", async () => {
    const filteredCandidates = makePagedCandidates(8).map(
      (candidate, index) =>
        index === 0
          ? { ...candidate, read_at: "2026-07-29T09:00:00Z" }
          : candidate,
    );
    render(<DiscoveryDesk candidates={filteredCandidates} />);

    expect(screen.getByRole("status")).toHaveTextContent(
      "当前筛选全部，共8 集，第 1 页，共2 页",
    );
    fireEvent.click(screen.getByRole("button", { name: "未读 7" }));

    await waitFor(() =>
      expect(screen.getByRole("status")).toHaveTextContent(
        "当前筛选未读，共7 集，第 1 页，共2 页",
      ),
    );
  });

  it("opens the episode workbench from the full recent-update card", () => {
    render(<DiscoveryDesk candidates={candidates} />);

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    const candidate = screen.getByRole("link", {
      name: "打开单集工作台：模型能力如何转向真实应用",
    });
    expect(candidate).toHaveAttribute(
      "href",
      "/episodes/11?from=discovery&mark_read=1",
    );
    expect(candidate).toHaveAttribute("title", "打开单集工作台");
  });

  it("requests the full list immediately on next page and retains the requested page", async () => {
    setWindowViewport(1100, 900);
    const all = makePagedCandidates(14);
    const requestFull = vi.fn();
    const view = render(
      <DiscoveryDesk candidates={all.slice(0, 2)} candidatesLoading
        candidatesIncomplete onRequestFullCandidates={requestFull} />,
    );
    expect(screen.getByText("正在读取总数…")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    expect(requestFull).toHaveBeenCalledOnce();
    expect(window.location.search).toBe("?page=2");
    expect(screen.getByText("正在加载完整的最近更新…")).toBeInTheDocument();

    view.rerender(<DiscoveryDesk candidates={all} />);
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("第 2 页"));
    expect(window.location.search).toBe("?page=2");
  });

  it("restores page two at a tall viewport while initial candidates are incomplete", async () => {
    setWindowViewport(1133, 1354);
    window.history.replaceState({}, "", "/discovery?page=2");
    const all = makePagedCandidates(20);
    const view = render(<DiscoveryDesk candidates={all.slice(0, 5)} candidatesLoading />);
    expect(window.location.search).toBe("?page=2");
    view.rerender(<SWRConfig value={{ provider: () => new Map() }}><DiscoveryDesk candidates={all} candidatesLoading={false} /></SWRConfig>);
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("第 2 页"));
    expect(screen.getByRole("link", { name: "打开单集工作台：分页单集 9" })).toBeInTheDocument();
    expect(window.location.search).toBe("?page=2");
  });

  it("clamps the restored page only after the complete list arrives", async () => {
    window.history.replaceState({}, "", "/discovery?page=3");
    const all = makePagedCandidates(6);
    const view = render(<DiscoveryDesk candidates={all.slice(0, 2)} candidatesLoading />);
    expect(window.location.search).toBe("?page=3");
    view.rerender(<SWRConfig value={{ provider: () => new Map() }}><DiscoveryDesk candidates={all} /></SWRConfig>);
    await waitFor(() => expect(window.location.search).toBe("?page=2"));
    expect(screen.getByRole("status")).toHaveTextContent("第 2 页");
  });

  it("keeps the recent-update page in the workbench return URL", () => {
    const pagedCandidates = makePagedCandidates(6);
    render(<DiscoveryDesk candidates={pagedCandidates} />);

    fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    expect(window.location.search).toBe("?page=2");
    expect(
      screen.getByRole("link", { name: "打开单集工作台：分页单集 5" }),
    ).toHaveAttribute(
      "href",
      "/episodes/104?from=discovery&mark_read=1&return_page=2",
    );
  });

  it("defers pre-read and metadata until the episode card is opened", async () => {
    render(<DiscoveryDesk candidates={candidates} onDecision={vi.fn()} />);

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(apiMocks.episodeGetTags).not.toHaveBeenCalled();
    expect(apiMocks.episodeGetNotes).not.toHaveBeenCalled();

    openPreview(11);
    expect(
      screen.getByRole("button", { name: "编辑标签与备注" }),
    ).toHaveAttribute("aria-expanded", "false");
    await screen.findByText("第一条可核对内容");
    expect(
      screen.getByRole("region", { name: "Show Notes" }),
    ).toHaveTextContent("第一条可核对内容");
  });

  it("loads full Show Notes only after a lightweight candidate is opened", async () => {
    let resolveDetails:
      | ((candidate: DiscoveryCandidate) => void)
      | undefined;
    const loadDetails = vi.fn(
      () =>
        new Promise<DiscoveryCandidate>((resolve) => {
          resolveDetails = resolve;
        }),
    );
    const summaryCandidate: DiscoveryCandidate = {
      ...candidates[0],
      excerpt: "列表保留的轻量摘要",
      show_notes: "",
      pre_reads: [],
      metadata_only: true,
    };

    render(
      <DiscoveryDesk
        candidates={[summaryCandidate]}
        onLoadCandidateDetails={loadDetails}
      />,
    );

    expect(screen.getByTestId("candidate-excerpt-11")).toHaveTextContent(
      "列表保留的轻量摘要",
    );
    openPreview(11);

    expect(loadDetails).toHaveBeenCalledWith(11);
    expect(
      screen.getByRole("region", { name: "Show Notes" }),
    ).toHaveTextContent("正在加载 Show Notes");

    resolveDetails?.({ ...candidates[0], metadata_only: false });
    expect(await screen.findByText("第一条可核对内容")).toBeInTheDocument();
  });

  it("keeps the list usable and retries when one detail request fails", async () => {
    const loadDetails = vi
      .fn()
      .mockRejectedValueOnce(new Error("detail unavailable"))
      .mockResolvedValueOnce({ ...candidates[0], metadata_only: false });
    const summaryCandidate: DiscoveryCandidate = {
      ...candidates[0],
      excerpt: "失败时仍保留的列表摘要",
      show_notes: "",
      pre_reads: [],
      metadata_only: true,
    };

    render(
      <DiscoveryDesk
        candidates={[summaryCandidate]}
        onLoadCandidateDetails={loadDetails}
      />,
    );
    openPreview(11);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Show Notes 暂时无法加载",
    );
    expect(screen.getByText("失败时仍保留的列表摘要")).toBeInTheDocument();

    fireEvent.click(
      screen.getByRole("button", { name: "重新加载 Show Notes" }),
    );
    expect(await screen.findByText("第一条可核对内容")).toBeInTheDocument();
    expect(loadDetails).toHaveBeenCalledTimes(2);
  });

  it("uses the same episode-number display contract in the compact list", () => {
    const numbered = candidates[0];
    const unnumbered = {
      ...candidates[1],
      episode_no: "",
      duration: 4200,
    };

    render(<DiscoveryDesk candidates={[numbered, unnumbered]} />);

    expect(screen.getByText("#11 · 52 分钟")).toBeInTheDocument();
    openPreview(12);
    expect(screen.getAllByText("70 分钟")).toHaveLength(2);
    expect(
      Array.from(document.querySelectorAll(".discovery-candidate-details"))
        .map((element) => element.textContent)
        .join(" "),
    ).not.toContain("单集");
  });

  it("keeps progress outside the balanced three-action toolbar", () => {
    render(<DiscoveryDesk candidates={candidates} />);

    expect(document.querySelector(".discovery-preview-identity")).toBeNull();
    openPreview(11);
    const headingTools = document.querySelector<HTMLElement>(
      ".discovery-preview-heading-tools",
    );
    const currentCount = document.querySelector<HTMLElement>(
      ".discovery-current-count",
    );
    const toolbar = document.querySelector<HTMLElement>(
      ".discovery-quick-actions",
    );
    const editToggle = screen.getByRole("button", {
      name: "编辑标签与备注",
    });

    expect(headingTools).toBeTruthy();
    expect(currentCount).toHaveTextContent("01 / 02");
    expect(toolbar).toBeTruthy();
    expect(toolbar).not.toContainElement(currentCount);
    expect(headingTools?.children[0]).toBe(currentCount);
    expect(headingTools?.children[1]).toBe(toolbar);
    expect(headingTools?.children[2]).toBe(editToggle);
    expect(headingTools?.children[3]).toBe(
      document.querySelector(".discovery-preview-close"),
    );
    expect(toolbar?.children).toHaveLength(3);
    expect(toolbar).toContainElement(
      screen.getByRole("link", { name: "原节目网页" }),
    );
    expect(toolbar).toContainElement(
      screen.getByRole("button", { name: "不感兴趣" }),
    );
    expect(toolbar).toContainElement(
      within(toolbar!).getByRole("button", { name: "收集到 Inbox" }),
    );
  });

  it("uses icon-only decision controls with accessible hover labels", () => {
    render(<DiscoveryDesk candidates={candidates} onDecision={vi.fn()} />);

    openPreview(11);
    const toolbar = document.querySelector<HTMLElement>(
      ".discovery-quick-actions",
    );
    expect(toolbar).toBeTruthy();
    const discard = within(toolbar!).getByRole("button", {
      name: "不感兴趣",
    });
    const shortlist = within(toolbar!).getByRole("button", {
      name: "收集到 Inbox",
    });

    expect(discard).toHaveAttribute("title", "不感兴趣");
    expect(shortlist).toHaveAttribute("title", "收集到 Inbox");
    expect(discard).toHaveTextContent("");
    expect(shortlist).toHaveTextContent("");
    expect(discard.querySelector("svg")).toBeInTheDocument();
    expect(shortlist.querySelector("svg")).toBeInTheDocument();
  });

  it("expresses the shared original-link tri-state contract for rejected links", () => {
    render(
      <DiscoveryDesk
        candidates={candidates.map((candidate) =>
          candidate.episode_id === 12
            ? { ...candidate, original_url: "javascript:alert(1)" }
            : candidate,
        )}
      />,
    );

    openPreview(12);
    expect(
      screen.getByRole("button", { name: "原节目链接不可安全打开" }),
    ).toBeDisabled();
    expect(screen.getByText("原节目链接不可安全打开")).toHaveAttribute(
      "data-original-access",
      "rejected",
    );
    expect(
      screen.queryByRole("link", { name: "原节目网页" }),
    ).not.toBeInTheDocument();
  });

  it("keeps the list in place while switching the selected candidate", () => {
    render(<DiscoveryDesk candidates={candidates} />);

    const list = screen.getByTestId("discovery-candidate-list");
    openPreview(11);
    fireEvent.click(screen.getByRole("button", { name: "下一项" }));
    expect(
      screen.getByRole("dialog", { name: "缺少 Show Notes 的边界项" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "原节目链接暂缺" }),
    ).toBeDisabled();
    expect(screen.getByText("原节目链接暂缺")).toHaveAttribute(
      "data-original-access",
      "missing",
    );
    expect(screen.getByTestId("discovery-candidate-list")).toBe(list);
  });

  it("explains the homepage time without exposing a later fetch", () => {
    render(
      <DiscoveryDesk
        candidates={[
          { ...candidates[0], time_basis: "imported" },
          { ...candidates[1], time_basis: "content_changed" },
        ]}
      />,
    );
    expect(screen.getByTitle("首次入库")).toHaveAttribute(
      "datetime",
      candidates[0].candidate_time,
    );
    expect(screen.getByTitle("标题、简介或正文有更新")).toHaveAttribute(
      "datetime",
      candidates[1].candidate_time,
    );
  });

  it("shows only verifiable recent-update metadata without recommendation scores", async () => {
    render(<DiscoveryDesk candidates={candidates} />);

    expect(
      screen.getByRole("heading", { name: "Discovery" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "打开单集工作台：模型能力如何转向真实应用" }),
    ).toBeInTheDocument();
    const expectedCandidateDate = new Intl.DateTimeFormat("zh-CN", {
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
    }).format(new Date(candidates[0].candidate_time));
    expect(screen.getByText(expectedCandidateDate)).toHaveAttribute(
      "title",
      "沿用先前记录的时间",
    );
    expect(
      screen.getAllByText("这是一段基于 Show Notes 的摘要。"),
    ).toHaveLength(1);
    expect(screen.queryByText("第一条可核对内容")).not.toBeInTheDocument();
    expect(
      screen.getAllByText(
        (_, element) => element?.textContent?.includes("52 分钟") ?? false,
      ).length,
    ).toBeGreaterThan(0);
    expect(screen.queryByText("推荐分数")).not.toBeInTheDocument();
    expect(screen.queryByText("编辑精选")).not.toBeInTheDocument();
    expect(screen.queryByText("兴趣推荐")).not.toBeInTheDocument();
  });

  it("round-trips Inbox state between the recent list and preview", async () => {
    const onDecision = vi
      .fn()
      .mockResolvedValueOnce({
        state: "shortlisted",
        decision_updated_at: "2026-07-29T08:10:00Z",
      })
      .mockResolvedValueOnce({
        state: "pending",
        decision_updated_at: "2026-07-29T08:11:00Z",
      })
      .mockRejectedValueOnce(new Error("server failed"));

    render(<DiscoveryDesk candidates={candidates} onDecision={onDecision} />);

    fireEvent.click(screen.getAllByRole("button", { name: "收集到 Inbox" })[0]);
    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "从 Inbox 移除" }),
      ).toBeInTheDocument();
    });
    expect(onDecision).toHaveBeenCalledWith(11, "shortlisted");
    const listToggle = screen.getByRole("button", { name: "从 Inbox 移除" });
    expect(listToggle).toBeEnabled();
    expect(listToggle).toHaveAttribute("aria-pressed", "true");
    expect(
      listToggle.querySelector(".tabler-icon-bookmark-filled"),
    ).toBeInTheDocument();

    openPreview(11);
    const previewToggle = within(screen.getByRole("dialog")).getByRole(
      "button",
      { name: "从 Inbox 移除" },
    );
    fireEvent.click(previewToggle);
    await waitFor(() => {
      expect(
        within(screen.getByRole("dialog")).getByRole("button", {
          name: "收集到 Inbox",
        }),
      ).toBeEnabled();
    });
    expect(onDecision).toHaveBeenCalledWith(11, "pending");

    fireEvent.click(
      document.querySelector<HTMLButtonElement>(".discovery-preview-close")!,
    );
    openPreview(12);
    fireEvent.click(screen.getByRole("button", { name: "不感兴趣" }));
    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent("状态保存失败");
    });
    expect(screen.getByRole("button", { name: "不感兴趣" })).toHaveAttribute(
      "aria-pressed",
      "false",
    );
  });

  it("rolls back a failed Inbox removal with an action-specific error", async () => {
    const onDecision = vi.fn().mockRejectedValue(new Error("server failed"));
    render(
      <DiscoveryDesk
        candidates={[
          {
            ...candidates[0],
            decision_state: "shortlisted",
            queue_state: "inbox",
          },
        ]}
        onDecision={onDecision}
      />,
    );

    const remove = screen.getByRole("button", { name: "从 Inbox 移除" });
    expect(remove).toBeEnabled();
    fireEvent.click(remove);

    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent(
        "移除失败，已恢复服务端原状态，可重试。",
      );
    });
    expect(
      screen.getByRole("button", { name: "从 Inbox 移除" }),
    ).toBeEnabled();
    expect(onDecision).toHaveBeenCalledWith(11, "pending");
  });

  it.each(["focus", "someday", "done"] as const)(
    "keeps %s as a display-only queue state",
    (queue) => {
      const onDecision = vi.fn();
      render(
        <DiscoveryDesk
          candidates={[
            {
              ...candidates[0],
              decision_state: "shortlisted",
              queue_state: queue,
            },
          ]}
          onDecision={onDecision}
        />,
      );

      const state = screen.getByRole("button", {
        name: `已在 ${queueLabelsForTest[queue]}`,
      });
      expect(state).toBeDisabled();
      expect(state).toHaveAttribute("aria-pressed", "false");
      expect(
        state.querySelector(".tabler-icon-bookmark-filled"),
      ).toBeInTheDocument();
      fireEvent.click(state);
      expect(onDecision).not.toHaveBeenCalled();
    },
  );

  it("uses source-backed Show Notes instead of AI pre-read tabs", async () => {
    render(<DiscoveryDesk candidates={candidates} />);

    openPreview(11);
    expect(await screen.findByText("第一条可核对内容")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "摘要" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "与我相关" }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "原节目网页" })).toHaveAttribute(
      "href",
      "https://example.com/episodes/11",
    );
  });

  it("offers both Xiaoyuzhou links as soon as the preview opens", () => {
    const openUrl =
      "https://www.xiaoyuzhoufm.com/episode/6a8cf80a1352af56ff3b7e2d?utm_source=rss";
    render(<DiscoveryDesk candidates={[
      { ...candidates[0], original_url: openUrl },
      candidates[1],
    ]} />);

    openPreview(11);
    const web = screen.getByRole("link", { name: "在小宇宙打开" });
    expect(web).toHaveAttribute("href", openUrl);
    expect(screen.getByRole("link", { name: "在小宇宙 App 中打开" })).toHaveAttribute(
      "href",
      "cosmos://page.cos/episode/6a8cf80a1352af56ff3b7e2d",
    );
    expect(screen.queryByRole("region", { name: "原节目页恢复" })).not.toBeInTheDocument();
  });

  it("keeps source actions and Show Notes available when the metadata editor opens", () => {
    const xyzCandidates: DiscoveryCandidate[] = [
      {
        ...candidates[0],
        original_url:
          "https://www.xiaoyuzhoufm.com/episode/6a8cf80a1352af56ff3b7e2d?utm_source=rss",
      },
      candidates[1],
    ];
    render(<DiscoveryDesk candidates={xyzCandidates} />);

    openPreview(11);
    fireEvent.click(screen.getByRole("button", { name: "编辑标签与备注" }));

    expect(screen.getByRole("link", { name: "在小宇宙打开" })).toBeVisible();
    expect(screen.getByRole("link", { name: "在小宇宙 App 中打开" })).toBeVisible();
    const showNotes = screen.getByRole("region", { name: "Show Notes" });
    const editor = screen.getByRole("complementary", {
      name: "标签与备注编辑",
    });
    for (const tab of screen.getAllByRole("tab")) {
      expect(tab).toHaveAttribute("data-editorial-display-text", "true");
    }
    const primaryPane = showNotes.closest(".discovery-preview-primary");
    const workarea = showNotes.closest(".discovery-preview-workarea");

    expect(primaryPane).not.toBeNull();
    expect(primaryPane).toContainElement(showNotes);
    expect(primaryPane?.parentElement).toBe(workarea);
    expect(editor.parentElement).toBe(workarea);
  });

  it("keeps decisions available when Show Notes are missing", () => {
    const onDecision = vi.fn().mockResolvedValue({
      state: "shortlisted",
      decision_updated_at: "2026-07-29T08:20:00Z",
    });
    render(<DiscoveryDesk candidates={candidates} onDecision={onDecision} />);
    openPreview(12);

    expect(
      screen.getByRole("region", { name: "Show Notes" }),
    ).toHaveTextContent("暂无 Show Notes");
    expect(
      within(screen.getByRole("dialog")).getByRole("button", {
        name: "收集到 Inbox",
      }),
    ).toBeEnabled();
  });

  it("opens and closes metadata editing while preserving the reading surface", async () => {
    render(<DiscoveryDesk candidates={candidates} />);

    openPreview(11);
    fireEvent.click(screen.getByRole("button", { name: "编辑标签与备注" }));
    expect(
      screen.getAllByRole("button", { name: "收起编辑" })[0],
    ).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByLabelText("标签与备注编辑")).toBeInTheDocument();
    expect(apiMocks.episodeGetTags).toHaveBeenCalledWith(11);
    expect(apiMocks.episodeGetNotes).toHaveBeenCalledWith(11);
    expect(await screen.findByText("单集旧备注")).toBeInTheDocument();

    fireEvent.click(screen.getAllByRole("button", { name: "收起编辑" })[0]);
    expect(screen.queryByLabelText("标签与备注编辑")).not.toBeInTheDocument();
    expect(await screen.findByText("第一条可核对内容")).toBeInTheDocument();
  });

  it("keeps editing open across episodes and loads Podcast metadata on demand", async () => {
    render(<DiscoveryDesk candidates={candidates} />);

    openPreview(11);
    fireEvent.click(screen.getByRole("button", { name: "编辑标签与备注" }));
    await screen.findByText("单集旧备注");
    fireEvent.click(screen.getByRole("button", { name: "下一项" }));

    expect(
      screen.getAllByRole("button", { name: "收起编辑" })[0],
    ).toHaveAttribute("aria-expanded", "true");
    await waitFor(() => {
      expect(apiMocks.episodeGetTags).toHaveBeenCalledWith(12);
      expect(apiMocks.episodeGetNotes).toHaveBeenCalledWith(12);
    });

    fireEvent.click(screen.getByRole("tab", { name: "Podcast" }));
    await waitFor(() => {
      expect(apiMocks.podcastGetTags).toHaveBeenCalledWith(2);
      expect(apiMocks.podcastGetNotes).toHaveBeenCalledWith(2);
    });
    expect(await screen.findByText("节目旧备注")).toBeInTheDocument();
  });

  it("reuses existing tag and note editing behavior", async () => {
    render(<DiscoveryDesk candidates={candidates} />);

    openPreview(11);
    fireEvent.click(screen.getByRole("button", { name: "编辑标签与备注" }));
    await screen.findByText("单集旧备注");

    fireEvent.click(screen.getByRole("button", { name: "删除标签 AI" }));
    await waitFor(() => {
      expect(apiMocks.episodeRemoveTag).toHaveBeenCalledWith(11, 1);
    });

    const tagInput = screen.getByPlaceholderText(
      "点击输入框从列表选择，或输入新标签名按回车添加",
    );
    fireEvent.focus(tagInput);
    fireEvent.click(await screen.findByRole("button", { name: "产品" }));
    await waitFor(() => {
      expect(apiMocks.episodeAddTag).toHaveBeenCalledWith(11, 2);
    });

    fireEvent.click(screen.getByRole("button", { name: "编辑" }));
    fireEvent.change(screen.getByPlaceholderText("添加备注..."), {
      target: { value: "单集新备注" },
    });
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => {
      expect(apiMocks.episodeUpdateNotes).toHaveBeenCalledWith(
        11,
        "单集新备注",
      );
    });
  });

  it("keeps the list cover fallback without duplicating it in Actions", () => {
    render(<DiscoveryDesk candidates={[candidates[0]]} />);

    for (const cover of screen.getAllByRole("img", { name: "声东击西封面" })) {
      fireEvent.error(cover);
    }

    expect(screen.getAllByText("暂无封面")).toHaveLength(1);
    expect(document.querySelector(".discovery-preview-cover")).toBeNull();
    expect(
      screen.queryByRole("img", { name: "声东击西封面" }),
    ).not.toBeInTheDocument();
  });

  it("moves through one mobile candidate at a time with explicit progress", () => {
    render(<DiscoveryDesk candidates={candidates} />);

    openPreview(11);
    expect(screen.getByText("1 / 2")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "上一项" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "下一项" }));

    expect(
      screen.getByRole("region", { name: "Show Notes" }),
    ).toHaveTextContent("暂无 Show Notes");
    expect(screen.getByText("2 / 2")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "下一项" })).toBeDisabled();
  });

  it("restores the current candidate after refresh and keeps the source-link state", () => {
    window.history.replaceState({}, "", "/discovery?episode=12");
    const { unmount } = render(<DiscoveryDesk candidates={candidates} />);

    expect(
      screen.getByRole("dialog", { name: "缺少 Show Notes 的边界项" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "原节目链接暂缺" }),
    ).toBeDisabled();
    expect(screen.queryByText("节目原文")).not.toBeInTheDocument();
    expect(
      within(screen.getByRole("dialog")).getByRole("button", {
        name: "收集到 Inbox",
      }),
    ).toHaveAttribute("aria-pressed", "false");

    unmount();
    render(<DiscoveryDesk candidates={candidates} />);
    expect(
      screen.getByRole("dialog", { name: "缺少 Show Notes 的边界项" }),
    ).toBeInTheDocument();
  });

  it("renders the URL-selected preview in the server-provided initial view", () => {
    const markup = renderToString(<DiscoveryDesk candidates={candidates} initialHref="/discovery?filter=unread&episode=12" />);
    expect(markup).toContain('role="dialog"');
    expect(markup).toContain("缺少 Show Notes 的边界项");
  });

  it("keeps server markup independent of browser history before restoring a preview", () => {
    window.history.replaceState({}, "", "/discovery?episode=12");

    const markup = renderToString(<DiscoveryDesk candidates={candidates} />);

    expect(markup).not.toContain('role="dialog"');
    expect(markup).not.toContain("discovery-preview-overlay");
  });

  it("ignores edge swipes but supports a center swipe shortcut", () => {
    render(<DiscoveryDesk candidates={candidates} />);
    openPreview(11);
    const preview = screen.getByTestId("discovery-mobile-card");
    vi.spyOn(preview, "getBoundingClientRect").mockReturnValue({
      bottom: 700,
      height: 600,
      left: 0,
      right: 390,
      top: 100,
      width: 390,
      x: 0,
      y: 100,
      toJSON: () => ({}),
    });

    fireEvent.touchStart(preview, { touches: [{ clientX: 20 }] });
    fireEvent.touchEnd(preview, { changedTouches: [{ clientX: 180 }] });
    expect(screen.getByText("1 / 2")).toBeInTheDocument();

    fireEvent.touchStart(preview, { touches: [{ clientX: 300 }] });
    fireEvent.touchEnd(preview, { changedTouches: [{ clientX: 180 }] });
    expect(screen.getByText("2 / 2")).toBeInTheDocument();
  });

  it("shows the episode collections entry above the recent filters", () => {
    window.history.replaceState({}, "", "/discovery");
    render(<DiscoveryDesk candidates={candidates} />);

    const entry = screen.getByRole("link", { name: "Curated Lists" });
    expect(entry).toHaveAttribute("href", "/collections");
    expect(entry).toHaveTextContent("Curated Lists");

    // 入口位于 Discovery 标题组之后、最近更新筛选之前。
    const sidebar = entry.closest("[aria-label='Discovery 导航与筛选']");
    expect(sidebar).not.toBeNull();
    const order = Array.from(sidebar?.children ?? []).map((node) => node.textContent ?? "");
    expect(order.findIndex((text) => text.includes("最近更新 · 14 天"))).toBeLessThan(
      order.findIndex((text) => text.includes("Curated Lists")),
    );
    expect(order.findIndex((text) => text.includes("Curated Lists"))).toBeLessThan(
      order.findIndex((text) => text.includes("全部")),
    );
  });
});
