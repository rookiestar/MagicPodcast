import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const discoverMock = vi.hoisted(() => vi.fn());
const listMock = vi.hoisted(() => vi.fn());
const previewSeedsMock = vi.hoisted(() => vi.fn());
const createMock = vi.hoisted(() => vi.fn());
const pushMock = vi.hoisted(() => vi.fn());

vi.mock("@/lib/api/expert", () => ({
  expertApi: {
    discover: discoverMock,
    list: listMock,
    previewSeeds: previewSeedsMock,
    create: createMock,
    get: vi.fn(),
    update: vi.fn(),
    setStatus: vi.fn(),
    addAppearances: vi.fn(),
    removeAppearance: vi.fn(),
    mergePreview: vi.fn(),
    merge: vi.fn(),
    splitPreview: vi.fn(),
    split: vi.fn(),
    operations: vi.fn(),
    undoPreview: vi.fn(),
    undo: vi.fn(),
    delete: vi.fn(),
    byPerson: vi.fn(),
  },
}));

vi.mock("next/navigation", async () => {
  const actual = await vi.importActual<typeof import("vitest")>("vitest");
  void actual;
  return {
    useRouter: () => ({ push: pushMock, back: vi.fn(), replace: vi.fn() }),
    usePathname: () => "/experts",
    useSearchParams: () => new URLSearchParams(window.location.search),
    useParams: () => ({}),
  };
});

vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ rootClassName, className, children }: any) => (
    <div className={rootClassName}>
      <div className={className}>{children}</div>
    </div>
  ),
}));

import ExpertsPage from "../page";

beforeEach(() => {
  discoverMock.mockReset().mockResolvedValue({ items: [], total: 0, total_known: true, has_more: false });
  listMock.mockReset();
  previewSeedsMock.mockReset();
  createMock.mockReset();
  pushMock.mockReset();
  window.history.replaceState({}, "", "/experts");
});

describe("experts list page (#768)", () => {
  it("renders expert cards with affiliation, aliases and episode count", async () => {
    listMock.mockResolvedValue({
      items: [
        {
          id: 1,
          display_name: "李四",
          affiliation: "甲公司",
          disambiguation_note: "常谈增长",
          aliases: ["老李"],
          status: "active",
          episode_count: 3,
          created_at: "2026-12-20T00:00:00Z",
          updated_at: "2026-12-20T00:00:00Z",
        },
        {
          id: 2,
          display_name: "王五",
          affiliation: "",
          disambiguation_note: "",
          aliases: [],
          status: "paused",
          episode_count: 1,
          created_at: "2026-12-20T00:00:00Z",
          updated_at: "2026-12-20T00:00:00Z",
        },
      ],
      total: 2,
    });
    render(<ExpertsPage />);

    expect(await screen.findByText("2 位专家")).toBeInTheDocument();
    const card = screen.getByRole("link", { name: /李四/ });
    expect(card).toHaveAttribute("href", "/experts/1");
    expect(screen.getByText("甲公司")).toBeInTheDocument();
    expect(screen.getByText("老李")).toBeInTheDocument();
    expect(screen.getAllByText("已暂停").length).toBeGreaterThan(0);
    expect(screen.getByText("3 集")).toBeInTheDocument();
  });

  it("shows an empty state with guidance and does not auto-create profiles", async () => {
    listMock.mockResolvedValue({ items: [], total: 0 });
    render(<ExpertsPage />);

    expect(await screen.findByText("最近出场")).toBeInTheDocument();
    expect(screen.queryByText("还没有专家档案")).not.toBeInTheDocument();
    expect(listMock).toHaveBeenCalledWith({ q: undefined, limit: 200 });
  });

  it("writes search query into the URL so returning restores it", async () => {
    listMock.mockResolvedValue({ items: [], total: 0 });
    render(<ExpertsPage />);

    fireEvent.change(screen.getByRole("searchbox", { name: "查找专家" }), {
      target: { value: "李四" },
    });
    await waitFor(
      () => {
        expect(window.location.search).toContain("q=");
        expect(listMock).toHaveBeenCalledWith({ q: "李四", limit: 200 });
      },
      { timeout: 1500 },
    );
  });

  it("passes the URL query to list on load", async () => {
    window.history.replaceState({}, "", "/experts?q=%E6%9D%8E%E5%9B%9B");
    listMock.mockResolvedValue({ items: [], total: 0 });
    render(<ExpertsPage />);

    expect(listMock).toHaveBeenCalledWith({ q: "李四", limit: 200 });
    const input = screen.getByRole("searchbox", {
      name: "查找专家",
    }) as HTMLInputElement;
    expect(input.value).toBe("李四");
  });

  it("opens the selection page from the only empty state CTA", async () => {
    listMock.mockResolvedValue({ items: [], total: 0 });
    render(<ExpertsPage />);

    await screen.findByText("最近出场");
    fireEvent.click(screen.getByRole("button", { name: "建立专家档案" }));
    expect(pushMock).toHaveBeenCalledWith("/experts/new");
  });
  it("返回列表时逐页取回原结果并恢复键盘焦点", async () => {
    sessionStorage.setItem(
      "expert-list-origin",
      JSON.stringify({ query: "李四", topic: "", id: 240, index: 214 }),
    );
    window.history.replaceState({}, "", "/experts?q=李四");
    function entry(id: number) {
      return {
        id,
        display_name: "李四" + id,
        aliases: [],
        episode_count: 1,
        topics: [],
        status: "active",
        updated_at: "2026-09-02",
      };
    }
    listMock
      .mockResolvedValueOnce({ items: [entry(1)], total: 2 })
      .mockResolvedValueOnce({ items: [entry(240)], total: 2 });
    render(<ExpertsPage />);
    const result = await screen.findByRole("link", { name: /李四240/ });
    await waitFor(() => expect(result).toHaveFocus());
    expect(listMock.mock.calls[1][0]).toMatchObject({ q: "李四", offset: 1 });
    expect(sessionStorage.getItem("expert-list-origin")).toBeNull();
  });
});

