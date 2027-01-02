import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import Selection from "../new/page";

const { discover, previewSeeds, create, checkSeed, push, params, lookup } =
  vi.hoisted(() => ({
    discover: vi.fn(),
    lookup: vi.fn(),
    previewSeeds: vi.fn(),
    create: vi.fn(),
    checkSeed: vi.fn(),
    push: vi.fn(),
    params: new URLSearchParams(),
  }));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push }),
  usePathname: () => "/experts/new",
  useSearchParams: () => params,
}));
vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));
vi.mock("@/lib/api/tag", () => ({
  tagApi: { list: async () => [{ id: 7, name: "访谈" }] },
}));
vi.mock("@/lib/api/expert", () => ({
  expertApi: {
    discover,
    previewSeeds,
    create,
    checkSeed,
    get: async (id: number) => ({ id, display_name: "林夏" }),
    list: lookup,
  },
}));

function speaker(episode: number) {
  return {
    episode_id: episode,
    person_id: episode,
    person_name: "李四",
    episode_title: "访谈" + episode,
    podcast_title: "实验室",
    ok: true,
    revision: "revision" + episode,
    confirmed_speech: 1,
    samples: [
      {
        text: "我是李四，来自青木实验室。",
        start_ms: 3000,
        fragment_order: 2,
        source_version: "artifact-" + episode,
      },
    ],
  };
}
const first = { ...speaker(2), aliases: ["小李"] };
const other = speaker(3);
const results = [first, other].map((person) => ({
  id: person.episode_id,
  podcast: person.podcast_title,
  title: person.episode_title,
  date: "2026-01-01",
  transcript: true,
  people: [person],
}));

const summaries = results.map((item) => ({
  ...item,
  people: item.people.map((person) => ({
    ...person,
    revision: undefined,
    samples: undefined,
    samples_deferred: true,
  })),
}));

beforeEach(() => {
  sessionStorage.clear();
  vi.clearAllMocks();
  lookup.mockReset().mockResolvedValue({ items: [], total: 0 });
  discover.mockResolvedValue({ items: results, total: 2 });
  previewSeeds.mockResolvedValue({ previews: [first, other] });
  create.mockResolvedValue({ id: 56 });
  checkSeed.mockResolvedValue({
    status: "conflict",
    reason: "同名不同人",
    revision: other.revision,
    samples: [],
  });
});

async function openReview() {
  render(<Selection />);
  const people = await screen.findAllByRole("button", { name: "选定本人" });
  fireEvent.click(people[0]);
  fireEvent.click(
    (await screen.findAllByRole("button", { name: "加入核对" }))[0],
  );
  fireEvent.click(screen.getByRole("button", { name: "核对已选 2 集" }));
  const dialog = within(await screen.findByRole("dialog"));
  await dialog.findByRole("checkbox", { name: /已核对/ });
  return dialog;
}

