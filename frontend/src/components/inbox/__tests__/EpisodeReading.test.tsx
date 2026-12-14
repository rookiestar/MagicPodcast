import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { MinutesVisualItem } from "@/types/processing";
import { readingChapters, readingMaterials } from "../episodeReading";
import MinutesSummaryView, { isSafeMinutesLink } from "../MinutesSummaryView";

const topics = [
  { title: "结论", start_ms: 55_000, body: "仍需进一步验证。" },
  { title: "背景", start_ms: 0, body: "开场。这里有详细的论据。初步认为可行。" },
  { title: "修订", start_ms: 21_000, body: "起初不同意。中间的论证。后来认为需要修正。" },
];
const base = {
  artifactSetId: 3, content: "仅供内部使用的原始拼接稿", mode: "visual" as const,
  minuteSources: [
    { start_ms: 0, end_ms: 35_000, summary: "第一份原文", media_ids: ["board", "chart"] },
    { start_ms: 30_000, end_ms: 60_000, summary: "第二份原文", media_ids: ["board-2", "copy", "extra"] },
  ],
  topics, episodeSummary: "节目开场。\n\n专题研究讨论。\n收尾。",
};
const chart: MinutesVisualItem = {
  type: "image", alt: "meetgraph/private.png", summary: "专题研究",
  media_id: "chart", media_type: "image/png", sha256: "a".repeat(64),
};

describe("continuous episode reading", () => {
  it("keeps both reports and overview boards behind an explicit disclosure, with originals zoomable", () => {
    render(<MinutesSummaryView {...base} visualItems={[
      { ...chart, media_id: "board", type: "whiteboard", summary: undefined, alt: "" },
      { ...chart, media_id: "board-2", summary: undefined, alt: "飞书智能纪要画板" },
      chart, { ...chart, media_id: "copy" }, { ...chart, media_id: "extra", sha256: "b".repeat(64), summary: "其他内容" },
    ]} />);
    expect(screen.getByRole("heading", { name: "总结" })).toBeVisible();
    expect(screen.getByText("节目开场。").tagName).toBe("P");
    expect(screen.queryByText(/份原文$|原始拼接稿|00:35/)).toBeNull();
    expect(screen.getAllByRole("img")).toHaveLength(2);
    const image = screen.getByRole("img", { name: "专题研究" });
    expect(image.compareDocumentPosition(screen.getByText("收尾。")) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0);
    expect(within(screen.getByRole("region", { name: "专题图表" })).getAllByRole("img")).toHaveLength(1);
    const toggle = screen.getByRole("button", { name: "原始资料" });
    fireEvent.click(toggle);
    expect(screen.getByText("第一份原文")).toBeVisible();
    expect(screen.getByText("第二份原文")).toBeVisible();
    expect(screen.getAllByRole("img")).toHaveLength(7);
    expect(document.body.innerHTML).not.toMatch(/meetgraph|private\.png/);
    fireEvent.click(screen.getAllByRole("button", { name: /放大查看图片：飞书智能纪要画板/ })[0]);
    expect(screen.getByRole("dialog")).toBeVisible();
    fireEvent.keyDown(window, { key: "Escape" });
    fireEvent.click(toggle);
    expect(screen.queryByText("第一份原文")).toBeNull();
  });

  it("keeps revisions, lets readers enlarge or switch to an outline and locate the cited time", () => {
    const onLocate = vi.fn();
    const reload = vi.fn();
    render(<MinutesSummaryView {...base} onLocate={onLocate} onReloadTopics={reload} />);
    const tree = screen.getByRole("list", { name: "整集思维导图" });
    expect(within(tree).getAllByRole("listitem").map(item => item.querySelector("strong")?.textContent))
      .toEqual(["背景", "修订", "结论"]);
    expect(tree).toHaveTextContent("起初不同意。后来认为需要修正。");
    expect(tree).not.toHaveTextContent("这里有详细的论据。");
    fireEvent.click(screen.getByRole("button", { name: "放大阅读" }));
    expect(tree).toHaveAttribute("data-expanded", "true");
    fireEvent.click(screen.getByRole("button", { name: "文字大纲" }));
    expect(screen.getByRole("list", { name: "观点大纲" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: /定位逐字稿 .*修订/ }));
    expect(onLocate).toHaveBeenCalledWith(21000);
    expect(reload).not.toHaveBeenCalled();
  });

  it("keeps partial history readable and retries only the outline on demand", async () => {
    const reload = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(topics);
    render(<MinutesSummaryView {...base} episodeSummary="" topics={topics.slice(1)} onReloadTopics={reload} />);
    expect(screen.queryByText("第一份原文")).toBeNull();
    expect(screen.getByText(/整集总结暂不可用/)).toBeVisible();
    expect(screen.queryByRole("list", { name: "整集思维导图" })).toBeNull();
    expect(reload).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "重试导图" }));
    expect(await screen.findByText(/暂时无法生成导图/)).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "原始资料" }));
    expect(screen.getAllByText("部分原图暂不可用。")).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "重试导图" }));
    expect(await screen.findByRole("list", { name: "整集思维导图" })).toBeVisible();
    expect(screen.getByText("第一份原文")).toBeVisible();
  });

  it("uses conservative quote evidence and keeps meaningful URL differences", () => {
    const quote = { quote: "原文", explanation: "同一处解释" };
    const link = { title: "链接", url: "https://example.com/?issue=2" };
    const data = readingMaterials([
      { ...base.minuteSources[0], quotes: [quote, { quote: "重复" }], links: [link] },
      { ...base.minuteSources[1], quotes: [quote, { quote: "重复" }, { ...quote, explanation: "新解释" }],
        links: [link, { ...link, url: "https://example.com/?issue=3" }, { ...link, url: "https://example.com/?issue=2#a" },
          { ...link, url: "https://example.com/?file_token=abc" }] },
      { start_ms: 60_000, end_ms: 75_000, summary: "", quotes: [quote] },
    ], isSafeMinutesLink);
    expect(data.quotes.map(item => item.quote)).toEqual(["原文", "重复", "重复", "原文", "原文"]);
    expect(data.links.map(item => item.url)).toEqual([link.url, "https://example.com/?issue=3", "https://example.com/?issue=2#a"]);
  });

  it("joins only equivalent overlapping chapters, retaining the audio clock and topic changes", () => {
    const first = { title: "新进展", order: 1, start_ms: 10_000, end_ms: 30_000 };
    const second = { ...first, order: 2, start_ms: 21_000, end_ms: 33_000 };
    const change = { ...second, title: "提出反例", order: 3 };
    const later = { ...first, order: 4, start_ms: 34_000, end_ms: 50_000 };
    expect(readingChapters([second, change, later, first])).toEqual([
      { ...first, end_ms: 33_000 }, change, later,
    ]);
    expect(first.end_ms).toBe(30_000);
  });
});
