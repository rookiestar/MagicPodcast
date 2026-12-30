import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import WorkflowReportWorkbench, {
  HistoryDrawer,
} from "@/components/discovery/WorkflowReportWorkbench";
import type { HomepageReport } from "@/types/discovery";
import { reportStatsSamples } from "@/lib/reportStatsSamples";

const fetchByJobMock = vi.hoisted(() => vi.fn());
const fetchDetailMock = vi.hoisted(() => vi.fn());
const fetchReportsMock = vi.hoisted(() => vi.fn());

vi.mock("@/components/workflows/MarkdownViewer", () => ({
  default: ({ content }: { content: string }) => (
    <div data-testid="markdown-body">{content}</div>
  ),
}));

vi.mock("@/lib/discoveryReports", async () => {
  const actual = await vi.importActual<typeof import("@/lib/discoveryReports")>(
    "@/lib/discoveryReports",
  );
  return {
    ...actual,
    fetchHomepageReports: (...args: unknown[]) => fetchReportsMock(...args),
    fetchHomepageReportByJob: (...args: unknown[]) => fetchByJobMock(...args),
    fetchHomepageReportDetail: (...args: unknown[]) => fetchDetailMock(...args),
  };
});

function makeReport(
  overrides: Partial<HomepageReport> &
    Pick<HomepageReport, "id" | "workflow_name">,
): HomepageReport {
  return {
    job_id: overrides.id,
    workflow_id: overrides.id,
    report_type: "daily",
    title: `${overrides.workflow_name} title`,
    content: `# ${overrides.workflow_name}\n\n正文内容`,
    completed_at: "2026-08-10T08:00:00Z",
    generated_at: "2026-08-10T08:00:00Z",
    episode_count: overrides.episodes?.length ?? 1,
    episodes: overrides.episodes ?? [
      {
        episode_id: overrides.id * 10,
        order: 1,
        podcast_id: 1,
        podcast_title: "节目",
        episode_title: `单集 ${overrides.id}`,
        recommendation: "",
        context: "节目上下文",
        decision_state: "pending",
      },
    ],
    ...overrides,
  };
}