describe("专家库跨集核对", () => {
  it("合并标签并可限制来源，跨页保留已选且清除筛选不清空出场", async () => {
    render(<Selection />);
    fireEvent.click(screen.getByRole("button", { name: "找节目" }));
    const tag = await screen.findByRole("button", { name: "访谈" });
    fireEvent.click(tag);
    await waitFor(() =>
      expect(discover.mock.lastCall?.[0]).toMatchObject({
        query: "",
        tags: [7],
        podcast_tags: [],
        episode_tags: [],
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "筛选" }));
    const source = screen.getByLabelText("标签来源");
    fireEvent.change(source, { target: { value: "episode_tags" } });
    await waitFor(() =>
      expect(discover.mock.lastCall?.[0]).toMatchObject({
        tags: [],
        episode_tags: [7],
        podcast_tags: [],
      }),
    );
    fireEvent.change(source, { target: { value: "podcast_tags" } });
    await waitFor(() =>
      expect(discover.mock.lastCall?.[0]).toMatchObject({
        tags: [],
        episode_tags: [],
        podcast_tags: [7],
      }),
    );
    fireEvent.click((await screen.findAllByText("选择本集"))[0]);
    fireEvent.click(screen.getByRole("button", { name: "清除筛选" }));
    expect(
      await screen.findByText(/查看所选 1 集的发言人/),
    ).toBeInTheDocument();
    expect(checkSeed).not.toHaveBeenCalled();
  });

  it("不按同名合并，人工逐项确认后仅提交对应的预览版本", async () => {
    const dialog = await openReview();
    const button = dialog.getByRole("button", { name: "用 2 集建立档案" });
    expect(button).toBeDisabled();
    fireEvent.click(dialog.getByRole("checkbox", { name: /已核对/ }));
    expect(button).toBeEnabled();
    fireEvent.click(button);
    fireEvent.click(screen.getByRole("button", { name: "保存档案" }));
    await waitFor(() => expect(push).toHaveBeenCalledWith("/experts/56"));
    expect(create).toHaveBeenCalledTimes(1);
    expect(create.mock.calls[0][0].appearances).toEqual(
      [first, other].map((row) => ({
        episode_id: row.episode_id,
        person_id: row.person_id,
        reviewed: row.revision,
        pending: false,
      })),
    );
    expect(checkSeed).not.toHaveBeenCalled();
  });

  it("核验冲突后禁止一键收录，只把存疑项留到档案待核对", async () => {
    const dialog = await openReview();
    fireEvent.click(dialog.getByRole("button", { name: "核验身份与发言" }));
    await dialog.findByText("同名不同人");
    expect(dialog.queryByRole("checkbox", { name: /已核对/ })).toBeNull();
    expect(checkSeed).toHaveBeenCalledTimes(1);
    fireEvent.click(dialog.getByRole("button", { name: "留到档案待核对" }));
    fireEvent.click(dialog.getByRole("button", { name: "用 1 集建立档案" }));
    fireEvent.click(screen.getByRole("button", { name: "保存档案" }));
    await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    expect(
      create.mock.calls[0][0].appearances.map(
        (s: { pending: boolean }) => s.pending,
      ),
    ).toEqual([false, true]);
  });

  it("预览失败可重试，不丢失发言人或提前写入档案", async () => {
    previewSeeds
      .mockRejectedValueOnce(new Error("读取失败"))
      .mockResolvedValueOnce({ previews: [first] });
    render(<Selection />);
    const people = await screen.findAllByRole("button", { name: "选定本人" });
    fireEvent.click(people[0]);
    fireEvent.click(screen.getByRole("button", { name: "核对已选 1 集" }));
    const dialog = within(await screen.findByRole("dialog"));
    await dialog.findByRole("alert");
    expect(create).not.toHaveBeenCalled();
    fireEvent.click(dialog.getByRole("button", { name: "重新核对" }));
    await waitFor(() =>
      expect(
        dialog.getByRole("button", { name: "用 1 集建立档案" }),
      ).toBeEnabled(),
    );
    expect(previewSeeds).toHaveBeenCalledTimes(2);
    expect(create).not.toHaveBeenCalled();
  });
});

it("重新打开只恢复同版待办，不能沿用原先的本人确认", async () => {
  discover.mockResolvedValue({ items: summaries, total: 2 });
  const dialog = await openReview();
  fireEvent.click(dialog.getByRole("button", { name: "留到档案待核对" }));
  fireEvent.click(dialog.getByRole("button", { name: "返回选择" }));
  fireEvent.click(screen.getByRole("button", { name: "核对已选 2 集" }));
  const again = within(await screen.findByRole("dialog"));
  expect(
    await again.findByRole("button", { name: "恢复核对" }),
  ).toBeInTheDocument();
  fireEvent.click(again.getByRole("button", { name: "恢复核对" }));
  fireEvent.click(again.getByRole("checkbox", { name: /已核对/ }));
  expect(again.getByRole("button", { name: "用 2 集建立档案" })).toBeEnabled();
  fireEvent.click(again.getByRole("button", { name: "返回选择" }));
  previewSeeds.mockResolvedValueOnce({
    previews: [first, { ...other, revision: "revision4" }],
  });
  fireEvent.click(screen.getByRole("button", { name: "核对已选 2 集" }));
  const changed = within(await screen.findByRole("dialog"));
  expect(
    await changed.findByRole("checkbox", { name: /已核对/ }),
  ).not.toBeChecked();
  expect(
    changed.getByRole("button", { name: "用 2 集建立档案" }),
  ).toBeDisabled();
  expect(create).not.toHaveBeenCalled();
});

it("同名的相关线索只标出该段实际发言人，简介与逐字稿分别可回看", async () => {
  discover.mockResolvedValue({
    total: 1,
    items: [
      {
        ...results[0],
        people: [{ ...first, person_name: "王五" }],
        notes: "简介提到李四。",
        hit: "李四提出过这个观点。",
        position: 8000,
        source: "artifact-2",
        fragment: 12,
        speaker: first.person_id,
      },
    ],
  });
  render(<Selection />);
  fireEvent.click(screen.getByRole("button", { name: "相关线索" }));
  fireEvent.change(screen.getByRole("searchbox"), {
    target: { value: "李四" },
  });
  expect(
    await screen.findByRole("link", { name: /简介.*李四/ }),
  ).toHaveAttribute("href", "/episodes/2");
  expect(screen.getByRole("link", { name: /逐字稿.*李四/ })).toHaveAttribute(
    "href",
    expect.stringContaining("fragment=12"),
  );
  expect(screen.getByText(/已确认属于「王五」/)).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "核对已选 1 集" })).toBeNull();
  expect(checkSeed).not.toHaveBeenCalled();
});

