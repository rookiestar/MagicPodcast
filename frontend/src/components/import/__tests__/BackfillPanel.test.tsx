import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import BackfillPanel from "../BackfillPanel";
import {
  backfillApi,
  type BackfillPreviewEntry,
  type BackfillStartResult,
} from "@/lib/api/syncBatch";

// #700：历史补录分区行为——六类数量、搜索、跨筛选保留已选、清空、
// 预览禁用/零写入、幂等启动与未启动原因。

vi.mock("@/lib/api/syncBatch", () => ({
  backfillApi: {
    preview: vi.fn(),
    start: vi.fn(),
  },
}));

const previewMock = vi.mocked(backfillApi.preview);
const startMock = vi.mocked(backfillApi.start);

function entry(overrides: Partial<BackfillPreviewEntry> & { id: number; title: string }): BackfillPreviewEntry {
  return {
    claimed: 0,
    actual: 0,
    estimated_new: 0,
    bucket: "missing",
    feed_url_valid: true,
    fetch_error_count: 0,
    ...overrides,
  };
}

// 覆盖六类的样本库：missing 2 / partial 2 / complete 1 / unknown 1 / feed_error 2。
const sampleEntries: BackfillPreviewEntry[] = [
  entry({ id: 1, title: "_ALPHA 声东击西" }),
  entry({ id: 2, title: "_ALPHA 商业就是这样" }),
  entry({ id: 3, title: "_BETA 硅谷 101", fetch_error_count: 3 }),
  entry({ id: 4, title: "_BETA 不合时宜", bucket: "partial", actual: 3, claimed: 10, estimated_new: 7 }),
  entry({ id: 5, title: "_GAMA 随机波动", bucket: "partial", actual: 5, claimed: 5, estimated_new: 0 }),
  entry({ id: 6, title: "_GAMA 故事 FM", bucket: "complete", actual: 12, claimed: 12 }),
  entry({ id: 7, title: "_DELTA 忽左忽右", bucket: "unknown", actual: 4, claimed: 0 }),
  entry({ id: 8, title: "_DELTA 展开开讲", feed_url_valid: false }),
];

beforeEach(() => {
  vi.clearAllMocks();
  previewMock.mockResolvedValue(sampleEntries);
  Object.defineProperty(window, "confirm", { configurable: true, writable: true, value: vi.fn(() => true) });
});

async function renderPanel() {
  render(<BackfillPanel />);
  await screen.findByRole("tab", { name: /全部 8/ });
}

