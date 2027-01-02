import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ExpertAppearanceView, ExpertDetail } from "@/lib/api/expert";

const getMock = vi.hoisted(() => vi.fn());
const updateMock = vi.hoisted(() => vi.fn());
const setStatusMock = vi.hoisted(() => vi.fn());
const removeAppearanceMock = vi.hoisted(() => vi.fn());
const mergePreviewMock = vi.hoisted(() => vi.fn());
const mergeMock = vi.hoisted(() => vi.fn());
const splitPreviewMock = vi.hoisted(() => vi.fn());
const splitMock = vi.hoisted(() => vi.fn());
const operationsMock = vi.hoisted(() => vi.fn());
const undoPreviewMock = vi.hoisted(() => vi.fn());
const undoMock = vi.hoisted(() => vi.fn());
const deleteMock = vi.hoisted(() => vi.fn());
const listMock = vi.hoisted(() => vi.fn());
const pushMock = vi.hoisted(() => vi.fn());

vi.mock("@/components/experts/ExpertTracking", () => ({ExpertTracking:()=>null}));
vi.mock("@/components/experts/ExpertPublic", () => ({default:()=>null}));
vi.mock("@/components/experts/ExpertChat", () => ({default:({children}: {children: React.ReactNode})=>children, TopicConclusions:()=>null}));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: pushMock, back: vi.fn(), replace: vi.fn() }),
  usePathname: () => "/experts/1",
  useParams: () => ({ id: window.location.pathname.split("/")[2] }),
}));

vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ children }: any) => <div>{children}</div>,
}));

const timelineGetMock = vi.hoisted(() => vi.fn());
const timelineWithdrawMock = vi.hoisted(() => vi.fn());
const timelineRestoreMock = vi.hoisted(() => vi.fn());
const timelineRebuildMock = vi.hoisted(() => vi.fn());

vi.mock("@/lib/api/expert", () => ({
  expertApi: {
    get: getMock,
    update: updateMock,
    setStatus: setStatusMock,
    removeAppearance: removeAppearanceMock,
    mergePreview: mergePreviewMock,
    merge: mergeMock,
    splitPreview: splitPreviewMock,
    split: splitMock,
    operations: operationsMock,
    undoPreview: undoPreviewMock,
    undo: undoMock,
    delete: deleteMock,
    list: listMock,
    previewSeeds: vi.fn(),
    create: vi.fn(),
    addAppearances: vi.fn(),
    byPerson: vi.fn(),
  },
  timelineApi: {
    get: timelineGetMock,
    withdraw: timelineWithdrawMock,
    restore: timelineRestoreMock,
    rebuild: timelineRebuildMock,
    extract: vi.fn(),
  },
  EXPERT_STATEMENT_KINDS: {
    viewpoint: "观点", condition: "条件", negation: "否定", hypothesis: "假设",
    question: "提问", paraphrase: "转述", quote: "引用",
  },
}));

import ExpertDetailPage from "../page";

function appearance(overrides: Partial<ExpertAppearanceView> = {}): ExpertAppearanceView {
  return {
    id: 11,
    expert_id: 1,
    episode_id: 2,
    person_id: 3,
    person_name: "李四",
    role: "guest",
    basis: "user_confirmed",
    status: "active",
    added_via: "single_episode",
    source_version: "artifact-5",
    episode_title: "第十期：增长从哪里来",
    podcast_id: 7,
    podcast_title: "甲播客",
    published_at: "2026-12-01",
    validity: "valid",
    valid: true,
    confirmed_speech: 2,
    pending_speech: 0,
    samples: [
      {
        fragment_order: 12,
        start_ms: 1020000,
        text: "我认为验证需求之前不要急着扩招。",
        source_version: "artifact-5",
      },
    ],
    ...overrides,
  };
}