it("节目汇总先展示全部发言人，选择参照后保留同名的单独记录与别名，隐藏无关人", async () => {
  const unrelated = { ...speaker(7), person_name: "陆明" };
  const alias = {
    ...other,
    person_name: "小李",
    aliases: [first.person_name],
    role: "host",
  };
  discover.mockResolvedValue({
    items: [
      { ...results[0], people: [first, unrelated] },
      { ...results[1], people: [alias] },
    ],
    total: 2,
  });
  render(<Selection />);
  fireEvent.click(screen.getByRole("button", { name: "找节目" }));
  const boxes = await screen.findAllByRole("checkbox", { name: "选择本集" });
  boxes.forEach((box) => fireEvent.click(box));
  fireEvent.click(
    await screen.findByRole("button", { name: /查看所选 2 集的发言人/ }),
  );
  const choices = await screen.findAllByRole("button", { name: "选择" });
  expect(choices).toHaveLength(3);
  fireEvent.click(choices[0]);
  expect(screen.queryByRole("heading", { name: /陆明/ })).toBeNull();
  expect(screen.getByRole("heading", { name: /小李/ })).toBeInTheDocument();
  expect(screen.getByText("主持人")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "核对已选 1 集" })).toBeEnabled();
  expect(checkSeed).not.toHaveBeenCalled();
});

it("仅带入人工确认的别名与身份说明，保留英文别名中的空格", async () => {
  previewSeeds.mockResolvedValueOnce({
    previews: [
      {
        ...first,
        identity_confirmed: true,
        identity_note: "以青木实验室署名",
        aliases: ["Lee Si", "阿四"],
      },
      other,
    ],
  });
  const dlg = await openReview();
  expect(dlg.getByDisplayValue("以青木实验室署名")).toBeInTheDocument();
  expect(dlg.getByDisplayValue("Lee Si、阿四")).toBeInTheDocument();
  fireEvent.click(dlg.getByRole("checkbox", { name: /已核对/ }));
  fireEvent.click(dlg.getByRole("button", { name: "用 2 集建立档案" }));
  fireEvent.click(screen.getByRole("button", { name: "保存档案" }));
  await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
  expect(create.mock.calls[0][0].aliases).toEqual(["Lee Si", "阿四"]);
});

it("人工确认的同一编号可一起确认，另一位同名者仍需单独核对", async () => {
  const guest = { ...speaker(4), person_id: first.person_id };
  const second = { ...speaker(5), person_id: first.person_id };
  const rows = [first, guest, second, other];
  discover.mockResolvedValue({
    items: rows.map((person) => ({
      ...results[0],
      id: person.episode_id,
      people: [person],
    })),
    total: 4,
  });
  previewSeeds.mockResolvedValue({ previews: rows });
  checkSeed.mockImplementation(
    async (_: unknown, row: { episode_id: number }) => ({
      status: "confirmed",
      revision: "revision" + row.episode_id,
      samples: first.samples,
      reason: "人与实际发言都已确认",
    }),
  );
  render(<Selection />);
  fireEvent.click(
    (await screen.findAllByRole("button", { name: "选定本人" }))[0],
  );
  for (let i = 0; i < 3; i++)
    fireEvent.click(
      (await screen.findAllByRole("button", { name: "加入核对" }))[0],
    );
  fireEvent.click(screen.getByRole("button", { name: "核对已选 4 集" }));
  const modal = within(await screen.findByRole("dialog"));
  await modal.findAllByRole("checkbox", { name: /已核对/ });
  for (let i = 0; i < 3; i++) {
    fireEvent.click(
      modal.getAllByRole("button", { name: "核验身份与发言" })[0],
    );
    await waitFor(() =>
      expect(modal.getAllByText("人与实际发言都已确认")).toHaveLength(i + 1),
    );
  }
  fireEvent.click(
    modal.getByRole("button", { name: "确认同一人物记录的 2 集" }),
  );
  expect(modal.getAllByRole("checkbox", { checked: true })).toHaveLength(2);
  expect(modal.getByRole("button", { name: "用 4 集建立档案" })).toBeDisabled();
  expect(create).not.toHaveBeenCalled();
});

it("已收录的出场单独计数，只把新增集送去追加核对", async () => {
  const held = { ...first, holder: { id: 55, display_name: "林夏" } };
  discover.mockResolvedValue({
    items: [{ ...results[0], people: [held] }, results[1]],
    total: 2,
  });
  previewSeeds.mockResolvedValue({ previews: [other] });
  render(<Selection />);
  fireEvent.click(
    (await screen.findAllByRole("button", { name: "选定本人" }))[0],
  );
  expect(screen.getByRole("link", { name: /查看「林夏」/ })).toHaveAttribute(
    "href",
    "/experts/55",
  );
  expect(screen.queryByRole("button", { name: /核对新增 0 集/ })).toBeNull();
  fireEvent.click(
    (await screen.findAllByRole("button", { name: "加入核对" }))[0],
  );
  expect(
    await screen.findByText(/已收录 1 集 · 可新增 1 集/),
  ).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "核对新增 1 集" }));
  await waitFor(() =>
    expect(previewSeeds).toHaveBeenCalledWith([
      { episode_id: other.episode_id, person_id: other.person_id },
    ]),
  );
});