describe("BackfillPanel（历史补录）", () => {
  it("renders all six filter buckets with correct counts", async () => {
    await renderPanel();

    expect(screen.getByRole("tab", { name: /全部 8/ })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /未同步 2/ })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /部分完成 2/ })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /已完整 1/ })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /数量未知 1/ })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /源报错 2/ })).toBeInTheDocument();
  });

  it("searches podcasts by title", async () => {
    const user = userEvent.setup();
    await renderPanel();

    await user.type(screen.getByRole("searchbox", { name: "按节目名搜索" }), "随机波动");

    const list = screen.getByTestId("backfill-list");
    expect(within(list).getByText(/随机波动/)).toBeInTheDocument();
    expect(within(list).queryByText(/声东击西/)).not.toBeInTheDocument();
    expect(within(list).getAllByRole("listitem")).toHaveLength(1);
  });

  it("keeps selection across filter switches and clears everything at once", async () => {
    const user = userEvent.setup();
    await renderPanel();

    // 在「全部」里勾选两档（含未同步与部分完成）。
    await user.click(screen.getByRole("checkbox", { name: "选择 _ALPHA 声东击西" }));
    await user.click(screen.getByRole("checkbox", { name: "选择 _BETA 不合时宜" }));
    expect(screen.getByTestId("backfill-selection-bar")).toHaveTextContent("已选 2 档");

    // 切到「部分完成」：列表只剩本筛选 2 档（未同步的已选项不在列表），
    // 但已选仍跨筛选保留 2 档。
    await user.click(screen.getByRole("tab", { name: /部分完成 2/ }));
    const list = screen.getByTestId("backfill-list");
    expect(within(list).getAllByRole("checkbox")).toHaveLength(2);
    expect(within(list).queryByText(/声东击西/)).not.toBeInTheDocument();
    expect(screen.getByTestId("backfill-selection-bar")).toHaveTextContent("已选 2 档");

    // 清空一次影响全部选择：切回「全部」后两档都未勾选。
    await user.click(screen.getByRole("button", { name: "清空已选" }));
    expect(screen.getByTestId("backfill-selection-bar")).toHaveTextContent("尚未选择节目");
    await user.click(screen.getByRole("tab", { name: /全部 8/ }));
    expect(screen.getByRole("checkbox", { name: "选择 _ALPHA 声东击西" })).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "选择 _BETA 不合时宜" })).not.toBeChecked();
  });

  it("disables preview with zero selection and never writes on filtering", async () => {
    const user = userEvent.setup();
    await renderPanel();

    const previewButton = screen.getByRole("button", { name: /预览补录/ });
    expect(previewButton).toBeDisabled();

    await user.click(screen.getByRole("tab", { name: /未同步 2/ }));
    await user.type(screen.getByRole("searchbox", { name: "按节目名搜索" }), "声东");
    expect(previewMock).toHaveBeenCalledTimes(1); // 筛选与搜索都是本地计算，不重新请求
    expect(startMock).not.toHaveBeenCalled();
  });

  it("lists every selected podcast in the preview and marks unknown totals, cancel keeps selection", async () => {
    const user = userEvent.setup();
    await renderPanel();

    await user.click(screen.getByRole("checkbox", { name: "选择 _BETA 不合时宜" }));
    await user.click(screen.getByRole("checkbox", { name: "选择 _DELTA 忽左忽右" }));

    await user.click(screen.getByRole("button", { name: /预览补录（2 档）/ }));

    const dialog = screen.getByRole("dialog", { name: "补录预览" });
    expect(within(dialog).getByText("_BETA 不合时宜")).toBeInTheDocument();
    expect(within(dialog).getByText("_DELTA 忽左忽右")).toBeInTheDocument();
    expect(within(dialog).getByText("已收录 3 / 源站报告 10")).toBeInTheDocument();
    expect(within(dialog).getByText("已收录 4 / 源站总数未知")).toBeInTheDocument();
    expect(within(dialog).getByText("新增数量待核对")).toBeInTheDocument();

    // 取消（返回）不写库，选择保留。
    await user.click(within(dialog).getByRole("button", { name: "返回" }));
    expect(startMock).not.toHaveBeenCalled();
    expect(screen.queryByRole("dialog", { name: "补录预览" })).not.toBeInTheDocument();
    expect(screen.getByTestId("backfill-selection-bar")).toHaveTextContent("已选 2 档");
  });

  it("starts backfill exactly once for the selected set even when double-clicked", async () => {
    const user = userEvent.setup();
    let resolveStart: (value: BackfillStartResult) => void = () => {};
    startMock.mockImplementation(
      () =>
        new Promise<BackfillStartResult>((resolve) => {
          resolveStart = resolve;
        }),
    );
    await renderPanel();

    await user.click(screen.getByRole("checkbox", { name: "选择 _ALPHA 声东击西" }));
    await user.click(screen.getByRole("button", { name: /预览补录（1 档）/ }));

    const dialog = screen.getByRole("dialog", { name: "补录预览" });
    const confirm = within(dialog).getByRole("button", { name: /确认补录 1 档/ });
    await user.click(confirm);
    await user.click(confirm); // 同步二次点击：请求不得重复发出

    resolveStart({ created: 1, reused: 0, rejected: 0 });
    await screen.findByTestId("backfill-start-result");
    expect(startMock).toHaveBeenCalledTimes(1);
    expect(startMock).toHaveBeenCalledWith([1]);
  });

  it("reports rejected podcasts with reasons split by outcome", async () => {
    const user = userEvent.setup();
    startMock.mockResolvedValue({
      created: 1,
      reused: 1,
      rejected: 2,
      results: [
        { podcast_id: 1, outcome: "created", task_id: 11 },
        { podcast_id: 4, outcome: "reused", task_id: 3 },
        { podcast_id: 9, outcome: "not_found" },
        { podcast_id: 10, outcome: "error" },
      ],
    });
    // 已取消关注的节目不在候选里，但 results 会带出未启动明细；
    // 这里只验证面板如实拆分原因。
    await renderPanel();

    await user.click(screen.getByRole("checkbox", { name: "选择 _ALPHA 声东击西" }));
    await user.click(screen.getByRole("button", { name: /预览补录（1 档）/ }));
    const dialog = screen.getByRole("dialog", { name: "补录预览" });
    await user.click(within(dialog).getByRole("button", { name: /确认补录 1 档/ }));

    const result = await screen.findByTestId("backfill-start-result");
    expect(result).toHaveTextContent("已启动 1 个补录任务");
    expect(result).toHaveTextContent("复用 1 个已有任务");
    expect(result).toHaveTextContent("2 档未启动");
    expect(result).toHaveTextContent("1 档已取消关注");
    expect(result).toHaveTextContent("1 档启动失败");
  });

  it("shows a load error with retry instead of pretending an empty library", async () => {
    previewMock.mockRejectedValue(new Error("查询补录候选失败"));
    render(<BackfillPanel />);

    await screen.findByText("查询补录候选失败");
    expect(screen.queryByRole("tab")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "重试" })).toBeInTheDocument();
  });
});