describe("WorkflowReportWorkbench", () => {
  beforeEach(() => {
    window.history.replaceState({}, "", "/discovery");
    fetchDetailMock.mockReset();
    fetchReportsMock.mockReset();
    fetchByJobMock.mockReset();
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("往期目录跟随正文补入和回退，迟到的同版请求不能重置已完成摘要", async () => {
    window.history.replaceState({}, "", "/discovery?report=922&report_history=1");
    const first = makeReport({
      id: 922, workflow_name: "健康周报", content: "原期正文",
      coverage: { total: 3, verified: 2, version: 1, pending: 1, added: 0 },
    });
    const revised = {
      ...first, content: "补入后的正文", episode_count: 2,
      coverage: { total: 3, verified: 3, version: 2, pending: 0, added: 1, summary: "ready" },
    };
    const restored = { ...first, coverage: { ...first.coverage!, version: 3, rolled_back: true } };
    const history = [{ ...first, metadata_only: true, content: "", episodes: [] }];
    fetchDetailMock.mockResolvedValueOnce(revised).mockResolvedValueOnce({
      ...revised, coverage: { ...revised.coverage, summary: "pending" },
    });
    const { rerender } = render(<WorkflowReportWorkbench todayReports={[first]} historyReports={history} />);
    const refresh = () => act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
    const row = () => document.querySelector(".workflow-report-history-item");
    await refresh();
    expect(await screen.findByText("补入后的正文")).toBeTruthy();
    expect(row()).toHaveTextContent(/2 集.*已核实 3.*摘要已更新/);
    await refresh();
    expect(screen.queryByText(/摘要更新中/)).toBeNull();
    rerender(<WorkflowReportWorkbench todayReports={[restored]} historyReports={history} />);
    expect(await screen.findByText("原期正文")).toBeTruthy();
    expect(row()).toHaveTextContent(/1 集.*已恢复前版/);
  });

  it("omits redundant titles in both the opening and full report", async () => {
    const overview = "## 总体概览\n\n开篇正文";
    const content = `# 长报告\n\n## 🤖 AI智能摘要\n\n# 播客内容分析报告\n\n${overview}`;
    const report = makeReport({ id: 110, workflow_name: "长报告", content });
    fetchDetailMock.mockResolvedValue({ ...report, content: `${content}\n\n## 核心内容\n\n其余正文` });
    render(<WorkflowReportWorkbench todayReports={[{ ...report, opening_only: true }]} />);

    const markdown = () => screen.getByTestId("markdown-body").textContent?.trim();
    expect(markdown()).toBe(overview);
    await waitFor(() => expect(markdown()).toBe(`${overview}\n\n## 核心内容\n\n其余正文`));
    expect(fetchDetailMock).toHaveBeenCalledExactlyOnceWith(report.id);
  });

  it("keeps the selected title mounted while a metadata-only report loads its body", async () => {
    const report = makeReport({ id: 112, workflow_name: "往期精选" });
    let resolveReport!: (value: HomepageReport) => void;
    fetchDetailMock.mockReturnValue(new Promise((resolve) => { resolveReport = resolve; }));
    window.history.replaceState({}, "", "/discovery?report=112");
    render(<WorkflowReportWorkbench todayReports={[{
      ...report, content: undefined, episodes: [], metadata_only: true,
    }]} />);

    expect(await screen.findByRole("status")).toHaveTextContent("正在加载往期报告");
    const title = screen.getByRole("heading", { name: "往期精选" });
    expect(screen.queryByTestId("markdown-body")).not.toBeInTheDocument();
    await act(async () => resolveReport(report));
    expect(await screen.findByRole("heading", { name: "往期精选" })).toBe(title);
    expect(screen.getByTestId("markdown-body")).toHaveTextContent("正文内容");
  });

  it("keeps preparing the opening when the full default report arrives first", async () => {
    let openingReady!: () => void;
    let episodeReady!: () => void;
    let newsreaderReady!: () => void;
    let remainderReady!: () => void;
    const openingFont = new Promise<void>((resolve) => { openingReady = resolve; });
    const episodeFont = new Promise<void>((resolve) => { episodeReady = resolve; });
    const newsreader = new Promise<unknown[]>((resolve) => { newsreaderReady = () => resolve([{}]); });
    const remainderFont = new Promise<void>((resolve) => { remainderReady = resolve; });
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json([
      { file: "opening.woff2", range: "U+5F00" }, // 开
      { file: "episode.woff2", range: "U+64AD,U+8F91" }, // 播、辑
      { file: "remainder.woff2", range: "U+5C3E" }, // 尾
    ])));
    vi.stubGlobal("FontFace", class {
      constructor(readonly family: string, readonly src: string) {}
      async load() {
        const font = this.src.includes("opening.woff2") ? openingFont
          : this.src.includes("episode.woff2") ? episodeFont : remainderFont;
        await font;
        return this;
      }
    });
    const load = vi.fn(() => newsreader);
    Object.defineProperty(document, "fonts", {
      configurable: true,
      value: Object.assign(new Set(), { load }),
    });
    try {
      const report = makeReport({ id: 111, workflow_name: "长报告", content: "开头" });
      report.episodes = [{
        ...report.episodes[0],
        podcast_title: "播客",
        episode_title: "Podcast 特辑",
      }];
      fetchDetailMock.mockResolvedValue({ ...report, content: "开头\n\n结尾" });
      render(<WorkflowReportWorkbench todayReports={[{ ...report, opening_only: true }]} />);
      const body = screen.getByTestId("markdown-body");
      const preview = body.closest(".workflow-report-preview");
      await waitFor(() => expect(fetchDetailMock).toHaveBeenCalledExactlyOnceWith(report.id));
      expect(preview).toHaveAttribute("data-font-pending");
      expect(body).toHaveTextContent("开头");
      expect(body).not.toHaveTextContent("结尾");

      await act(async () => openingReady());
      expect(preview).toHaveAttribute("data-font-pending");
      await act(async () => episodeReady());
      expect(preview).toHaveAttribute("data-font-pending");
      expect(load).toHaveBeenCalledWith('650 16px "Report Newsreader"', "长报告\nPodcast 特辑");
      await act(async () => newsreaderReady());
      await waitFor(() => expect(preview).not.toHaveAttribute("data-font-pending"));
      expect(body).not.toHaveTextContent("结尾");
      expect((preview as HTMLElement).style.getPropertyValue("--report-wenkai")).toContain("ReportWenKai-episode");
      expect((preview as HTMLElement).style.getPropertyValue("--report-newsreader")).toBe('"Report Newsreader"');

      await act(async () => remainderReady());
      await waitFor(() => expect(body).toHaveTextContent("结尾"));
    } finally {
      Reflect.deleteProperty(document, "fonts");
    }
  });

  it("loads only the selected report body and fetches the directory when the drawer opens", async () => {
    const first = makeReport({ id: 101, workflow_name: "默认报告" });
    const second = makeReport({ id: 102, workflow_name: "第二份报告" });
    const past = makeReport({ id: 103, workflow_name: "往期报告样本" });
    const summary = (report: HomepageReport) => ({
      ...report,
      content: undefined,
      episodes: [],
      metadata_only: true,
    });
    fetchDetailMock.mockImplementation(async (id) => id === second.id ? second : past);
    fetchReportsMock.mockResolvedValue({ history: [summary(past)] });

    render(<WorkflowReportWorkbench todayReports={[first, summary(second)]} loadHistory />);
    expect(screen.getByRole("heading", { name: "默认报告" })).toBeInTheDocument();
    expect(fetchReportsMock).not.toHaveBeenCalled();
    expect(fetchDetailMock).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "查看更早一份报告" }));
    await screen.findByText("正文内容");
    expect(screen.getByRole("heading", { name: "第二份报告" })).toBeInTheDocument();
    expect(fetchDetailMock).toHaveBeenCalledExactlyOnceWith(second.id);
    expect(fetchReportsMock).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "往期" }));
    fireEvent.click(await screen.findByRole("button", { name: /往期报告样本/ }));
    await screen.findByText("正文内容");
    expect(screen.getByRole("heading", { name: "往期报告样本" })).toBeInTheDocument();
    expect(fetchReportsMock).toHaveBeenCalledExactlyOnceWith(
      "/api/v1/discovery/reports?view=history&history_limit=30",
    );
    expect(fetchDetailMock.mock.calls).toEqual([[second.id], [past.id]]);
    expect(fetchByJobMock).not.toHaveBeenCalled();
  });

  it("loads a job-addressed report outside the metadata window", async () => {
    window.history.replaceState({}, "", "/discovery?report=5003");
    fetchByJobMock.mockResolvedValue(makeReport({ id: 6003, job_id: 5003, workflow_name: "窗口外报告" }));
    render(<WorkflowReportWorkbench todayReports={[]} historyReports={[]} />);
    await screen.findByRole("heading", { name: "窗口外报告", level: 3 });
    expect(fetchByJobMock).toHaveBeenCalledWith(5003);
    expect(window.location.search).toBe("?report=5003");
  });

  it("does not substitute a default report when the requested job is missing", async () => {
    window.history.replaceState({}, "", "/discovery?report=999");
    fetchByJobMock.mockRejectedValue({ response: { status: 404 } });
    render(<WorkflowReportWorkbench todayReports={[makeReport({id:1,workflow_name:"默认报告"})]} />);
    await screen.findByText("报告不存在或尚未发布。");
    expect(screen.queryByRole("heading", { name: "默认报告" })).not.toBeInTheDocument();
    expect(window.location.search).toBe("?report=999");
  });

  it("renders the editorial heading and a single report without switch controls", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[makeReport({ id: 1, workflow_name: "晨间日报" })]}
      />,
    );

    expect(
      screen.getByRole("region", { name: "精选报告" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "精选报告", level: 2 }),
    ).toBeInTheDocument();
    expect(screen.getByText("CURATED REPORTS")).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "晨间日报", level: 3 }),
    ).toBeInTheDocument();
    expect(screen.getAllByText("晨间日报")).toHaveLength(1);
    expect(
      screen.getByText("日报 · 2026/08/10 16:00"),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("listbox", { name: "当天报告" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("group", { name: "按完成时间浏览报告" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("1 / 1")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "查看更新一份报告" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "查看更早一份报告" }),
    ).not.toBeInTheDocument();

    const markdownSections = screen.getAllByTestId("markdown-body");
    expect(markdownSections).toHaveLength(1);
    expect(markdownSections[0]).toHaveTextContent("正文内容");
    expect(markdownSections[0]).not.toHaveTextContent("# 晨间日报");

    const heading = screen.getByRole("heading", { name: "晨间日报", level: 3 });
    const episode = screen.getByRole("article");
    expect(
      heading.compareDocumentPosition(episode) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      episode.compareDocumentPosition(markdownSections[0]) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("defaults the mobile report body to collapsed and lets the user expand it", () => {
    render(
      <WorkflowReportWorkbench
        todayReports={[makeReport({ id: 1, workflow_name: "晨间日报" })]}
      />,
    );

    const workbench = screen.getByRole("region", { name: "精选报告" });
    const toggle = screen.getByRole("button", { name: "展开报告" });
    const previewID = toggle.getAttribute("aria-controls");
    expect(workbench).toHaveAttribute("data-mobile-expanded", "false");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(document.getElementById(previewID!)).toHaveClass(
      "workflow-report-preview",
    );

    fireEvent.click(toggle);

    expect(workbench).toHaveAttribute("data-mobile-expanded", "true");
    expect(
      screen.getByRole("button", { name: "收起报告" }),
    ).toHaveAttribute("aria-expanded", "true");
  });

  it("keeps a zero-episode report complete after removing the leading heading", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({
            id: 10,
            workflow_name: "空报告",
            episode_count: 0,
            episodes: [],
            content: "# 空报告\n\n完整正文",
          }),
        ]}
      />,
    );

    expect(screen.queryByRole("article")).not.toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "空报告", level: 3 }),
    ).toBeInTheDocument();
    expect(screen.getAllByTestId("markdown-body")).toHaveLength(1);
    expect(screen.getByTestId("markdown-body")).toHaveTextContent("完整正文");
    expect(screen.getByTestId("markdown-body")).not.toHaveTextContent("# 空报告");
  });

  it("shows every report from the latest historical day when today is empty", async () => {
    const firstMetadata = makeReport({
      id: 9,
      workflow_name: "科技日报",
      metadata_only: true,
      content: "",
      completed_at: "2026-08-10T08:00:00Z",
    });
    const secondMetadata = makeReport({
      id: 8,
      workflow_name: "投资日报",
      metadata_only: true,
      content: "",
      completed_at: "2026-08-10T07:00:00Z",
    });
    const olderMetadata = makeReport({
      id: 7,
      workflow_name: "更早报告",
      metadata_only: true,
      content: "",
      completed_at: "2026-08-09T08:00:00Z",
    });
    const firstDetail = makeReport({
      id: 9,
      workflow_name: "科技日报",
      content: "# 科技日报\n\n科技正文",
      metadata_only: false,
      completed_at: "2026-08-10T08:00:00Z",
    });
    const secondDetail = makeReport({
      id: 8,
      workflow_name: "投资日报",
      content: "# 投资日报\n\n投资正文",
      metadata_only: false,
      completed_at: "2026-08-10T07:00:00Z",
    });
    fetchDetailMock.mockImplementation((id: number) =>
      Promise.resolve(id === 9 ? firstDetail : secondDetail),
    );

    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[]}
        historyReports={[firstMetadata, secondMetadata, olderMetadata]}
      />,
    );

    expect(
      screen.getByRole("region", { name: "精选报告" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "科技日报", level: 3 }),
    ).toBeInTheDocument();
    expect(
      screen.getByText("日报 · 2026/08/10 16:00"),
    ).toBeInTheDocument();
    expect(screen.queryByText("最新往期")).not.toBeInTheDocument();
    const latestPager = screen.getByRole("group", {
      name: "按完成时间浏览报告",
    });
    expect(within(latestPager).getByRole("status")).toHaveTextContent("1 / 2");
    expect(fetchDetailMock).toHaveBeenCalledWith(9);
    await waitFor(() =>
      expect(screen.getByText("科技正文")).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByRole("button", { name: "查看更早一份报告" }));
    expect(within(latestPager).getByRole("status")).toHaveTextContent("2 / 2");
    expect(
      screen.getByRole("heading", { name: "投资日报", level: 3 }),
    ).toBeInTheDocument();
    expect(
      screen.getByText("日报 · 2026/08/10 15:00"),
    ).toBeInTheDocument();
    expect(fetchDetailMock).toHaveBeenCalledWith(8);
    await waitFor(() =>
      expect(screen.getByText("投资正文")).toBeInTheDocument(),
    );
    expect(screen.queryByText("更早报告")).not.toBeInTheDocument();
  });

  it("switches reports via compact header controls while collapsing episodes", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({
            id: 1,
            workflow_name: "早报",
            completed_at: "2026-08-10T09:00:00Z",
            episodes: [
              {
                episode_id: 11,
                order: 1,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "早报单集",
                context: "A",
                decision_state: "pending",
              },
            ],
          }),
          makeReport({
            id: 2,
            workflow_name: "午报",
            report_type: "weekly",
            completed_at: "2026-08-10T12:00:00Z",
            episodes: [
              {
                episode_id: 21,
                order: 1,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "午报单集",
                context: "B",
                decision_state: "pending",
              },
            ],
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "展开单集详情：早报单集" }));
    expect(screen.getByText("Show Notes")).toBeInTheDocument();

    expect(
      screen.getByRole("heading", { name: "早报", level: 3 }),
    ).toBeInTheDocument();
    const pager = screen.getByRole("group", { name: "按完成时间浏览报告" });
    expect(within(pager).getByRole("status")).toHaveTextContent("1 / 2");
    expect(
      within(pager).getByRole("button", { name: "查看更新一份报告" }),
    ).toBeDisabled();
    expect(
      within(pager).getByRole("button", { name: "查看更早一份报告" }),
    ).toBeEnabled();

    fireEvent.click(screen.getByRole("button", { name: "查看更早一份报告" }));
    expect(screen.getByText("午报单集")).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "午报", level: 3 }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "早报" })).not.toBeInTheDocument();
    expect(
      screen.getByText("周报 · 2026/08/10 20:00"),
    ).toBeInTheDocument();
    expect(within(pager).getByRole("status")).toHaveTextContent("2 / 2");
    expect(
      within(pager).getByRole("button", { name: "查看更早一份报告" }),
    ).toBeDisabled();
    // Collapsed after switch.
    expect(screen.queryByText("B")).not.toBeInTheDocument();
  });

  it("keeps expand and collect as independent controls and shows source-backed Show Notes", async () => {
    const user = userEvent.setup();
    const onDecision = vi.fn(
      async (_episodeID: number, state: "pending" | "shortlisted") => ({
        state,
        decision_updated_at: "2026-08-10T12:00:00Z",
      }),
    );

    render(
      <WorkflowReportWorkbench
        todayReports={[
          makeReport({
            id: 3,
            workflow_name: "双集日报",
            episodes: [
              {
                episode_id: 31,
                order: 1,
                podcast_id: 1,
                podcast_title: "P1",
                episode_title: "第一集",
                context: "Shownotes 一",
                decision_state: "pending",
              },
              {
                episode_id: 32,
                order: 2,
                podcast_id: 1,
                podcast_title: "P2",
                episode_title: "第二集",
                context: "Shownotes 二",
                decision_state: "pending",
              },
            ],
          }),
        ]}
        onDecision={onDecision}
      />,
    );

    const titleLink = screen.getByRole("link", { name: /第一集/ });
    expect(titleLink).toHaveAttribute("href", "/episodes/31?from=discovery");
    expect(titleLink.querySelector("button")).toBeNull();
    expect(screen.queryByRole("link", { name: "打开单集工作台" })).not.toBeInTheDocument();
    const expandFirst = screen.getByRole("button", {
      name: /第一集/,
    });
    fireEvent.click(expandFirst);
    expect(screen.getByText("Show Notes")).toBeInTheDocument();
    expect(screen.getByText("Shownotes 一")).toBeInTheDocument();

    const collect = screen.getAllByLabelText("收集到 Inbox")[0];
    expect(expandFirst.contains(collect)).toBe(false);

    collect.focus();
    await user.keyboard("{Enter}");
    await waitFor(() => {
      expect(onDecision).toHaveBeenCalledWith(31, "shortlisted");
    });
    // Expand state remains open while the same control supports reversal.
    expect(screen.getByText("Shownotes 一")).toBeInTheDocument();
    const remove = screen.getAllByLabelText("从 Inbox 移除")[0];
    expect(remove).toBeEnabled();
    expect(remove).toHaveAttribute("aria-pressed", "true");
    expect(
      remove.querySelector(".tabler-icon-bookmark-filled"),
    ).toBeInTheDocument();

    remove.focus();
    await user.keyboard("{Enter}");
    await waitFor(() => {
      expect(onDecision).toHaveBeenLastCalledWith(31, "pending");
    });
    expect(screen.getAllByLabelText("收集到 Inbox")[0]).toBeEnabled();
    expect(onDecision).toHaveBeenCalledTimes(2);

    fireEvent.click(screen.getByRole("button", { name: /第二集/ }));
    expect(screen.getByText("Shownotes 一")).toBeInTheDocument();
    expect(screen.getByText("Shownotes 二")).toBeInTheDocument();
  });

  it("keeps Focus, Someday, and Done as display-only states", () => {
    const onDecision = vi.fn();
    render(
      <WorkflowReportWorkbench
        todayReports={[
          makeReport({
            id: 4,
            workflow_name: "Focus 日报",
            episodes: [
              {
                episode_id: 41,
                order: 1,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "已投入单集",
                decision_state: "shortlisted",
                queue_state: "focus",
              },
              {
                episode_id: 42,
                order: 2,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "稍后单集",
                decision_state: "shortlisted",
                queue_state: "someday",
              },
              {
                episode_id: 43,
                order: 3,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "完成单集",
                decision_state: "shortlisted",
                queue_state: "done",
              },
            ],
          }),
        ]}
        onDecision={onDecision}
      />,
    );

    for (const label of ["已在 Focus", "已在 Someday", "已在 Done"]) {
      const state = screen.getByRole("button", { name: label });
      expect(state).toBeDisabled();
      expect(state).toHaveAttribute("aria-pressed", "false");
      expect(
        state.querySelector(".tabler-icon-bookmark-filled"),
      ).toBeInTheDocument();
      fireEvent.click(state);
    }
    expect(onDecision).not.toHaveBeenCalled();
  });

  it("exposes a busy state and blocks duplicate Inbox writes", async () => {
    let resolveDecision:
      | ((value: {
          state: "shortlisted";
          decision_updated_at: string;
        }) => void)
      | undefined;
    const onDecision = vi.fn(
      () =>
        new Promise<{
          state: "shortlisted";
          decision_updated_at: string;
        }>((resolve) => {
          resolveDecision = resolve;
        }),
    );
    render(
      <WorkflowReportWorkbench
        todayReports={[
          makeReport({
            id: 5,
            workflow_name: "忙碌态日报",
            episodes: [
              {
                episode_id: 51,
                order: 1,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "写入中的单集",
                decision_state: "pending",
              },
              {
                episode_id: 52,
                order: 2,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "等待中的单集",
                decision_state: "pending",
              },
            ],
          }),
        ]}
        onDecision={onDecision}
      />,
    );

    fireEvent.click(screen.getAllByRole("button", { name: "收集到 Inbox" })[0]);
    const busy = screen.getByRole("button", { name: "从 Inbox 移除" });
    const waiting = screen.getByRole("button", { name: "收集到 Inbox" });
    expect(busy).toBeDisabled();
    expect(busy).toHaveAttribute("aria-busy", "true");
    expect(waiting).toBeDisabled();
    fireEvent.click(busy);
    fireEvent.click(waiting);
    expect(onDecision).toHaveBeenCalledTimes(1);

    resolveDecision?.({
      state: "shortlisted",
      decision_updated_at: "2026-08-10T12:00:00Z",
    });
    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "从 Inbox 移除" }),
      ).toBeEnabled();
    });
    expect(screen.getByRole("button", { name: "收集到 Inbox" })).toBeEnabled();
  });

  it("loads history on demand and restores prior today index on back (#94/#95)", async () => {
    fetchDetailMock.mockResolvedValue(
      makeReport({
        id: 9,
        workflow_name: "上周周报",
        report_type: "weekly",
        completed_at: "2026-08-03T08:00:00Z",
        content: "# 往期全文\n",
        metadata_only: false,
      }),
    );

    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({ id: 1, workflow_name: "今日甲" }),
          makeReport({
            id: 2,
            workflow_name: "今日乙",
            completed_at: "2026-08-10T12:00:00Z",
          }),
        ]}
        historyReports={[
          makeReport({
            id: 9,
            workflow_name: "上周周报",
            report_type: "weekly",
            completed_at: "2026-08-03T08:00:00Z",
            metadata_only: true,
            content: "",
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "查看更早一份报告" }));
    expect(screen.getByText("2 / 2")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    expect(
      screen.getByRole("dialog", { name: "往期报告" }),
    ).toBeInTheDocument();
    fireEvent.click(
      within(screen.getByRole("dialog", { name: "往期报告" })).getByText(
        "上周周报",
      ),
    );

    expect(
      screen.getByRole("heading", { name: "上周周报", level: 3 }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("group", { name: "按完成时间浏览报告" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByText("周报 · 2026/08/03 16:00"),
    ).toBeInTheDocument();
    await waitFor(() => {
      expect(fetchDetailMock).toHaveBeenCalledWith(9);
    });

    fireEvent.click(screen.getByRole("button", { name: "回到今日" }));
    expect(screen.getByText("2 / 2")).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "今日乙", level: 3 }),
    ).toBeInTheDocument();
    expect(screen.getByText("单集 2")).toBeInTheDocument();
  });

  it("marks and returns to the current history report without moving focus (#153)", () => {
    const scrollIntoView = vi
      .spyOn(HTMLElement.prototype, "scrollIntoView")
      .mockImplementation(() => {});
    const focus = vi.spyOn(HTMLElement.prototype, "focus");

    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[makeReport({ id: 1, workflow_name: "今日报告" })]}
        historyReports={[
          makeReport({
            id: 9,
            workflow_name: "上周周报",
            completed_at: "2026-08-03T08:00:00Z",
          }),
          makeReport({
            id: 8,
            workflow_name: "更早日报",
            completed_at: "2026-08-02T08:00:00Z",
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    const firstDrawer = screen.getByRole("dialog", { name: "往期报告" });
    expect(within(firstDrawer).queryByText("当前查看")).not.toBeInTheDocument();
    expect(scrollIntoView).not.toHaveBeenCalled();

    fireEvent.click(
      within(firstDrawer).getByRole("button", { name: /上周周报/ }),
    );
    fireEvent.click(screen.getByRole("button", { name: /往期/ }));

    const reopenedDrawer = screen.getByRole("dialog", { name: "往期报告" });
    const currentReport = within(reopenedDrawer).getByRole("button", {
      name: /上周周报/,
    });
    expect(currentReport).toHaveAttribute("aria-current", "true");
    expect(within(currentReport).getByText("当前查看")).toBeInTheDocument();
    expect(scrollIntoView).toHaveBeenCalledWith({
      behavior: "auto",
      block: "center",
    });
    expect(focus).toHaveBeenCalledWith({ preventScroll: true });
    expect(screen.getByRole("button", { name: "关闭" })).toHaveFocus();
  });

  it("updates the history anchor and clears it after returning to today (#153)", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[makeReport({ id: 1, workflow_name: "今日报告" })]}
        historyReports={[
          makeReport({
            id: 9,
            workflow_name: "上周周报",
            completed_at: "2026-08-03T08:00:00Z",
          }),
          makeReport({
            id: 8,
            workflow_name: "更早日报",
            completed_at: "2026-08-02T08:00:00Z",
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    fireEvent.click(
      within(screen.getByRole("dialog", { name: "往期报告" })).getByRole(
        "button",
        { name: /上周周报/ },
      ),
    );
    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    fireEvent.click(
      within(screen.getByRole("dialog", { name: "往期报告" })).getByRole(
        "button",
        { name: /更早日报/ },
      ),
    );
    fireEvent.click(screen.getByRole("button", { name: /往期/ }));

    const updatedDrawer = screen.getByRole("dialog", { name: "往期报告" });
    expect(
      within(updatedDrawer).getByRole("button", { name: /上周周报/ }),
    ).not.toHaveAttribute("aria-current");
    expect(
      within(updatedDrawer).getByRole("button", { name: /更早日报/ }),
    ).toHaveAttribute("aria-current", "true");

    fireEvent.click(
      within(updatedDrawer).getByRole("button", { name: "关闭" }),
    );
    fireEvent.click(screen.getByRole("button", { name: "回到今日" }));
    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    expect(
      within(screen.getByRole("dialog", { name: "往期报告" })).queryByText(
        "当前查看",
      ),
    ).not.toBeInTheDocument();
  });

  it("applies a pending history pick before the body request resolves", async () => {
    let resolveDetail: (report: HomepageReport) => void = () => {};
    fetchDetailMock.mockImplementation(
      () =>
        new Promise<HomepageReport>((resolve) => {
          resolveDetail = resolve;
        }),
    );

    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({ id: 1, workflow_name: "今日甲" }),
          makeReport({
            id: 2,
            workflow_name: "今日乙",
            completed_at: "2026-08-10T12:00:00Z",
          }),
        ]}
        historyReports={[
          makeReport({
            id: 9,
            workflow_name: "上周周报",
            report_type: "weekly",
            completed_at: "2026-08-03T08:00:00Z",
            metadata_only: true,
            content: "",
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "查看更早一份报告" }));
    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    fireEvent.click(
      within(screen.getByRole("dialog", { name: "往期报告" })).getByText(
        "上周周报",
      ),
    );

    expect(
      screen.getByRole("heading", { name: "上周周报", level: 3 }),
    ).toBeInTheDocument();
    expect(
      screen.getByText("周报 · 2026/08/03 16:00"),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("group", { name: "按完成时间浏览报告" }),
    ).not.toBeInTheDocument();
    expect(screen.getByText("正在加载往期报告…")).toBeInTheDocument();
    expect(screen.queryByText("往期正文")).not.toBeInTheDocument();

    resolveDetail(
      makeReport({
        id: 9,
        workflow_name: "上周周报",
        report_type: "weekly",
        completed_at: "2026-08-03T08:00:00Z",
        content: "# 往期全文\n\n往期正文",
        metadata_only: false,
      }),
    );
    await waitFor(() => {
      expect(screen.getByText("往期正文")).toBeInTheDocument();
    });
    expect(screen.getByTestId("markdown-body")).not.toHaveTextContent(
      "# 往期全文",
    );
  });

  it("retains the requested report identity if its body fails", async () => {
    fetchDetailMock.mockRejectedValue(new Error("load failed"));

    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({ id: 1, workflow_name: "今日甲" }),
          makeReport({
            id: 2,
            workflow_name: "今日乙",
            completed_at: "2026-08-10T12:00:00Z",
          }),
        ]}
        historyReports={[
          makeReport({
            id: 9,
            workflow_name: "上周周报",
            report_type: "weekly",
            completed_at: "2026-08-03T08:00:00Z",
            metadata_only: true,
            content: "",
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "查看更早一份报告" }));
    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    fireEvent.click(
      within(screen.getByRole("dialog", { name: "往期报告" })).getByText(
        "上周周报",
      ),
    );

    await waitFor(() => {
      expect(screen.getByText("报告读取失败，请重试。")).toBeInTheDocument();
    });
    expect(
      screen.getByRole("heading", { name: "上周周报", level: 3 }),
    ).toBeInTheDocument();
    expect(new URLSearchParams(window.location.search).get("report")).toBe("9");
    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    expect(
      within(screen.getByRole("dialog", { name: "往期报告" })).queryByText(
        "当前查看",
      ),
    ).toBeInTheDocument();
  });

  it("does not revive a pending history pick after returning to today", async () => {
    let resolveDetail: (report: HomepageReport) => void = () => {};
    fetchDetailMock.mockImplementation(
      () =>
        new Promise<HomepageReport>((resolve) => {
          resolveDetail = resolve;
        }),
    );

    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({ id: 1, workflow_name: "今日甲" }),
          makeReport({
            id: 2,
            workflow_name: "今日乙",
            completed_at: "2026-08-10T12:00:00Z",
          }),
        ]}
        historyReports={[
          makeReport({
            id: 9,
            workflow_name: "上周周报",
            report_type: "weekly",
            completed_at: "2026-08-03T08:00:00Z",
            metadata_only: true,
            content: "",
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "查看更早一份报告" }));
    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    fireEvent.click(
      within(screen.getByRole("dialog", { name: "往期报告" })).getByText(
        "上周周报",
      ),
    );
    fireEvent.click(screen.getByRole("button", { name: "回到今日" }));
    expect(
      screen.getByRole("heading", { name: "今日乙", level: 3 }),
    ).toBeInTheDocument();

    resolveDetail(
      makeReport({
        id: 9,
        workflow_name: "上周周报",
        report_type: "weekly",
        completed_at: "2026-08-03T08:00:00Z",
        content: "# 往期全文\n\n往期正文",
        metadata_only: false,
      }),
    );
    await waitFor(() => {
      expect(fetchDetailMock).toHaveBeenCalledWith(9);
    });
    expect(
      screen.getByRole("heading", { name: "今日乙", level: 3 }),
    ).toBeInTheDocument();
    expect(screen.queryByText("往期正文")).not.toBeInTheDocument();
  });

  it("traps focus in the history drawer and closes on Escape (#94)", () => {
    render(
      <WorkflowReportWorkbench
        todayReports={[makeReport({ id: 1, workflow_name: "今日" })]}
        historyReports={[
          makeReport({
            id: 9,
            workflow_name: "往期",
            metadata_only: true,
            content: "",
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    expect(
      screen.getByRole("dialog", { name: "往期报告" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "关闭" })).toHaveFocus();

    fireEvent.keyDown(window, { key: "Escape" });
    expect(
      screen.queryByRole("dialog", { name: "往期报告" }),
    ).not.toBeInTheDocument();
  });

  it("groups history by the report timezone and keeps each day newest first", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[makeReport({ id: 1, workflow_name: "今日" })]}
        historyReports={[
          makeReport({
            id: 12,
            workflow_name: "科技日报",
            completed_at: "2026-08-12T00:30:00Z",
            metadata_only: true,
            content: "",
          }),
          makeReport({
            id: 11,
            workflow_name: "投资日报",
            completed_at: "2026-08-11T23:30:00Z",
            metadata_only: true,
            content: "",
          }),
          makeReport({
            id: 10,
            workflow_name: "前日晚报",
            completed_at: "2026-08-11T15:30:00Z",
            metadata_only: true,
            content: "",
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /往期/ }));
    const latestDay = screen.getByRole("region", {
      name: "2026年8月12日 · 周三",
    });
    const priorDay = screen.getByRole("region", {
      name: "2026年8月11日 · 周二",
    });

    expect(within(latestDay).getByText("2 份")).toBeInTheDocument();
    expect(within(latestDay).getAllByRole("button")).toHaveLength(2);
    expect(within(latestDay).getByText("科技日报")).toHaveAttribute(
      "data-editorial-display-text",
      "true",
    );
    const latestReport = within(latestDay).getByRole("button", { name: /科技日报/ });
    expect(latestReport).toHaveTextContent(/08:30.*科技日报.*日报 · 1 集/);
    expect(within(latestReport).getByText("08:30")).toHaveAttribute(
      "datetime",
      "2026-08-12T00:30:00Z",
    );
    expect(within(latestDay).getByText("07:30")).toBeInTheDocument();
    expect(within(priorDay).getByText("1 份")).toBeInTheDocument();
    expect(within(priorDay).getByText("23:30")).toBeInTheDocument();
  });

  it("shows compact retry feedback when report load fails", () => {
    const onRetry = vi.fn();
    render(
      <WorkflowReportWorkbench todayReports={[]} failed onRetry={onRetry} />,
    );
    expect(screen.getByText("精选报告暂时无法读取")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "重新尝试" }));
    expect(onRetry).toHaveBeenCalled();
  });

  it("does not show report recommendations when Show Notes are unavailable", () => {
    render(
      <WorkflowReportWorkbench
        todayReports={[
          makeReport({
            id: 6,
            workflow_name: "无简介日报",
            episodes: [
              {
                episode_id: 60,
                order: 1,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "无简介单集",
                link: "https://example.com/episode",
                recommendation: "不应展示",
                context: "",
                excerpt: "",
                decision_state: "pending",
              },
            ],
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /无简介单集/ }));
    expect(screen.queryByText("Show Notes")).not.toBeInTheDocument();
    expect(screen.queryByText("报告推荐")).not.toBeInTheDocument();
    expect(screen.queryByText("不应展示")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "原节目网页" })).toBeInTheDocument();
  });

  it("strips dangerous episode links from the expand detail", () => {
    render(
      <WorkflowReportWorkbench
        todayReports={[
          makeReport({
            id: 5,
            workflow_name: "链接日报",
            episodes: [
              {
                episode_id: 50,
                order: 1,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "危险链接单集",
                link: "javascript:alert(1)",
                context: "ctx",
                decision_state: "pending",
              },
            ],
          }),
        ]}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: /危险链接单集/ }));
    expect(screen.queryByRole("link", { name: "原节目网页" })).not.toBeInTheDocument();
    expect(screen.getByText("原节目链接不可安全打开")).toHaveAttribute(
      "data-original-access",
      "rejected",
    );
  });

  it("expresses the shared original-link tri-state contract for missing links", () => {
    render(
      <WorkflowReportWorkbench
        todayReports={[
          makeReport({
            id: 8,
            workflow_name: "缺链日报",
            episodes: [
              {
                episode_id: 80,
                order: 1,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "缺链单集",
                link: "   ",
                context: "ctx",
                decision_state: "pending",
              },
            ],
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /缺链单集/ }));
    expect(screen.queryByRole("link", { name: "原节目网页" })).not.toBeInTheDocument();
    expect(screen.getByText("原节目链接暂缺")).toHaveAttribute(
      "data-original-access",
      "missing",
    );
  });

  it("shows both Xiaoyuzhou links together in the expanded episode", () => {
    render(
      <WorkflowReportWorkbench
        todayReports={[
          makeReport({
            id: 7,
            workflow_name: "小宇宙日报",
            episodes: [
              {
                episode_id: 70,
                order: 1,
                podcast_id: 1,
                podcast_title: "P",
                episode_title: "物理AI单集",
                link: "https://www.xiaoyuzhoufm.com/episode/6a8cf80a1352af56ff3b7e2d?utm_source=rss",
                context: "ctx",
                decision_state: "pending",
              },
            ],
          }),
        ]}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /物理AI单集/ }));
    const web = screen.getByRole("link", { name: "在小宇宙打开" });
    const app = screen.getByRole("link", { name: "在小宇宙 App 中打开" });
    expect(web).toHaveAttribute(
      "href",
      "https://www.xiaoyuzhoufm.com/episode/6a8cf80a1352af56ff3b7e2d?utm_source=rss",
    );
    expect(app).toHaveAttribute("href", "cosmos://page.cos/episode/6a8cf80a1352af56ff3b7e2d");
    expect(screen.queryByRole("region", { name: "原节目页恢复" })).not.toBeInTheDocument();
  });

  it("keeps indented markdown after removing a leading heading", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({
            id: 24,
            workflow_name: "晨间日报",
            episode_count: 0,
            episodes: [],
            content: "# 晨间日报\n\n    const x = 1\n",
          }),
        ]}
      />,
    );

    expect(screen.getByTestId("markdown-body").textContent).toBe(
      "    const x = 1\n",
    );
  });

  it("strips a CommonMark heading indented by up to three spaces", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({
            id: 26,
            workflow_name: "晨间日报",
            episode_count: 0,
            episodes: [],
            content: "  \n   # 晨间日报\n\n摘要一段\n",
          }),
        ]}
      />,
    );

    expect(screen.getAllByText("晨间日报")).toHaveLength(1);
    expect(screen.getByTestId("markdown-body").textContent).toBe("摘要一段\n");
    expect(screen.getByTestId("markdown-body").textContent).not.toContain(
      "# 晨间日报",
    );
  });

  it("does not treat an indented heading as the report title source", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({
            id: 25,
            workflow_name: "晨间日报",
            episode_count: 0,
            episodes: [],
            content: "    # 这不是标题\n    const x = 1\n",
          }),
        ]}
      />,
    );

    expect(
      screen.getByRole("heading", { name: "晨间日报", level: 3 }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("markdown-body").textContent).toBe(
      "    # 这不是标题\n    const x = 1\n",
    );
  });

  it("strips only the first markdown heading and keeps the rest of the body", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({
            id: 21,
            workflow_name: "晨间日报",
            content:
              "# 晨间日报 2026-08-10 08:00:00\n\n摘要一段\n\n## 后续标题\n\n保留段落",
          }),
        ]}
      />,
    );

    expect(screen.getAllByText("晨间日报")).toHaveLength(1);
    expect(screen.getByTestId("markdown-body")).toHaveTextContent("摘要一段");
    expect(screen.getByTestId("markdown-body")).toHaveTextContent("## 后续标题");
    expect(screen.getByTestId("markdown-body")).toHaveTextContent("保留段落");
    expect(screen.getByTestId("markdown-body")).not.toHaveTextContent(
      "# 晨间日报 2026-08-10 08:00:00",
    );
  });

  it("falls back to the report title when workflow_name is missing", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({
            id: 22,
            workflow_name: "   ",
            title: "历史标题回退",
            content: "没有一级标题\n\n正文仍在",
          }),
        ]}
      />,
    );

    expect(
      screen.getByRole("heading", { name: "历史标题回退", level: 3 }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("markdown-body")).toHaveTextContent("没有一级标题");
    expect(screen.getByTestId("markdown-body")).toHaveTextContent("正文仍在");
  });

  it("keeps a long mixed title readable without pager chrome on a single report", () => {
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({
            id: 23,
            workflow_name: "DeepSeek Morning Brief 晨间深读长标题",
          }),
        ]}
      />,
    );

    expect(
      screen.getByRole("heading", {
        name: "DeepSeek Morning Brief 晨间深读长标题",
        level: 3,
      }),
    ).toBeInTheDocument();
    expect(screen.queryByText("1 / 1")).not.toBeInTheDocument();
  });

  it("switches reports with arrow keys and ignores them while the drawer is open", async () => {
    const user = userEvent.setup();
    render(
      <WorkflowReportWorkbench
        timezone="Asia/Shanghai"
        todayReports={[
          makeReport({ id: 1, workflow_name: "早报" }),
          makeReport({
            id: 2,
            workflow_name: "午报",
            completed_at: "2026-08-10T12:00:00Z",
          }),
        ]}
        historyReports={[
          makeReport({
            id: 9,
            workflow_id: 9,
            workflow_name: "科技日报",
            completed_at: "2026-08-03T08:00:00Z",
            metadata_only: true,
            content: "",
          }),
          makeReport({
            id: 8,
            workflow_id: 8,
            workflow_name: "投资周报",
            report_type: "weekly",
            completed_at: "2026-08-02T08:00:00Z",
            metadata_only: true,
            content: "",
          }),
        ]}
      />,
    );

    const workbench = screen.getByRole("region", { name: "精选报告" });
    workbench.focus();
    fireEvent.keyDown(workbench, { key: "ArrowRight" });
    expect(
      screen.getByRole("heading", { name: "午报", level: 3 }),
    ).toBeInTheDocument();
    expect(screen.getByText("2 / 2")).toBeInTheDocument();

    fireEvent.keyDown(workbench, { key: "ArrowLeft" });
    expect(
      screen.getByRole("heading", { name: "早报", level: 3 }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /往期/ }));
    const drawer = screen.getByRole("dialog", { name: "往期报告" });
    fireEvent.keyDown(workbench, { key: "ArrowRight" });
    expect(
      screen.getByRole("heading", { name: "早报", level: 3 }),
    ).toBeInTheDocument();

    fireEvent.click(within(drawer).getByRole("button", { name: /筛选工作流/ }));
    const search = within(drawer).getByRole("searchbox", { name: "搜索工作流名称" });
    fireEvent.keyDown(search, { key: "ArrowRight" });
    expect(
      screen.getByRole("heading", { name: "早报", level: 3 }),
    ).toBeInTheDocument();
  });

  describe("history workflow filter (#144)", () => {

    function historyMetadata(
      overrides: Array<{
        id: number;
        workflow_id: number;
        workflow_name: string;
        completed_at: string;
      }>,
    ): HomepageReport[] {
      return overrides.map((item) =>
        makeReport({
          ...item,
          metadata_only: true,
          content: "",
        }),
      );
    }

    // Fixed timezone keeps date grouping deterministic: 8/12 (Wed) and 8/11 (Tue).
    const baseHistory = () =>
      historyMetadata([
        {
          id: 101,
          workflow_id: 10,
          workflow_name: "科技日报",
          completed_at: "2026-08-12T01:00:00Z",
        },
        {
          id: 102,
          workflow_id: 20,
          workflow_name: "投资周报",
          completed_at: "2026-08-11T02:00:00Z",
        },
        {
          id: 103,
          workflow_id: 10,
          workflow_name: "科技日报",
          completed_at: "2026-08-11T01:00:00Z",
        },
      ]);

    function renderWorkbench(historyReports: HomepageReport[]) {
      return render(
        <WorkflowReportWorkbench
          timezone="Asia/Shanghai"
          todayReports={[makeReport({ id: 1, workflow_name: "今日" })]}
          historyReports={historyReports}
        />,
      );
    }

    function openDrawer() {
      fireEvent.click(screen.getByRole("button", { name: /往期/ }));
      return screen.getByRole("dialog", { name: "往期报告" });
    }

    function expandFilter(drawer: HTMLElement) {
      fireEvent.click(
        within(drawer).getByRole("button", { name: /筛选工作流/ }),
      );
    }

    function expectFilterSummary(drawer: HTMLElement, text: string) {
      const toggle = within(drawer).getByRole("button", { name: "筛选工作流" });
      expect(within(toggle).getByText(text, {
        selector: ".workflow-report-history-filter-summary",
      })).toBeVisible();
    }

    it("preserves the list on panel toggle and clears the search on collapse", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      const list = drawer.querySelector<HTMLElement>(".workflow-report-history-results-pane")!;
      list.scrollTop = 220;
      expandFilter(drawer);
      const search = within(drawer).getByRole("searchbox");
      expect(search).toHaveFocus();
      fireEvent.change(search, { target: { value: "科技" } });
      fireEvent.keyDown(search, { key: "Escape", isComposing: true });
      expect(search).toHaveFocus();
      fireEvent.keyDown(search, { key: "Escape" });
      expect(list.scrollTop).toBe(220);
      expandFilter(drawer);
      expect(within(drawer).getByRole("searchbox")).toHaveValue("");
      fireEvent.click(within(drawer).getByRole("checkbox", { name: /科技日报/ }));
      expect(list.scrollTop).toBe(0);
      expect(within(drawer).getByText("最近 3 份")).toBeVisible();
    });

    it("shows compact topics and the full accessible selection for three workflows", () => {
      const names = ["【科技】每日精选", "【投资】每日精选", "【商业】每日精选"];
      renderWorkbench(names.map((workflow_name, index) =>
        makeReport({ id: index + 11, workflow_name }),
      ));
      const drawer = openDrawer();
      expandFilter(drawer);
      const checks = within(drawer).getAllByRole("checkbox");
      fireEvent.click(checks[0]);
      fireEvent.click(checks[1]);
      expectFilterSummary(drawer, "科技、投资");
      fireEvent.click(checks[2]);
      fireEvent.keyDown(window, { key: "Escape" });
      expectFilterSummary(drawer, "科技、投资");
      expect(within(drawer).getByText("等 3 项")).toBeVisible();
      expect(within(drawer).getByRole("button", { name: "筛选工作流" }))
        .toHaveAccessibleDescription("已选 3 项，" + names.join("，"));
    });

    it("shows years for older days and locks the background only while open", () => {
      const year = Number(new Intl.DateTimeFormat("en", {
        timeZone: "Asia/Shanghai", year: "numeric",
      }).format(new Date()));
      renderWorkbench([year, year - 1].map((y) =>
        makeReport({ id: y, workflow_name: "日报", completed_at: y + "-01-01T00:00:00Z" }),
      ));
      const previous = document.body.style.overflow;
      const drawer = openDrawer();
      const days = within(drawer).getAllByRole("heading", { level: 3 });
      expect(days[0]).toHaveTextContent(/^1月1日/);
      expect(days[1]).toHaveTextContent((year - 1) + "年1月1日");
      expect(document.body.style.overflow).toBe("hidden");
      fireEvent.click(within(drawer).getByRole("button", { name: "关闭" }));
      expect(document.body.style.overflow).toBe(previous);
    });

    it("hides the filter entry when history has fewer than two workflows", () => {
      renderWorkbench(
        historyMetadata([
          {
            id: 101,
            workflow_id: 10,
            workflow_name: "科技日报",
            completed_at: "2026-08-12T01:00:00Z",
          },
          {
            id: 103,
            workflow_id: 10,
            workflow_name: "科技日报",
            completed_at: "2026-08-11T01:00:00Z",
          },
        ]),
      );
      const drawer = openDrawer();

      expect(
        within(drawer).queryByRole("button", { name: /筛选工作流/ }),
      ).not.toBeInTheDocument();
      expect(
        within(drawer).getAllByRole("button", { name: /科技日报/ }),
      ).toHaveLength(2);
    });

    it("shows the actual directory size and newest-first options", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);

      expect(within(drawer).getByText("最近 3 份")).toBeVisible();
      expect(
        within(drawer).getByRole("searchbox", { name: "搜索工作流名称" }),
      ).toBeInTheDocument();

      const checkboxes = within(drawer).getAllByRole("checkbox");
      expect(checkboxes).toHaveLength(2);
      expect(checkboxes[0].closest("label")).toHaveTextContent("科技日报2 份");
      expect(checkboxes[1].closest("label")).toHaveTextContent("投资周报1 份");
    });

    it("filters to one workflow and hides date groups without matches", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);

      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /投资周报/ }),
      );

      expect(
        within(drawer).getAllByRole("button", { name: /投资周报/ }),
      ).toHaveLength(1);
      expect(
        within(drawer).queryByRole("button", { name: /科技日报/ }),
      ).not.toBeInTheDocument();
      expect(
        within(drawer).getByRole("region", { name: "2026年8月11日 · 周二" }),
      ).toBeInTheDocument();
      expect(
        within(drawer).queryByRole("region", {
          name: "2026年8月12日 · 周三",
        }),
      ).not.toBeInTheDocument();
    });

    it("combines multiple workflows with OR semantics", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);

      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /科技日报/ }),
      );
      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /投资周报/ }),
      );

      expect(
        within(drawer).getAllByRole("button", { name: /科技日报|投资周报/ }),
      ).toHaveLength(3);
      expect(
        within(drawer).getByRole("region", { name: "2026年8月12日 · 周三" }),
      ).toBeInTheDocument();
      expect(
        within(drawer).getByRole("region", { name: "2026年8月11日 · 周二" }),
      ).toBeInTheDocument();
    });

    it("restores the full list after unchecking and clearing", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);

      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /科技日报/ }),
      );
      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /投资周报/ }),
      );
      expect(
        within(drawer).getAllByRole("button", { name: /科技日报|投资周报/ }),
      ).toHaveLength(3);

      // Uncheck one: only the other workflow remains.
      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /科技日报/ }),
      );
      expect(
        within(drawer).queryByRole("button", { name: /科技日报/ }),
      ).not.toBeInTheDocument();

      fireEvent.click(within(drawer).getByRole("button", { name: "清除筛选" }));
      expect(
        within(drawer).getAllByRole("button", { name: /科技日报|投资周报/ }),
      ).toHaveLength(3);
      expect(within(drawer).queryByText(/已选/)).not.toBeInTheDocument();
    });

    it("keeps the selected workflow and result count visible when Escape collapses the filter", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);
      fireEvent.click(within(drawer).getByRole("checkbox", { name: /科技日报/ }));
      fireEvent.keyDown(window, { key: "Escape" });

      const toggle = within(drawer).getByRole("button", { name: "筛选工作流" });
      expect(toggle).toHaveFocus();
      expect(toggle).toHaveAttribute("aria-expanded", "false");
      expectFilterSummary(drawer, "科技日报");
      expect(within(drawer).getByRole("status")).toHaveTextContent("2 份");
      fireEvent.keyDown(window, { key: "Escape" });
      expect(drawer).not.toBeInTheDocument();
    });

    it("shows the selected name on the collapsed entry with a direct clear action", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);

      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /科技日报/ }),
      );
      expandFilter(drawer); // collapse again

      expectFilterSummary(drawer, "科技日报");
      expect(
        within(drawer).queryByRole("searchbox", { name: "搜索工作流名称" }),
      ).not.toBeInTheDocument();

      fireEvent.click(within(drawer).getByRole("button", { name: "清除筛选" }));
      expect(
        within(drawer).getAllByRole("button", { name: /科技日报|投资周报/ }),
      ).toHaveLength(3);
      expect(within(drawer).queryByText(/已选/)).not.toBeInTheDocument();
    });

    it("narrows only the option list with the keyword, not the reports", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);

      const search = within(drawer).getByRole("searchbox", {
        name: "搜索工作流名称",
      });
      fireEvent.change(search, { target: { value: "科技" } });

      expect(
        within(drawer).getByRole("checkbox", { name: /科技日报/ }),
      ).toBeInTheDocument();
      expect(
        within(drawer).queryByRole("checkbox", { name: /投资周报/ }),
      ).not.toBeInTheDocument();
      expect(
        within(drawer).getAllByRole("button", { name: /科技日报|投资周报/ }),
      ).toHaveLength(3);

      fireEvent.change(search, { target: { value: "" } });
      expect(
        within(drawer).getByRole("checkbox", { name: /投资周报/ }),
      ).toBeInTheDocument();
    });

    it("matches historical workflow names while showing the latest name", () => {
      renderWorkbench(
        historyMetadata([
          {
            id: 101,
            workflow_id: 10,
            workflow_name: "科技日报",
            completed_at: "2026-08-12T01:00:00Z",
          },
          {
            id: 103,
            workflow_id: 10,
            workflow_name: "科技快报",
            completed_at: "2026-08-11T01:00:00Z",
          },
          {
            id: 102,
            workflow_id: 20,
            workflow_name: "投资周报",
            completed_at: "2026-08-11T02:00:00Z",
          },
        ]),
      );
      const drawer = openDrawer();
      expandFilter(drawer);

      const techOption = within(drawer).getByRole("checkbox", {
        name: /科技日报/,
      });
      expect(techOption.closest("label")).toHaveTextContent("2 份");
      expect(
        within(drawer).queryByRole("checkbox", { name: /科技快报/ }),
      ).not.toBeInTheDocument();

      const search = within(drawer).getByRole("searchbox", {
        name: "搜索工作流名称",
      });
      fireEvent.change(search, { target: { value: "科技快报" } });

      expect(
        within(drawer).getByRole("checkbox", { name: /科技日报/ }),
      ).toBeInTheDocument();
    });

    it("keeps selections when the keyword matches nothing", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);

      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /投资周报/ }),
      );
      fireEvent.change(
        within(drawer).getByRole("searchbox", { name: "搜索工作流名称" }),
        { target: { value: "不存在的工作流" } },
      );

      expect(within(drawer).getByText("没有匹配的工作流。")).toBeInTheDocument();
      expect(
        within(drawer).getAllByRole("button", { name: /投资周报/ }),
      ).toHaveLength(1);
      expect(
        within(drawer).queryByRole("button", { name: /科技日报/ }),
      ).not.toBeInTheDocument();
    });

    it("keeps selections across drawer close/reopen but collapses the panel and clears the keyword", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);

      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /科技日报/ }),
      );
      fireEvent.change(
        within(drawer).getByRole("searchbox", { name: "搜索工作流名称" }),
        { target: { value: "科技" } },
      );
      fireEvent.click(within(drawer).getByRole("button", { name: "关闭" }));
      expect(
        screen.queryByRole("dialog", { name: "往期报告" }),
      ).not.toBeInTheDocument();

      const reopened = openDrawer();
      expect(
        within(reopened).getAllByRole("button", { name: /科技日报/ }),
      ).toHaveLength(2);
      expect(
        within(reopened).queryByRole("button", { name: /投资周报/ }),
      ).not.toBeInTheDocument();
      expectFilterSummary(reopened, "科技日报");
      expect(
        within(reopened).getByRole("button", { name: /筛选工作流/ }),
      ).toHaveAttribute("aria-expanded", "false");

      expandFilter(reopened);
      expect(
        within(reopened).getByRole("searchbox", { name: "搜索工作流名称" }),
      ).toHaveValue("");
    });

    it("collapses the panel and clears the keyword when picking a report closes the drawer", async () => {
      fetchDetailMock.mockResolvedValue(
        makeReport({
          id: 101,
          workflow_id: 10,
          workflow_name: "科技日报",
          completed_at: "2026-08-12T01:00:00Z",
          content: "# 科技日报\n\n科技全文",
          metadata_only: false,
        }),
      );
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);
      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /科技日报/ }),
      );
      fireEvent.change(
        within(drawer).getByRole("searchbox", { name: "搜索工作流名称" }),
        { target: { value: "科技" } },
      );
      fireEvent.click(
        within(drawer).getAllByRole("button", { name: /科技日报/ })[0],
      );
      await waitFor(() => {
        expect(
          screen.queryByRole("dialog", { name: "往期报告" }),
        ).not.toBeInTheDocument();
      });

      const reopened = openDrawer();
      expectFilterSummary(reopened, "科技日报");
      expect(
        within(reopened).getByRole("button", { name: /筛选工作流/ }),
      ).toHaveAttribute("aria-expanded", "false");
      expandFilter(reopened);
      expect(
        within(reopened).getByRole("searchbox", { name: "搜索工作流名称" }),
      ).toHaveValue("");
    });

    it("keeps the selection in the empty-result state with a direct clear entry", () => {
      const onClearSelection = vi.fn();
      render(
        <HistoryDrawer
          reports={[]}
          timezone="Asia/Shanghai"
          onClose={() => {}}
          onSelect={() => {}}
          filter={{
            options: [
              {
                workflowId: 10,
                label: "科技日报",
                names: ["科技日报"],
                latestCompletedAt: "2026-08-12T01:00:00Z",
                reportCount: 2,
              },
              {
                workflowId: 20,
                label: "投资周报",
                names: ["投资周报"],
                latestCompletedAt: "2026-08-11T02:00:00Z",
                reportCount: 1,
              },
            ],
            selectedIds: new Set([10]),
            onToggleSelection: () => {},
            onClearSelection,
          }}
        />,
      );

      expect(
        screen.getByText("没有符合所选工作流的报告。"),
      ).toBeInTheDocument();
      expectFilterSummary(screen.getByRole("dialog"), "科技日报");
      const clear = screen.getByRole("button", { name: "清除筛选" });
      fireEvent.click(clear);
      expect(screen.getByRole("button", { name: "筛选工作流" })).toHaveFocus();
      expect(onClearSelection).toHaveBeenCalledTimes(1);
    });

    it("discards a temporary search when browser navigation closes the drawer", () => {
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);
      fireEvent.change(within(drawer).getByRole("searchbox"), { target: { value: "科技" } });
      window.history.replaceState({}, "", "/discovery");
      fireEvent.popState(window);
      expect(drawer).not.toBeInTheDocument();

      const reopened = openDrawer();
      expect(within(reopened).queryByRole("searchbox")).not.toBeInTheDocument();
      expandFilter(reopened);
      expect(within(reopened).getByRole("searchbox")).toHaveValue("");
      expect(within(reopened).getAllByRole("checkbox")).toHaveLength(2);
    });

    it("restores URL filters after remount but clears the transient keyword", () => {
      const { unmount } = renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);
      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /科技日报/ }),
      );
      fireEvent.change(
        within(drawer).getByRole("searchbox", { name: "搜索工作流名称" }),
        { target: { value: "科技" } },
      );
      expectFilterSummary(drawer, "科技日报");
      unmount();

      renderWorkbench(baseHistory());
      const reopened = screen.getByRole("dialog", { name: "往期报告" });
      expectFilterSummary(reopened, "科技日报");
      expect(
        within(reopened).queryAllByRole("button", { name: /投资周报/ }),
      ).toHaveLength(0);
      expect(
        within(reopened).getByRole("button", { name: /筛选工作流/ }),
      ).toHaveAttribute("aria-expanded", "false");
      expandFilter(reopened);
      expect(
        within(reopened).getByRole("searchbox", { name: "搜索工作流名称" }),
      ).toHaveValue("");
    });

    it("retains URL workflow filters when the loaded window temporarily omits them", () => {
      window.history.replaceState({}, "", "/discovery?report_history=1&workflow=20");
      const { rerender } = renderWorkbench([]);
      let drawer = screen.getByRole("dialog", { name: "往期报告" });
      expectFilterSummary(drawer, "已选 1 项");
      expect(within(drawer).getByText("没有符合所选工作流的报告。")).toBeInTheDocument();
      expect(new URLSearchParams(window.location.search).get("workflow")).toBe("20");
      rerender(<WorkflowReportWorkbench timezone="Asia/Shanghai" todayReports={[makeReport({ id: 1, workflow_name: "今日" })]} historyReports={baseHistory()} />);
      drawer = screen.getByRole("dialog", { name: "往期报告" });
      expect(within(drawer).getAllByRole("button", { name: /投资周报/ })).toHaveLength(1);
      expect(within(drawer).queryByRole("button", { name: /科技日报/ })).not.toBeInTheDocument();
    });

    it("loads the filtered report body on demand without prefetching others", async () => {
      fetchDetailMock.mockResolvedValue(
        makeReport({
          id: 101,
          workflow_id: 10,
          workflow_name: "科技日报",
          completed_at: "2026-08-12T01:00:00Z",
          content: "# 科技日报\n\n科技全文",
          metadata_only: false,
        }),
      );
      renderWorkbench(baseHistory());
      const drawer = openDrawer();
      expandFilter(drawer);

      fireEvent.click(
        within(drawer).getByRole("checkbox", { name: /科技日报/ }),
      );
      fireEvent.click(
        within(drawer).getAllByRole("button", { name: /科技日报/ })[0],
      );

      expect(fetchDetailMock).toHaveBeenCalledTimes(1);
      expect(fetchDetailMock).toHaveBeenCalledWith(101);
      await waitFor(() => {
        expect(screen.getByText("科技全文")).toBeInTheDocument();
      });
      expect(
        screen.queryByRole("dialog", { name: "往期报告" }),
      ).not.toBeInTheDocument();
    });
  });

  it.each([
    ["generated", "3 个节目 / 3 集 · 7.2K Token"],
    ["not_generated", "3 个节目 / 3 集 · 7.2K Token · AI 未生成"],
    ["incomplete", "1 个节目 / 2 集 · 120 Token · AI 不完整"],
    ["disabled", "2 个节目 / 4 集 · AI 未启用"],
    ["not_needed", "0 个节目 / 0 集 · AI 无需生成"],
    ["unknown", "3 个节目 / 3 集 · Token 未知"],
    ["long-summary", "3 个节目 / 3 集 · 12 Token"],
  ])(
    "combines time and compact report stats for %s",
    (name, expectedStats) => {
      const sample = reportStatsSamples.find((item) => item.name === name)!;
      render(
        <WorkflowReportWorkbench
          timezone="Asia/Shanghai"
          todayReports={[
            makeReport({
              id: 331,
              workflow_name: "精选报告样本",
              content: sample.content,
              report_stats: sample.stats,
            }),
          ]}
        />,
      );

      const metadata = screen.getByText(`日报 · 2026/08/10 16:00 · ${expectedStats}`);
      expect(screen.queryByTestId("report-stats-line")).not.toBeInTheDocument();
      const heading = screen.getByRole("heading", {
        name: "精选报告样本",
        level: 3,
      });
      expect(heading.nextElementSibling).toBe(metadata);

      const markdown = screen.getByTestId("markdown-body").textContent || "";
      expect(markdown).not.toContain("🕐 执行");
      expect(markdown).not.toContain("📡 Feed覆盖");
      if (sample.content.includes("用户普通引用块")) {
        expect(markdown).toContain("用户普通引用块");
      }
    },
  );
});