it("可以追加到后续页的同名档案；改搜索词时清空旧目标并要求重新确认", async () => {
  lookup
    .mockResolvedValueOnce({
      items: [{ id: 2, display_name: "小林", affiliation: "麦田" }],
      total: 2,
    })
    .mockResolvedValueOnce({
      items: [{ id: 4, display_name: "小林", affiliation: "白帆" }],
      total: 2,
    });
  const dialog = await openReview();
  fireEvent.click(await dialog.findByRole("radio", { name: /关联到已有档案/ }));
  fireEvent.click(dialog.getByRole("button", { name: "加载更多档案" }));
  const next = await dialog.findByRole("option", { name: /白帆/ });
  expect(next).toHaveValue("4");
  expect(lookup.mock.calls[1][0]).toMatchObject({ picker: 1, offset: 1 });
  fireEvent.change(dialog.getByRole("combobox", { name: "目标档案" }), {
    target: { value: "4" },
  });
  const checkboxes = await dialog.findAllByRole("checkbox", { name: /已核对/ });
  expect(checkboxes).toHaveLength(2);
  checkboxes.forEach((box) => fireEvent.click(box));
  expect(dialog.getByRole("button", { name: "补充 2 集" })).toBeEnabled();
  const search = dialog.getByRole("searchbox", { name: "搜索已有档案" });
  fireEvent.compositionStart(search);
  fireEvent.compositionEnd(search);
  expect(dialog.getByRole("combobox", { name: "目标档案" })).toHaveValue("4");
  expect(dialog.getByRole("button", { name: "补充 2 集" })).toBeEnabled();
  fireEvent.change(search, {
    target: { value: "小林" },
  });
  expect(dialog.getByRole("combobox", { name: "目标档案" })).toHaveValue("");
  expect(
    await dialog.findByRole("button", { name: "补充 2 集" }),
  ).toBeDisabled();
  expect(dialog.queryAllByRole("checkbox", { checked: true })).toHaveLength(0);
  expect(create).not.toHaveBeenCalled();
});

it("核对时移除候选，返回选择后清单和待办同步更新", async () => {
  const dialog = await openReview();
  fireEvent.click(dialog.getByText("留到档案待核对"));
  fireEvent.click(dialog.getByLabelText("移除访谈3的李四"));
  fireEvent.click(dialog.getByRole("button", { name: "返回选择" }));
  expect(await screen.findByRole("button", { name: "核对已选 1 集" })).toBeEnabled();
  expect(screen.queryByText("核对已选 2 集")).toBeNull();
});

it("移除参照后保留暂留候选，仍须明确选择本人", async () => {
  const dialog = await openReview();
  fireEvent.change(dialog.getByLabelText("展示名"), {
    target: { value: "旧资料" },
  });
  fireEvent.click(dialog.getByText("留到档案待核对"));
  fireEvent.click(dialog.getByLabelText("移除访谈2的李四"));
  fireEvent.click(screen.getByText("移除并重选"));
  expect(screen.getByText("核对已选 1 集")).toBeDisabled();
  expect(screen.getByRole("alert")).toHaveTextContent("重新指定本人");
  previewSeeds.mockResolvedValue({
    previews: [{ ...other, person_name: "王五" }],
  });
  fireEvent.click(screen.getByText("指定本人 · 访谈3"));
  fireEvent.click(screen.getByText("核对已选 1 集"));
  await waitFor(() =>
    expect(screen.getByLabelText("展示名")).toHaveValue("王五"),
  );
  expect(screen.queryByDisplayValue("旧资料")).toBeNull();
  expect(create).not.toHaveBeenCalled();
});

