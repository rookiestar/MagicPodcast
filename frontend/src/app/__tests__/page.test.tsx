import { render, screen } from "@testing-library/react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { apiClient } from "@/lib/fetcher";
import type { HomepageReport } from "@/types/discovery";
import Home from "../discovery/page";

const candidates = [
  {
    episode_id: 1,
    podcast_id: 1,
    podcast_title: "默认首页节目",
    podcast_author: "作者",
    podcast_cover_url: "",
    episode_title: "默认首页最近更新",
    episode_no: "E1",
    duration: 1800,
    candidate_time: "2026-07-29T08:00:00+08:00",
    time_basis: "fetched_at" as const,
    source: "最近更新" as const,
    show_notes: "<p>默认首页摘要来源</p>",
    show_notes_status: "available" as const,
    original_url: "https://example.com/1",
    image_url: "",
    decision_state: "pending" as const,
    pre_reads: [
      {
        kind: "summary" as const,
        label: "摘要",
        status: "available" as const,
        content: "默认首页摘要",
        sources: [{ kind: "show_notes", label: "Show Notes" }],
        generated_at: "2026-07-29T08:05:00+08:00",
        version: "evidence-v1",
      },
    ],
  },
];

const mutateMock = vi.hoisted(() => vi.fn());

const pastReport: HomepageReport = {
  id: 8,
  job_id: 42,
  workflow_id: 1,
  workflow_name: "往期精选样本",
  report_type: "daily",
  title: "往期精选样本",
  completed_at: "2026-12-11T23:30:00Z",
  generated_at: "2026-12-11T23:30:00Z",
  episode_count: 1,
  episodes: [{
    episode_id: 7,
    order: 1,
    podcast_id: 1,
    podcast_title: "往期报告里的节目",
    episode_title: "这个报告对应的单集",
    decision_state: "pending",
  }],
  content: "指定往期报告的可读正文",
};

function mockInitialDiscovery() {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json({
    success: true,
    data: url.includes("/discovery/reports")
      ? { date: "2026-12-12", timezone: "Asia/Shanghai", today: [] }
      : candidates,
  })));
}

vi.mock("swr", async (importOriginal) => ({
  ...await importOriginal<typeof import("swr")>(),
  default: (
    _key: string,
    _fetcher: unknown,
    options?: { fallbackData?: typeof candidates },
  ) => ({
    data: options?.fallbackData,
    error: null,
    isLoading: true,
    mutate: mutateMock,
  }),
}));

vi.mock("@/components/layout/PageLayout", () => ({
  SimplePageLayout: ({ children }: { children: React.ReactNode }) => (
    <>{children}</>
  ),
}));

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  mutateMock.mockClear();
  window.sessionStorage.clear();
});