function detail(overrides: Partial<ExpertDetail> = {}): ExpertDetail {
  return {
    id: 1,
    display_name: "李四",
    affiliation: "甲公司",
    disambiguation_note: "常谈增长话题",
    aliases: ["老李"],
    status: "active",
    appearances: [appearance()],
    stats: { episode_count: 1, valid_count: 1, needs_review_count: 0 },
    created_at: "2026-12-20T00:00:00Z",
    updated_at: "2026-12-20T00:00:00Z",
    ...overrides,
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

beforeEach(() => {
  vi.clearAllMocks();
  getMock.mockResolvedValue(detail());
  timelineGetMock.mockResolvedValue({
    expert_id: 1,
    topics: [],
    career: [],
    extractions: [],
    needs_recompute: 0,
  });
  window.history.replaceState({}, "", "/experts/1");
});

async function renderExpertDetail() {
  const view = render(<ExpertDetailPage />);
  await screen.findByRole("heading", { name: "李四" });
  return view;
}

describe("expert detail page (#768)", () => {
  it("五集已收录与两条待办分开统计", async () => {
    getMock.mockResolvedValue(detail({stats:{episode_count:5,valid_count:5,needs_review_count:0,pending_count:2}}));
    await renderExpertDetail();
    expect(screen.getByText(/关联 5 集 · 可用 5 · 待核对 2/)).toBeInTheDocument();
  });

  it("追踪暂停时也接收人工更正，晚到的旧请求不能恢复旧发言", async () => {
    const paused = detail({ status: "paused" });
    getMock.mockResolvedValue(paused);
    await renderExpertDetail();
    expect(screen.getByRole("link", { name: /跳到原文/ })).toBeInTheDocument();
    let release!: (current: ExpertDetail) => void;
    const pending = new Promise<ExpertDetail>((resolve) => { release = resolve });
    getMock.mockReturnValueOnce(pending).mockResolvedValue(detail({
      status: "paused",
      appearances: [appearance({validity: "attribution_changed",valid:false,validity_reason:"人工已改判",samples:[]})],
      stats: {episode_count:1,valid_count:0,needs_review_count:1},
    }));
    act(()=>{window.dispatchEvent(new Event("focus"))});
    act(()=>{window.dispatchEvent(new CustomEvent("episode-people-changed",{detail:paused.appearances[0].episode_id}))});
    fireEvent.click(await screen.findByRole("button",{name:/待核对 ·/}));
    await screen.findByText("人工已改判");
    await act(async()=>{release(paused);await pending});
    expect(screen.queryByRole("link",{name:/跳到原文/})).toBeNull();
    expect(screen.getByText("人工已改判")).toBeInTheDocument();
  });

  it("renders profile info, stats and appearance with jump links", async () => {
    await renderExpertDetail();
    expect(screen.getByText("甲公司")).toBeInTheDocument();
    expect(screen.getByText("老李")).toBeInTheDocument();
    expect(screen.getByText(/关联 1 集 · 可用 1 · 待核对 0/)).toBeInTheDocument();
    expect(screen.getByText(/第十期：增长从哪里来/)).toBeInTheDocument();
    expect(screen.getByText("可用")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "跳到原文 17:00" }),
    ).toHaveAttribute(
      "href",
      "/episodes/2?tab=transcript&artifact=transcript&source=artifact-5&fragment=12",
    );
    expect(screen.getByText(/验证需求之前不要急着扩招/)).toBeInTheDocument();
  });

  it("marks invalid appearances as needing review without samples", async () => {
    getMock.mockResolvedValue(
      detail({
        appearances: [
          appearance({
            validity: "attribution_changed",
            valid: false,
            validity_reason: "人物确认已失效，需重新核对",
            samples: [],
          }),
        ],
        stats: { episode_count: 1, valid_count: 0, needs_review_count: 1 },
      }),
    );
    await renderExpertDetail();
    fireEvent.click(await screen.findByRole("button",{name:/待核对 ·/}));

    expect(screen.getByText("待核对")).toBeInTheDocument();
    expect(screen.getByText("人物确认已失效，需重新核对")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /跳到原文/ })).not.toBeInTheDocument();
  });

  it("removes an appearance with a reason and refreshes the detail", async () => {
    removeAppearanceMock.mockResolvedValue(detail({ appearances: [] }));
    const { baseElement } = await renderExpertDetail();

    // 出场行的「移出」按钮打开对话框。
    const rowButton = baseElement.querySelector(".expert-appearance-actions button") as HTMLButtonElement;
    fireEvent.click(rowButton);
    expect(await screen.findByRole("dialog")).toHaveTextContent(/从本档案移出/);
    expect(screen.getByText(/人物确认与发言归属不受影响/)).toBeInTheDocument();

    fireEvent.change(screen.getByPlaceholderText("例如：认错人了"), {
      target: { value: "认错人了" },
    });
    // 对话框底部的确认按钮。
    const dialog = screen.getByRole("dialog");
    const confirm = Array.from(dialog.querySelectorAll("button")).find(
      (button) => button.textContent === "移出",
    ) as HTMLButtonElement;
    fireEvent.click(confirm);
    await waitFor(() => {
      expect(removeAppearanceMock).toHaveBeenCalledWith(1, 11, "认错人了");
    });
  });

  it("previews undo and executes it", async () => {
    undoPreviewMock.mockResolvedValue({
      operation: {
        id: 5,
        kind: "remove_appearance",
        summary: "移出一个出场（认错人了）",
        created_at: "2026-12-20T00:00:00Z",
        undone_at: null,
        undoable: true,
      },
      effect: "撤销移出：恢复该出场关联",
      appearance_ids: [11],
    });
    undoMock.mockResolvedValue(detail());
    await renderExpertDetail();

    fireEvent.click(screen.getByText("更多操作"));
    fireEvent.click(screen.getByRole("button", { name: "撤销变更" }));
    await waitFor(() => {
      expect(screen.getByText(/将撤销：移出一个出场/)).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: "确认撤销" }));
    await waitFor(() => {
      expect(undoMock).toHaveBeenCalledWith(1, 5);
    });
  });

  it("ignores an older undo preview after closing and reopening", async () => {
    const stale = Promise.withResolvers<unknown>();
    undoPreviewMock.mockReturnValueOnce(stale.promise).mockResolvedValueOnce({
      operation: { id: 12, summary: "拆分" },
      blocked: true,
      effect: "档案已有新增资料",
    });
    await renderExpertDetail();
    fireEvent.click(screen.getByText("更多操作"));
    const open = screen.getByRole("button", { name: "撤销变更" });
    fireEvent.click(open);
    fireEvent.click(screen.getByRole("button", { name: "取消" }));
    fireEvent.click(open);
    await screen.findByText("档案已有新增资料");
    await act(async () => {
      stale.resolve({ operation: { id: 13, summary: "修改姓名" } });
    });
    expect(screen.getByText("档案已有新增资料")).toBeVisible();
    expect(screen.getByRole("button", { name: "确认撤销" })).toBeDisabled();
    expect(undoMock).not.toHaveBeenCalled();
  });

  it("leaves the loading dialog on preview failure and only sends a newly reviewed operation", async () => {
    undoPreviewMock.mockRejectedValueOnce(new Error("预览读取失败")).mockResolvedValueOnce({
      operation: { id: 13, summary: "修改姓名" },
    });
    undoMock.mockRejectedValueOnce(new Error("资料已变化，请重新预览"));
    await renderExpertDetail();
    fireEvent.click(screen.getByText("更多操作"));
    const open = screen.getByRole("button", { name: "撤销变更" });
    fireEvent.click(open);
    await screen.findByText("预览读取失败");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    fireEvent.click(open);
    await screen.findByText("将撤销：修改姓名");
    fireEvent.click(screen.getByRole("button", { name: "确认撤销" }));
    await screen.findByText("资料已变化，请重新预览");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(undoMock).toHaveBeenCalledExactlyOnceWith(1, 13);
  });

  it("explains delete scope and deletes the profile", async () => {
    deleteMock.mockResolvedValue(undefined);
    await renderExpertDetail();

    fireEvent.click(screen.getByText("更多操作"));
    fireEvent.click(screen.getByRole("button", { name: "删除档案" }));
    expect(await screen.findByText(/原节目、单集、人物确认与发言归属全部保留/)).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole("button", { name: "删除档案" }).at(-1)!);
    await waitFor(() => {
      expect(deleteMock).toHaveBeenCalledWith(1);
      expect(pushMock).toHaveBeenCalledWith("/experts");
    });
  });

  it("pauses tracking via the status toggle", async () => {
    setStatusMock.mockResolvedValue(detail({ status: "paused" }));
    await renderExpertDetail();

    fireEvent.click(screen.getByText("更多操作"));
    fireEvent.click(screen.getByRole("button", { name: "暂停追踪" }));
    await waitFor(() => {
      expect(setStatusMock).toHaveBeenCalledWith(1, "paused");
    });
  });

  it("distinguishes a partially verified extraction from failures and full success", async () => {
    const row = {
      expert_id: 1, person_id: 3, person_name: "策划人", podcast_title: "录音室",
      source_version: "v5", stale: false, attempts: 1, statement_count: 1, status: "completed",
    };
    timelineGetMock.mockResolvedValue({
      expert_id: 1, topics: [], career: [], needs_recompute: 0,
      extractions: [
        { ...row, episode_id: 2, episode_title: "来信", last_error: "有 1 条归纳无法确认是本人立场。" },
        { ...row, episode_id: 3, episode_title: "计划" },
        { ...row, episode_id: 5, episode_title: "上次录音", status: "failed", statement_count: 0, last_error: "未找到引文。" },
      ],
    });
    await renderExpertDetail();
    expect(await screen.findByText("部分整理")).toBeInTheDocument();
    expect(screen.getByText("有 1 条归纳无法确认是本人立场。")).toHaveAttribute("role", "status");
    expect(screen.getByText("已整理")).toBeInTheDocument();
    expect(screen.getByText("失败")).toBeInTheDocument();
    expect(screen.getByText("未找到引文。")).toHaveAttribute("role", "alert");
  });

  it("renders topic timeline with kind badges, quotes and withdraw (#769)", async () => {
    timelineGetMock.mockResolvedValue({
      expert_id: 1,
      topics: [
        {
          topic: "扩张节奏",
          statements: [
            {
              id: 31,
              expert_id: 1,
              episode_id: 2,
              person_id: 3,
              source_version: "artifact-5",
              topic: "扩张节奏",
              kind: "viewpoint",
              statement: "验证需求之前不要急着扩招，先小步验证。",
              conditions: "早期公司",
              quote: "验证需求之前不要急着扩招。",
              fragment_orders: [4],
              start_ms: 40000,
              published_at: "2025-08-02T00:00:00Z",
              status: "active",
              extraction_version: "expert-statements-v1",
              valid: true,
              relation_label: "",
            },
            {
              id: 32,
              expert_id: 1,
              episode_id: 3,
              person_id: 8,
              source_version: "artifact-6",
              topic: "扩张节奏",
              kind: "condition",
              statement: "现金流紧张时更要小步验证。",
              conditions: "",
              quote: "现金流紧张时验证需求之前不要急着扩招。",
              fragment_orders: [2],
              start_ms: 20000,
              published_at: "2025-09-16T00:00:00Z",
              status: "active",
              extraction_version: "expert-statements-v1",
              valid: true,
              relation_label: "条件差异",
            },
          ],
        },
      ],
      career: [
        {
          id: 9,
          title: "连续创业者",
          org: "42章经",
          period_start: "2023-01-01T00:00:00Z",
          period_end: "",
          precision: "year",
          source_note: "本集自述",
          episode_id: 2,
          status: "active",
        },
      ],
      extractions: [
        {
          expert_id: 1,
          episode_id: 2,
          person_id: 3,
          person_name: "李四",
          episode_title: "单集",
          podcast_title: "节目",
          source_version: "artifact-5",
          status: "completed",
          attempts: 1,
          stale: true,
          statement_count: 1,
        },
      ],
      needs_recompute: 1,
    });
    timelineWithdrawMock.mockResolvedValue({ topics: [], career: [], extractions: [], needs_recompute: 0 });
    await renderExpertDetail();

    expect(screen.getByText("观点与时间线")).toBeInTheDocument();
    expect(await screen.findByText("扩张节奏")).toBeInTheDocument();
    expect(screen.getByText("观点")).toBeInTheDocument();
    expect(screen.getByText("条件")).toBeInTheDocument();
    expect(screen.getByText("条件差异")).toBeInTheDocument();
    expect(screen.getByText(/验证需求之前不要急着扩招，先小步验证/, {selector:"p"})).toBeInTheDocument();
    fireEvent.click(screen.getByText("按时间对照观点与履历"));
    expect(screen.getByRole("link",{name:/验证需求之前不要急着扩招，先小步验证/})).toHaveAttribute("href","#statement-31");
    expect(screen.getByText(/适用条件：早期公司/)).toBeInTheDocument();
    expect(screen.getByText(/连续创业者/, {selector:".expert-career-title"})).toBeInTheDocument();
    expect(screen.getByText("需重算")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /重建受影响内容/ })).toBeInTheDocument();

    // 撤销一条观点。
    vi.stubGlobal("prompt", vi.fn(() => "不认同"));
    fireEvent.click(screen.getAllByRole("button", { name: "撤销" })[0]);
    await waitFor(() => {
      expect(timelineWithdrawMock).toHaveBeenCalledWith(1, 31, "不认同");
    });
  });

  it("shows merge preview before merging another profile", async () => {
    listMock.mockResolvedValue({
      items: [
        {
          id: 2,
          display_name: "李四（同名）",
          affiliation: "乙大学",
          disambiguation_note: "",
          aliases: [],
          status: "active",
          episode_count: 2,
          created_at: "2026-12-20T00:00:00Z",
          updated_at: "2026-12-20T00:00:00Z",
        },
      ],
      total: 1,
    });
    mergePreviewMock.mockResolvedValue({
      target: { id: 1, display_name: "李四" },
      source: { id: 2, display_name: "李四（同名）", affiliation: "乙大学" },
      move: [],
      duplicated: [],
      aliases: ["老李", "李四（同名）"],
      name_conflict: true,
      source_ops: 3,
    });
    mergeMock.mockResolvedValue(detail());
    await renderExpertDetail();

    fireEvent.click(screen.getByText("更多操作"));
    fireEvent.click(screen.getByRole("button", { name: "合并其他档案" }));
    await screen.findByRole("option", { name: /李四（同名）/ });
    fireEvent.change(screen.getByLabelText(/来源档案/), { target: { value: "2" } });
    fireEvent.click(screen.getByRole("button", { name: "预览变更" }));
    await waitFor(() => {
      expect(mergePreviewMock).toHaveBeenCalledWith(1, 2);
    });
    await waitFor(() => {
      expect(screen.getByText(/来源展示名将并入别名/)).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: "确认合并" }));
    await waitFor(() => {
      expect(mergeMock).toHaveBeenCalledWith(1, 2);
    });
  });
});