it("列表加载失败保留焦点和前两页，按原偏移重试", async () => {
  const page = (id: number) => ({
    items: [
      {
        id,
        display_name: "档案" + id,
        aliases: [],
        topics: [],
        episode_count: 1,
        status: "active",
      },
    ],
    total: 3,
  });
  listMock
    .mockResolvedValueOnce(page(1))
    .mockResolvedValueOnce(page(2))
    .mockRejectedValueOnce(new Error("超时"))
    .mockResolvedValueOnce(page(3));
  render(<ExpertsPage />);
  const more = await screen.findByRole("button", { name: "加载更多专家" });
  more.focus();
  fireEvent.click(more);
  await screen.findByText("档案2");
  fireEvent.click(more);
  const retry = await screen.findByRole("button", {
    name: "加载失败，重试本页",
  });
  expect(retry).toHaveFocus();
  expect(screen.getByText("档案1")).toBeVisible();
  expect(screen.getByText("档案2")).toBeVisible();
  fireEvent.click(retry);
  await screen.findByText("档案3");
  expect(listMock.mock.calls.map(([q]) => q.offset ?? 0)).toEqual([0, 1, 2, 2]);
});

it("返回列表时恢复途中失败，重试只读下一页并把焦点还给原档案", async () => {
  const entry = (id: number) => ({
    id,
    display_name: "档案" + id,
    aliases: [],
    topics: [],
    episode_count: 1,
    status: "active",
  });
  sessionStorage.setItem(
    "expert-list-origin",
    JSON.stringify({ query: "", topic: "", id: 2, index: 1 }),
  );
  listMock
    .mockResolvedValueOnce({ items: [entry(1)], total: 2 })
    .mockRejectedValueOnce(new Error("超时"))
    .mockResolvedValueOnce({ items: [entry(2)], total: 2 });
  render(<ExpertsPage />);
  fireEvent.click(
    await screen.findByRole("button", { name: "加载失败，重试本页" }),
  );
  await waitFor(() =>
    expect(screen.getByRole("link", { name: /档案2/ })).toHaveFocus(),
  );
  expect(listMock.mock.calls.map(([q]) => q.offset ?? 0)).toEqual([0, 1, 1]);
});