it("翻页失败时保留上一页及选择，重试只请求目标页", async () => {
  let episodeCalls = 0;
  const episodeOffsets: number[] = [];
  discover.mockReset().mockImplementation(async (q: { mode: string; offset: number }) => {
    if (q.mode !== "episode") return { items: [], total: 0, total_known: true, has_more: false };
    episodeOffsets.push(q.offset);
    episodeCalls++;
    if (episodeCalls === 1) return { items: [results[0]], total: 13, total_known: true, has_more: true };
    if (episodeCalls === 2) throw new Error("请求超时");
    return { items: [results[1]], total: 13, total_known: true, has_more: false };
  });
  render(<Selection />);
  fireEvent.click(screen.getByRole("button", { name: "找节目" }));
  fireEvent.click(await screen.findByRole("checkbox", { name: "选择本集" }));
  const next = screen.getByRole("button", { name: "下一页" });
  next.focus();
  fireEvent.click(next);
  fireEvent.click(next);
  const error = await screen.findByText(/仍显示第 1 页，第 2 页加载失败/);
  const pager = screen.getByRole("navigation", { name: "翻页" });
  expect(pager).toContainElement(error);
  expect(pager).toContainElement(screen.getByRole("button", { name: "重试" }));
  expect(next).toHaveFocus();
  expect(screen.getByRole("checkbox", { name: "选择本集" })).toBeChecked();
  const retryBtn = screen.getByRole("button", { name: "重试" });
  fireEvent.click(retryBtn);
  fireEvent.click(retryBtn);
  await screen.findByText("2 / 2");
  expect(screen.getByRole("checkbox", { name: "选择本集" })).not.toBeChecked();
  expect(screen.getByText(/查看所选 1 集/)).toBeVisible();
  expect(episodeOffsets).toEqual([0, 12, 12]);
});
it("从单集返回刷新失败时阻止提交，重试后标明删除和换版", async () => {
  render(<Selection />);
  fireEvent.click(screen.getByRole("button", { name: "找节目" }));
  const boxes = await screen.findAllByRole("checkbox", { name: "选择本集" });
  boxes.forEach((box) => fireEvent.click(box));
  fireEvent.click(screen.getByRole("button", { name: /查看所选/ }));
  const people = await screen.findAllByRole("button", { name: "选择" });
  fireEvent.click(people[0]);
  fireEvent.click(people[1]);
  discover.mockRejectedValueOnce(new Error("超时"));
  fireEvent(window, new Event("pageshow"));
  await screen.findByText(/刷新失败，旧记录/);
  expect(screen.getByRole("button", { name: "核对已选 2 集" })).toBeDisabled();
  discover.mockResolvedValueOnce({
    items: [{ ...results[1], people: [{ ...speaker(3), revision: "new" }] }],
    total: 1,
  });
  fireEvent.click(screen.getByRole("button", { name: "重试刷新" }));
  await screen.findByText(/已不可用，请从已选/);
  expect(screen.getByText(/发言人或来源已变化/)).toBeVisible();
  expect(screen.getByRole("button", { name: "核对已选 2 集" })).toBeDisabled();
  expect(previewSeeds).not.toHaveBeenCalled();
});

it("重开草稿时逐批刷新，保留成功批次并忽略晚到响应", async () => {
  const programs = Array.from({ length: 13 }, (_, i) => ({
    ...results[0],
    id: i + 1,
    title: "访谈" + (i + 1),
    people: [speaker(i + 1)],
  }));
  sessionStorage.setItem(
    "expert-selection:" + params.toString(),
    JSON.stringify({
      selected: [speaker(1)],
      programs,
      grouped: true,
      query: {
        mode: "episode",
        query: "",
        podcast_tags: [],
        episode_tags: [],
        offset: 0,
      },
    }),
  );
  discover
    .mockResolvedValueOnce({ items: programs.slice(0, 12), total: 12 })
    .mockRejectedValueOnce(new Error("超时"));
  render(<Selection />);
  await screen.findByText(/1 集刷新失败/);
  expect(screen.getByRole("button", { name: "核对已选 1 集" })).toBeEnabled();
  const late = Promise.withResolvers<unknown>();
  discover.mockReturnValueOnce(late.promise);
  fireEvent.click(screen.getByRole("button", { name: "重试刷新" }));
  await screen.findByText(/正在刷新所选/);
  discover
    .mockResolvedValueOnce({ items: programs.slice(0, 12), total: 12 })
    .mockResolvedValueOnce({ items: programs.slice(12), total: 1 });
  fireEvent(window, new Event("pageshow"));
  await screen.findByText(/13 集可用/);
  await act(async () => {
    late.resolve({ items: [], total: 0 });
    await late.promise;
  });
  expect(screen.getByText(/13 集可用/)).toBeVisible();
  expect(screen.getByRole("button", { name: "核对已选 1 集" })).toBeEnabled();
});

