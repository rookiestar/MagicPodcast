import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import MarkdownViewer from "../MarkdownViewer";

describe("MarkdownViewer", () => {
  it("uses the shared rich-text scale without a second prose system", () => {
    const { container, rerender } = render(
      <MarkdownViewer content="# 阅读报告" className="custom-class" />,
    );

    expect(container.firstElementChild).toHaveClass(
      "editorial-rich-text",
      "editorial-rich-text--reading",
      "custom-class",
    );
    expect(container.firstElementChild).not.toHaveClass("prose");
    expect(screen.getByRole("heading", { name: "阅读报告" })).not.toHaveClass(
      "text-2xl",
    );

    rerender(<MarkdownViewer content="# 精选报告" density="report" />);

    expect(container.firstElementChild).toHaveClass(
      "editorial-rich-text",
      "editorial-rich-text--report",
    );
    expect(container.firstElementChild).not.toHaveClass(
      "editorial-rich-text--reading",
    );

    rerender(<MarkdownViewer content="# 紧凑报告" density="compact" />);

    expect(container.firstElementChild).toHaveClass(
      "editorial-rich-text",
      "editorial-rich-text--compact",
    );
  });

  it("renders the opening with its reference link and then expands in place", () => {
    const content = "## 开篇\n\n[第一段][source]\n\n第二段\n\n[source]: https://example.com/source";
    const { rerender } = render(<MarkdownViewer content={content} openingOnly />);
    const link = screen.getByRole("link", { name: "第一段" });
    expect(link).toHaveAttribute("href", "https://example.com/source");
    expect(screen.queryByText("第二段")).toBeNull();

    rerender(<MarkdownViewer content={content} />);
    expect(screen.getByRole("link", { name: "第一段" })).toBe(link);
    expect(screen.getByText("第二段")).toBeInTheDocument();
  });

  it("includes the summary after a bold label only in the desktop report preview", () => {
    const content = "**总体概览**\n\n- 真实观点。\n  **核心内容**\n\n后续正文";
    const { rerender } = render(<MarkdownViewer content={content} compactOpening preserveLineBreaks />);
    expect(screen.queryByText("真实观点。")).toBeNull();

    rerender(<MarkdownViewer content={content} compactOpening summaryOpening preserveLineBreaks />);
    expect(screen.getByText("真实观点。")).toBeVisible();
    expect(screen.queryByText("核心内容")).toBeNull();
    expect(screen.queryByText("后续正文")).toBeNull();
  });

  it("ends a long overview at a sentence boundary and restores it on expansion", () => {
    const sentence = "这是一句完整的话。".repeat(23);
    const content = "## 概览\n\n" + sentence + "“下一句。”\n\n后续正文";
    const { rerender } = render(<MarkdownViewer content={content} compactOpening summaryOpening />);
    expect(screen.getByText(sentence)).toBeVisible();
    rerender(<MarkdownViewer content={content} />);
    expect(screen.getByText(sentence + "“下一句。”")).toBeVisible();
  });

  it("keeps a complete first point of a long summary in the compact opening", () => {
    const content = "## AI 智能摘要\n\n- 总览\n  - 开头观点\n  - 第二个观点\n- 后续章节";
    const { rerender } = render(<MarkdownViewer content={content} compactOpening />);

    expect(screen.getByText("开头观点")).toBeVisible();
    expect(screen.queryByText("第二个观点")).not.toBeInTheDocument();
    expect(screen.queryByText("后续章节")).not.toBeInTheDocument();

    rerender(<MarkdownViewer content={content} />);
    expect(screen.getByText("第二个观点")).toBeVisible();
    expect(screen.getByText("后续章节")).toBeVisible();
  });

  it("preserves single line breaks without losing paragraphs and lists when requested", () => {
    const content = "开场\n时间轴\n\n- 第一项\n- 第二项";
    const { container, rerender } = render(<MarkdownViewer content={content} />);
    expect(container.querySelector("p br")).toBeNull();

    rerender(<MarkdownViewer content={content} preserveLineBreaks />);
    expect(container.querySelector("p br")).toBeInTheDocument();
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
  });

  it("keeps one divider between report sections and removes dividers at the edges", () => {
    const content = [
      "---\n\n***",
      "关键洞察",
      "---\n\n[source]: https://example.com/source\n\n***",
      "## 单集详情",
      "[来源][source]",
      "分段标题\n---",
      "```\n---\n```",
      "---",
      "另一集",
      "***\n\n---",
      "[other]: https://example.com/other",
    ].join("\n\n");
    const { container, rerender } = render(
      <MarkdownViewer content={content} normalizeThematicBreaks />,
    );

    const separators = screen.getAllByRole("separator");
    expect(separators).toHaveLength(2);
    expect(separators[0].nextElementSibling).toHaveTextContent("单集详情");
    expect(separators[1].nextElementSibling).toHaveTextContent("另一集");
    expect(container.querySelector("pre code")?.textContent).toBe("---\n");
    expect(screen.getByRole("heading", { name: "分段标题" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "来源" })).toHaveAttribute(
      "href",
      "https://example.com/source",
    );
    expect(container.firstElementChild?.firstElementChild).toHaveTextContent("关键洞察");
    expect(container.firstElementChild?.lastElementChild).toHaveTextContent("另一集");

    rerender(<MarkdownViewer content={content} />);
    expect(screen.getAllByRole("separator")).toHaveLength(7);
  });

  it("removes raw active HTML and unapproved images while keeping Markdown", () => {
    const { container } = render(
      <MarkdownViewer
        content={[
          "# 安全报告",
          "",
          "- 正常列表项",
          "",
          "[正常链接](https://example.com/article)",
          "",
          "![恶意图片](https://evil.example/track.png)",
          "",
          '<script>window.__xss = true</script><img src="x" onerror="alert(1)">',
          "",
          "[危险链接](javascript:alert(1))",
        ].join("\n")}
      />,
    );

    expect(screen.getByRole("heading", { name: "安全报告" })).toBeInTheDocument();
    expect(screen.getByText("正常列表项")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "正常链接" })).toHaveAttribute(
      "href",
      "https://example.com/article",
    );
    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("[onerror]")).toBeNull();
    expect(screen.queryByRole("link", { name: "危险链接" })).toBeNull();
  });

  it("keeps a reviewed image source behind the bounded proxy", () => {
    render(
      <MarkdownViewer content="![封面](https://i.typlog.com/cover.png)" />,
    );

    const optimizerUrl = new URL(
      screen.getByAltText("封面").getAttribute("src") ?? "",
      "http://localhost",
    );
    expect(optimizerUrl.pathname).toBe("/_next/image.webp");
    expect(optimizerUrl.searchParams.get("url")).toBe(
      "/images/proxy?url=https%3A%2F%2Fi.typlog.com%2Fcover.png",
    );
    expect(optimizerUrl.searchParams.get("w")).toBe("750");
    expect(optimizerUrl.searchParams.get("q")).toBe("75");
  });

  it("keeps bounded report QR images as inline PNGs", () => {
    render(
      <MarkdownViewer content="![二维码](data:image/png;base64,abc123=)" />,
    );

    expect(screen.getByAltText("二维码")).toHaveAttribute(
      "src",
      "data:image/png;base64,abc123=",
    );
  });

  it("turns bare URLs in featured reports into safe new-tab links", () => {
    render(
      <MarkdownViewer content={"原视频：\n\nhttps://youtu.be/example123"} />,
    );

    const link = screen.getByRole("link", {
      name: "https://youtu.be/example123",
    });
    expect(link).toHaveAttribute("href", "https://youtu.be/example123");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
  });
});