describe("近期出场首批四集与按需补齐六集 (#973)", () => {
  const recentEpisode = (id: number, withPeople = true) => ({
    id,
    podcast_id: 100 + id,
    podcast: "节目" + id,
    title: "单集" + id,
    date: "2026-08-0" + id,
    transcript: true,
    people: withPeople
      ? [
          {
            episode_id: id,
            person_id: 500 + id,
            person_name: "嘉宾" + id,
            episode_title: "单集" + id,
            podcast_title: "节目" + id,
            published_at: "2026-08-0" + id,
            role: "guest",
            identity_note: "机构" + id,
            ok: true,
            confirmed_speech: 3,
            pending_speech: 0,
            samples_deferred: true,
          },
        ]
      : [],
  });

  it("已有档案时不请求近期出场，避免抢占目录加载", async () => {
    listMock.mockResolvedValue({
      items: [
        {
          id: 1,
          display_name: "李四",
          affiliation: "甲公司",
          disambiguation_note: "",
          aliases: [],
          status: "active",
          episode_count: 1,
          created_at: "2026-12-20T00:00:00Z",
          updated_at: "2026-12-20T00:00:00Z",
        },
      ],
      total: 1,
    });
    render(<ExpertsPage />);
    expect(await screen.findByText("1 位专家")).toBeInTheDocument();
    expect(discoverMock).not.toHaveBeenCalled();
  });

  it("首批仅请求四集摘要，补齐两集原位去重追加，补齐失败保留首批且只重试缺失部分", async () => {
    listMock.mockResolvedValue({ items: [], total: 0 });
    discoverMock
      .mockResolvedValueOnce({
        items: [1, 2, 3, 4].map((id) => recentEpisode(id)),
        total: -1,
        total_known: false,
        has_more: true,
      })
      .mockRejectedValueOnce(new Error("补齐超时"))
      .mockResolvedValueOnce({
        items: [recentEpisode(3), recentEpisode(4)],
        total: -1,
        total_known: false,
        has_more: true,
      })
      .mockResolvedValueOnce({
        items: [recentEpisode(5), recentEpisode(6)],
        total: -1,
        total_known: false,
        has_more: true,
      });

    render(<ExpertsPage />);
    const firstLink = await screen.findByRole("link", { name: /嘉宾1/ });
    expect(firstLink).toHaveAttribute("href", "/experts/new?episode=1&person=501");
    expect(discoverMock).toHaveBeenCalledWith(
      expect.objectContaining({
        mode: "episode",
        detail: "summary",
        limit: 4,
        offset: 0,
        skip_total: true,
        transcript: "yes",
        confirmed: "yes",
      }),
      expect.anything(),
    );

    fireEvent.click(await screen.findByRole("button", { name: "再看 2 集近期出场" }));
    expect(await screen.findByText(/补齐近期出场失败/)).toBeInTheDocument();
    // 首批 4 集完整保留且可点。
    expect(screen.getByRole("link", { name: /嘉宾1/ })).toBeVisible();
    expect(screen.getByRole("link", { name: /嘉宾4/ })).toBeVisible();

    fireEvent.click(screen.getByRole("button", { name: "重试加载更多" }));
    expect(await screen.findByRole("link", { name: /嘉宾5/ })).toBeVisible();
    expect(screen.getByRole("link", { name: /嘉宾6/ })).toBeVisible();
    // 重复的单集 4 被去重，且超过 6 集时提供查看更多入口。
    expect(screen.getAllByRole("link", { name: /嘉宾4/ })).toHaveLength(1);
    expect(screen.getByRole("link", { name: "查看更多出场" })).toHaveAttribute("href", "/experts/new");
    expect(discoverMock.mock.calls.map(([q]) => [q.offset, q.limit])).toEqual([
      [0, 4],
      [4, 2],
      [4, 2],
      [6, 2],
    ]);
  });

  it("首批请求失败时不冒充空库；无确认人物时放宽条件并标出待核对单集", async () => {
    listMock.mockResolvedValue({ items: [], total: 0 });
    discoverMock
      .mockRejectedValueOnce(new Error("服务超时"))
      .mockResolvedValueOnce({ items: [], total: 0, total_known: true, has_more: false })
      .mockResolvedValueOnce({
        items: [recentEpisode(9, false)],
        total: 1,
        total_known: true,
        has_more: false,
      });

    render(<ExpertsPage />);
    expect(await screen.findByText("服务超时")).toBeInTheDocument();
    expect(screen.queryByText(/还没有逐字稿/)).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    const verifyLink = await screen.findByRole("link", { name: "核对人物与发言" });
    expect(verifyLink).toHaveAttribute("href", "/episodes/9?tab=transcript&panel=people");
  });
});