it("失联保留完整正文，切回页面刷新补入和回退的同一地址", async () => {
  const report = makeReport({
    id: 1261, workflow_name: "游戏与动漫", content: "原来可读的正文",
    coverage: { total: 28, verified: 27, version: 1, pending: 1, reason: "来源列表不完整", added: 0 },
  });
  const revision = { ...report, content: "405游局的完整正文", coverage: { total: 28, verified: 28, version: 2, pending: 0, added: 1, summary: "pending" } };
  fetchDetailMock.mockRejectedValueOnce(new Error("中断")).mockResolvedValueOnce(revision)
    .mockResolvedValueOnce(report)
    .mockResolvedValueOnce({ ...report, coverage: { ...revision.coverage, verified: 27, version: 3, rolled_back: true, added: 0, summary: "restored" } });
  render(<WorkflowReportWorkbench todayReports={[report]} />);
  expect(await screen.findByText(/已核实 27.*来源列表不完整/)).toBeTruthy();
  const refresh = () => act(async () => {document.dispatchEvent(new Event("visibilitychange"));});
  await refresh();
  expect(screen.getByText("原来可读的正文")).toBeTruthy();
  await refresh();
  expect(await screen.findByText(/已核实 28.*补入 1 集.*摘要更新中/)).toBeTruthy();
  await refresh();
  expect(screen.getByText("405游局的完整正文")).toBeTruthy();
  await refresh();
  expect(await screen.findByText(/已恢复前版/)).toBeTruthy();
  expect(screen.getByText("原来可读的正文")).toBeTruthy();
});