describe("专家库性能与交互时序验收 (#971/#972/#975)", () => {
  it("非打字操作立即发起查询不等待 250ms；中文组词期间不请求且确认后仅触发一次", async () => {
    vi.useFakeTimers();
    try {
      discover.mockResolvedValue({ items: results, total: -1, total_known: false, has_more: false });
      render(<Selection />);
      // 首次进入立即发起，不等待 250ms 定时器。
      expect(discover).toHaveBeenCalledTimes(1);
      expect(discover.mock.calls[0][0]).toMatchObject({
        mode: "person",
        detail: "summary",
        skip_total: true,
      });

      // 模式切换立即触发。
      fireEvent.click(screen.getByRole("button", { name: "找节目" }));
      expect(discover).toHaveBeenCalledTimes(2);
      expect(discover.mock.calls[1][0]).toMatchObject({ mode: "episode", detail: "summary", skip_total: true });

      // 中文输入法组词期间不发起搜索。
      const input = screen.getByRole("searchbox", { name: "查找出场" });
      fireEvent.change(input, { target: { value: "a" } });
      fireEvent.compositionStart(input);
      fireEvent.change(input, { target: { value: "li" } });
      fireEvent.change(input, { target: { value: "lisi" } });
      await act(async () => {
        vi.advanceTimersByTime(500);
      });
      expect(discover).toHaveBeenCalledTimes(2);

      // 确认候选词后立即查最终词，紧跟的同值 onChange 不重复触发。
      fireEvent.compositionEnd(input, { target: { value: "李四" } });
      fireEvent.change(input, { target: { value: "李四" } });
      expect(discover).toHaveBeenCalledTimes(3);
      expect(discover.mock.calls[2][0]).toMatchObject({ query: "李四" });
      await act(async () => {
        vi.advanceTimersByTime(500);
      });
      expect(discover).toHaveBeenCalledTimes(3);
    } finally {
      vi.useRealTimers();
    }
  });

  it("快速切换与乱序响应保留旧内容但禁用过期操作，取消不报失败，最终仅显示最新结果", async () => {
    const slowOld = Promise.withResolvers<{ items: typeof results; total: number; total_known: boolean; has_more: boolean }>();
    const fastNew = Promise.withResolvers<{ items: typeof results; total: number; total_known: boolean; has_more: boolean }>();
    discover
      .mockReset()
      .mockResolvedValueOnce({ items: [results[0]], total: 1, total_known: true, has_more: false })
      .mockReturnValueOnce(slowOld.promise)
      .mockReturnValueOnce(fastNew.promise);

    render(<Selection />);
    expect(await screen.findByRole("link", { name: "访谈2" })).toBeInTheDocument();

    // 切到找节目（慢请求挂起）：保留旧结果并标注旧条件，同时禁止操作旧结果。
    fireEvent.click(screen.getByRole("button", { name: "找节目" }));
    expect(screen.getByText(/正在按新条件查找/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "访谈2" })).toBeVisible();
    expect(screen.getByRole("checkbox", { name: "选择本集" })).toBeDisabled();

    // 快速再点标签触发更新条件，新响应先返回，旧响应后到达不能覆盖。
    const tags = await screen.findAllByRole("button", { name: "访谈" });
    fireEvent.click(tags[0]);
    await act(async () => {
      fastNew.resolve({ items: [results[1]], total: 1, total_known: true, has_more: false });
      await fastNew.promise;
    });
    expect(await screen.findByRole("link", { name: "访谈3" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "访谈2" })).toBeNull();

    await act(async () => {
      slowOld.resolve({ items: [results[0]], total: 1, total_known: true, has_more: false });
      await slowOld.promise;
    });
    expect(screen.getByRole("link", { name: "访谈3" })).toBeVisible();
    expect(screen.queryByRole("link", { name: "访谈2" })).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("摘要延迟加载原话时不误报无发言；按需点开展示原话、失败仅影响该项可重试、失效行禁止选择", async () => {
    const summaryPerson = {
      ...first,
      source_version: "artifact-2",
      samples_deferred: true,
      confirmed_speech: 4,
      samples: undefined,
    };
    const summarySecond = {
      ...other,
      source_version: "artifact-3",
      samples_deferred: true,
      confirmed_speech: 2,
      samples: undefined,
    };
    discover.mockReset().mockResolvedValue({
      items: [
        { ...results[0], people: [summaryPerson] },
        { ...results[1], people: [summarySecond] },
      ],
      total: -1,
      total_known: false,
      has_more: true,
    });
    previewSeeds
      .mockReset()
      .mockRejectedValueOnce(new Error("原话读取超时"))
      .mockResolvedValueOnce({
        previews: [
          {
            ...first,
            source_version: "artifact-2",
            samples: [
              {
                speaker: "S2",
                text: "我是李四，来自青木实验室。",
                start_ms: 65000,
                fragment_order: 2,
                source_version: "artifact-2",
              },
            ],
          },
        ],
      })
      .mockResolvedValueOnce({
        previews: [{ ...other, ok: false, reason: "excluded", source_version: "artifact-3", samples: [] }],
      });

    render(<Selection />);
    // 未知总数不显示伪造总数，显示当前页码与翻页入口。
    expect(await screen.findByText("第 1 页 · 还有更多")).toBeInTheDocument();
    expect(screen.getByText("第 1 页")).toBeInTheDocument();
    expect(screen.queryByText(/暂无可靠发言/)).toBeNull();
    expect(screen.getByText(/已确认 4 段发言/)).toBeInTheDocument();
    expect(previewSeeds).not.toHaveBeenCalled();

    // 先点开第一项原话失败：只影响该项，保留筛选和已选内容。
    const summaries = screen.getAllByText("看原话");
    fireEvent.click(summaries[0]);
    expect(await screen.findByText(/原话读取失败：原话读取超时/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "访谈3" })).toBeVisible();

    // 原地重试成功：显示说话人、原文、来源版本和时间回跳链接。
    fireEvent.click(screen.getByRole("button", { name: "重试读取原话" }));
    expect(await screen.findByText(/我是李四，来自青木实验室/)).toBeInTheDocument();
    expect(screen.getByText(/S2/)).toBeInTheDocument();
    expect(screen.getByText("1:05")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /回看逐字稿/ })).toHaveAttribute(
      "href",
      expect.stringContaining("source=artifact-2"),
    );

    // 点开第二项发现已被排除：禁止选择该失效行。
    fireEvent.click(summaries[1]);
    expect(await screen.findByText(/该人物在当前单集已被排除/)).toBeInTheDocument();
    const pickButtons = screen.getAllByRole("button", { name: "选定本人" });
    expect(pickButtons[1]).toBeDisabled();
  });
});