it("首次加载可重试，回前台与更正后读取失败保留阅读状态并暂停引用",async()=>{
 getMock.mockRejectedValueOnce(new Error("暂时离线"));
 render(<ExpertDetailPage/>);
 fireEvent.click(await screen.findByRole("button",{name:"重试"}));
 const name=await screen.findByRole("heading",{name:"李四"});
 const controls=screen.getByText("更多操作").closest("details")!;
 controls.open=true;
 for(const event of [new Event("focus"),new CustomEvent("episode-people-changed",{detail:detail().appearances[0].episode_id})]){
   timelineGetMock.mockRejectedValueOnce(new Error("读取超时"));
   fireEvent(window,event);
   await screen.findByText(/已暂停引用和追问/);
   expect(name).toBeVisible();
   expect(controls.open).toBe(true);
   expect(screen.getByTestId("expert-timeline").closest("[inert]")).toBeTruthy();
   fireEvent.click(screen.getByRole("button",{name:"重试"}));
   await waitFor(()=>expect(screen.queryByText(/已暂停引用和追问/)).toBeNull());
 }
});

it("切换档案后丢弃上个档案晚到的刷新",async()=>{
 const view = await renderExpertDetail();
 const pending=Promise.withResolvers<ExpertDetail>();
 getMock.mockReturnValueOnce(pending.promise).mockResolvedValueOnce(detail({id:2,display_name:"王五"}));
 fireEvent(window,new Event("focus"));
 window.history.replaceState({}, "", "/experts/2");
 view.rerender(<ExpertDetailPage/>);
 expect(screen.queryByRole("heading",{name:"李四"})).toBeNull();
 await screen.findByRole("heading",{name:"王五"});
 await act(async()=>{ pending.resolve(detail()); await pending.promise; });
 expect(screen.getByRole("heading",{name:"王五"})).toBeVisible();
});