describe("default page", () => {
  it("renders a linked report and episode in the initial HTML without waiting for fonts", async () => {
    mockInitialDiscovery();
    const get = vi.spyOn(apiClient, "get")
      .mockResolvedValueOnce({ data: { success: true, data: { id: 8, job_id: 42 } } })
      .mockResolvedValueOnce({ data: { success: true, data: pastReport } });

    const page = await Home({ searchParams: Promise.resolve({ report: "42" }) });
    const html = renderToStaticMarkup(page);

    expect(html).toContain("指定往期报告的可读正文");
    expect(html).toContain("这个报告对应的单集");
    expect(html).toContain("2026/12/12 07:30");
    expect(html).not.toContain("正在读取指定报告");
    expect(html).not.toMatch(/class="workflow-report-preview"[^>]*data-font-pending/);
    expect(get.mock.calls.map(([url]) => url)).toEqual([
      "/api/v1/jobs/42/report",
      "/api/v1/discovery/reports/8",
    ]);
    expect(get.mock.calls[1]?.[1]?.signal).toBe(get.mock.calls[0]?.[1]?.signal);
  });

  it("keeps the linked report readable when the default report list is still pending", async () => {
    vi.useFakeTimers();
    let completeList!: (response: Response) => void;
    const delayedList = new Promise<Response>((resolve) => { completeList = resolve; });
    vi.stubGlobal("fetch", vi.fn((url: string) =>
      url.includes("/discovery/reports")
        ? delayedList
        : Promise.resolve(Response.json({ success: true, data: candidates })),
    ));
    vi.spyOn(apiClient, "get")
      .mockResolvedValueOnce({ data: { success: true, data: { id: 8, job_id: 42 } } })
      .mockResolvedValueOnce({ data: { success: true, data: pastReport } });

    const pendingPage = Home({ searchParams: Promise.resolve({ report: "42" }) });
    await vi.advanceTimersByTimeAsync(24);
    const html = renderToStaticMarkup(await pendingPage);
    completeList(Response.json({ success: true, data: { today: [] } }));

    expect(html).toContain("指定往期报告的可读正文");
    expect(html).toContain("默认首页最近更新");
    expect(html).not.toContain("正在读取精选报告");
  });

  it("shows a missing linked report in the initial HTML without substituting the default", async () => {
    mockInitialDiscovery();
    vi.spyOn(apiClient, "get")
      .mockResolvedValueOnce({ data: {
        success: true,
        data: { id: 8, job_id: 42, content: "尚未发布的内部报告内容" },
      } })
      .mockRejectedValueOnce({ response: { status: 404 } });

    const page = await Home({ searchParams: Promise.resolve({ report: "42" }) });
    const html = renderToStaticMarkup(page);

    expect(html).toContain("报告不存在或尚未发布。");
    expect(html).not.toContain("正在读取指定报告");
    expect(html).not.toContain("尚未发布的内部报告内容");
  });

  it("renders server-provided candidates while client revalidation is pending", async () => {
    const fetchMock = vi.fn(async (url: string) => ({
      ok: true,
      json: async () => ({
        success: true,
        data: url.includes("/discovery/reports") ? { today: [] } : candidates,
      }),
    }));
    vi.stubGlobal("fetch", fetchMock);

    render(await Home());

    expect(screen.queryByText("你的播客书架")).not.toBeInTheDocument();
    expect(screen.queryByText("正在读取个人播客库…")).not.toBeInTheDocument();
    expect(
      screen.queryByText("订阅单集，按发布时间排序。"),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "工作流最近更新" }),
    ).toBeInTheDocument();
    expect(screen.queryByText("今日初筛工作区")).not.toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "打开单集工作台：默认首页最近更新" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "打开单集工作台：默认首页最近更新" }),
    ).toHaveAttribute("href", "/episodes/1?from=discovery&mark_read=1");
    expect(
      screen.getByRole("region", { name: "Focus 快捷摘要" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByText("个人播客管理与自动化处理工具"),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("我的订阅管理")).not.toBeInTheDocument();
    expect(mutateMock).toHaveBeenCalledWith({ today: [] }, { revalidate: false });
    expect(fetchMock).toHaveBeenCalledWith(
      "http://127.0.0.1:8080/api/v1/discovery/candidates?limit=5&view=summary",
      expect.objectContaining({
        cache: "no-store",
      }),
    );
  });

  it("includes the opening of the long default report in the initial page", async () => {
    const opening = "这是一段足够长的报告开篇，首页首次加载时应直接显示这一段原文。";
    const content = `${opening}\n\n${"其余正文".repeat(1400)}`;
    vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json({
      success: true,
      data: url.includes("/discovery/reports") ? { today: [{ id: 1, content }] } : candidates,
    })));

    const page = await Home();
    expect(page.props.initialReports.today).toEqual([
      { id: 1, content: opening, opening_only: true },
    ]);
    expect(page.props.initialCandidates).toEqual(candidates);
  });

  it("bounds how long the recent list waits for a slow report", async () => {
    vi.useFakeTimers();
    let completeReport!: (response: Response) => void;
    const delayedReport = new Promise<Response>((resolve) => { completeReport = resolve; });
    vi.stubGlobal("fetch", vi.fn((url: string) =>
      url.includes("/discovery/reports")
        ? delayedReport
        : Promise.resolve(Response.json({ success: true, data: candidates })),
    ));

    const pendingPage = Home();
    await vi.advanceTimersByTimeAsync(24);
    const page = await pendingPage;
    expect(page.props.initialCandidates).toEqual(candidates);
    expect(page.props.initialReports).toBeInstanceOf(Promise);

    completeReport(Response.json({ success: true, data: { today: [] } }));
    await expect(page.props.initialReports).resolves.toEqual({ today: [] });
  });

  it("keeps recent updates visible if the server report request fails", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (url.includes("/discovery/reports")) throw new Error("report unavailable");
      return { ok: true, json: async () => ({ success: true, data: candidates }) };
    }));

    render(await Home());

    expect(screen.getByRole("region", { name: "工作流最近更新" })).toBeInTheDocument();
    expect(screen.getByLabelText("正在读取精选报告")).toBeInTheDocument();
  });

  it("falls back to a structured skeleton when the server prefetch fails", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("unavailable")));

    render(await Home());

    expect(
      screen.getByRole("main", { name: "正在读取工作流最近更新" }),
    ).toHaveAttribute("aria-busy", "true");
    expect(screen.queryByText("暂时无法读取最近更新")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("region", { name: "工作流最近更新" }),
    ).not.toBeInTheDocument();
  });
});