it("比对原话读取失败后停下，用户重试只重读失败项", async () => {
  discover.mockResolvedValue({ items: summaries, total: 2 });
  previewSeeds.mockReset()
    .mockResolvedValueOnce({ previews: [first] })
    .mockRejectedValueOnce(new Error("比对超时"))
    .mockResolvedValueOnce({ previews: [other] });
  render(<Selection />);
  fireEvent.click((await screen.findAllByRole("button", { name: "选定本人" }))[0]);
  fireEvent.click(await screen.findByRole("button", { name: "比对身份" }));
  const modal = within(await screen.findByRole("dialog"));
  const retry = await modal.findByRole("button", { name: "重试读取原话" });
  expect(previewSeeds).toHaveBeenCalledTimes(2);
  fireEvent.click(retry);
  await waitFor(() => expect(modal.queryByRole("alert")).toBeNull());
  expect(previewSeeds).toHaveBeenCalledTimes(3);
  expect(previewSeeds.mock.calls[2][0][0].episode_id).toBe(other.episode_id);
});

it("同一集另一人被排除时，仍能核对原先选中的人", async () => {
  const guest = { ...summaries[1].people[0], episode_id: first.episode_id };
  discover.mockResolvedValue({
    items: [{ ...summaries[0], people: [...summaries[0].people, guest] }], total: 1,
  });
  previewSeeds.mockResolvedValue({ previews: [{ ...guest, ok: false, reason: "excluded" }] });
  render(<Selection />);
  fireEvent.click((await screen.findAllByRole("button", { name: "选定本人" }))[0]);
  await screen.findByRole("button", { name: "加入核对" });
  fireEvent.click(screen.getAllByText("看原话")[1]);
  await waitFor(() => expect(screen.getByRole("button", { name: "加入核对" })).toBeDisabled());
  expect(screen.getByRole("button", { name: "核对已选 1 集" })).toBeEnabled();
});

it("同人出场已被排除后批量选择也不能加回", async () => {
  const guest = { ...summaries[1].people[0], person_id: first.person_id };
  discover.mockResolvedValue({ items: [summaries[0], { ...summaries[1], people: [guest] }], total: 2 });
  previewSeeds.mockResolvedValue({ previews: [{ ...guest, ok: false, reason: "excluded" }] });
  render(<Selection />);
  fireEvent.click((await screen.findAllByRole("button", { name: "选定本人" }))[0]);
  await screen.findByRole("button", { name: /选中本页同一人物/ });
  fireEvent.click(screen.getAllByText("看原话")[1]);
  await waitFor(() => expect(screen.getByRole("button", { name: "加入核对" })).toBeDisabled());
  expect(screen.queryByRole("button", { name: /选中本页同一人物/ })).toBeNull();
});

it("新摘要标记人工排除时，即使逐字稿版本不变也不能用旧原话加入核对", async () => {
  params.set("target", "25");
  try {
    discover.mockResolvedValue({ items: summaries, total: 2 });
    previewSeeds.mockResolvedValue({ previews: [first] });
    render(<Selection />);
    fireEvent.click((await screen.findAllByText("看原话"))[0]);
    await screen.findByText(/我是李四/);
    discover.mockResolvedValue({
      items: [{ ...summaries[0], people: [{ ...summaries[0].people[0], ok: false, reason: "rejected" }] }],
      total: 1,
    });
    fireEvent.click(screen.getByRole("button", { name: "访谈" }));
    await waitFor(() => expect(screen.getAllByRole("button", { name: "加入核对" })).toHaveLength(1));
    expect(screen.getByRole("button", { name: "加入核对" })).toBeDisabled();
    expect(screen.queryByText(/我是李四/)).toBeNull();
  } finally {
    params.delete("target");
  }
});

it("摘要与核对时的逐字稿版本不符时阻止继续", async () => {
  const row = { ...summaries[0].people[0], source_version: "artifact-1" };
  discover.mockResolvedValue({ items: [{ ...summaries[0], people: [row] }], total: 1 });
  previewSeeds.mockResolvedValue({ previews: [{ ...first, source_version: "artifact-2" }] });
  render(<Selection />);
  fireEvent.click(await screen.findByRole("button", { name: "选定本人" }));
  fireEvent.click(screen.getByRole("button", { name: "核对已选 1 集" }));
  expect(await screen.findByText(/出场清单已变化/)).toBeVisible();
  expect(create).not.toHaveBeenCalled();
});

describe("找节目首页的最近可选入口", () => {
  const latest = Array.from({ length: 12 }, (_, i) => ({
    ...results[0], id: i + 100, title: "最新节目" + i, transcript: false, people: [],
  }));
  const home = { items: latest, total: -1, total_known: false, has_more: true };

  it("首页无可选项时只补一条摘要，保留 12 集及顺序，直接查看所选集的人物", async () => {
    discover.mockImplementation(async (query) => {
      if (query.mode !== "episode") return { items: summaries, total: 2 };
      if (query.limit === 1 || query.episodes) return { items: [summaries[0]], total: 1 };
      return home;
    });
    render(<Selection />);
    fireEvent.click(screen.getByRole("button", { name: "找节目" }));
    const shortcut = await screen.findByRole("checkbox", { name: /最近可选.*访谈2/ });
    expect(discover.mock.lastCall?.[0]).toMatchObject({
      mode: "episode", limit: 1, offset: 0, confirmed: "yes", transcript: "yes",
      detail: "summary", skip_total: true,
    });
    const titles = screen.getAllByRole("link", { name: /^最新节目\d+$/ });
    expect(titles.map((node) => node.textContent)).toEqual(latest.map((item) => item.title));
    const boxes = screen.getAllByRole("checkbox", { name: "选择本集" });
    expect(boxes).toHaveLength(12);
    boxes.forEach((box) => expect(box).toBeDisabled());
    fireEvent.click(shortcut);
    fireEvent.click(screen.getByRole("button", { name: "查看所选 1 集的发言人" }));
    await screen.findByRole("heading", { name: /李四 · 1 集/ });
    expect(discover.mock.lastCall?.[0].episodes).toEqual([first.episode_id]);
    expect(previewSeeds).not.toHaveBeenCalled();
  });

  it("快捷入口失败只重试这一项，不展示已排除人物", async () => {
    discover.mockResolvedValueOnce({ items: summaries, total: 2 })
      .mockResolvedValueOnce(home)
      .mockRejectedValueOnce(new Error("补充超时"))
      .mockResolvedValueOnce({
        items: [{...summaries[0], people: [{...first, ok: false, reason: "rejected"}]}],
        total: 1,
      });
    render(<Selection />);
    fireEvent.click(screen.getByRole("button", { name: "找节目" }));
    const failed = await screen.findByRole("alert");
    expect(failed).toHaveTextContent("补充超时");
    expect(screen.getAllByRole("checkbox", { name: "选择本集" })).toHaveLength(12);
    fireEvent.click(within(failed).getByRole("button", { name: "重试" }));
    await waitFor(() => expect(screen.queryByText(/正在找最近可选/)).toBeNull());
    expect(screen.queryByRole("checkbox", { name: /最近可选/ })).toBeNull();
    expect(discover.mock.calls.map(([query]) => query.limit)).toEqual([undefined, undefined, 1, 1]);
  });

  it("切换条件会取消旧快捷请求，正常首屏不补查", async () => {
    const slow = Promise.withResolvers<{ items: typeof summaries; total: number }>();
    discover.mockResolvedValueOnce({ items: summaries, total: 2 })
      .mockResolvedValueOnce(home)
      .mockReturnValueOnce(slow.promise)
      .mockResolvedValueOnce({ ...home, items: summaries });
    render(<Selection />);
    fireEvent.click(screen.getByRole("button", { name: "找节目" }));
    await screen.findByText(/正在找最近可选/);
    const signal = discover.mock.lastCall?.[1].signal;
    fireEvent.click(screen.getByRole("button", { name: "已确认人物" }));
    await screen.findByRole("link", { name: "访谈2" });
    expect(signal.aborted).toBe(true);
    await act(async () => { slow.resolve({ items: summaries, total: 2 }); await slow.promise; });
    expect(screen.queryByRole("checkbox", { name: /最近可选/ })).toBeNull();
    expect(discover).toHaveBeenCalledTimes(4);
  });
});
