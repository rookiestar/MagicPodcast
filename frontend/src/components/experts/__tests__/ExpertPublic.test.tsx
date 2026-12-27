import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import ExpertPublic from "../ExpertPublic";

const get = vi.hoisted(() => vi.fn());
const post = vi.hoisted(() => vi.fn());
vi.mock("@/lib/api/client", () => ({
  api: { get, post },
  handleResponse: (data: unknown) => data,
  inlineApiErrorConfig: { errorPresentation: "inline" },
}));

const page = {
  id: 6,
  kind: "institution",
  topic: "江南书院",
  author: "江南书院",
  quote: "林澄，江南书院研究员。",
  title: "关于林澄的任命",
  url: "https://example.org/people",
  identity_evidence: "林澄，江南书院",
  status: "active",
  published_at: "2025-08-19",
  checked_at: "2026-01-02",
};

describe("专家公开资料", () => {
  beforeEach(() => {
    get.mockReset();
    post.mockReset();
  });

  it("标明履历时效与出处，核对后排除", async () => {
    const onChange = vi.fn();
    window.addEventListener("expert-public-changed", onChange, { once: true });
    get.mockResolvedValueOnce({ check: { status: "checked" }, sources: [page] });
    post.mockResolvedValueOnce({ check: { status: "checked" }, sources: [{ ...page, status: "excluded" }] });
    render(<ExpertPublic expertID={8} />);
    expect(await screen.findByText("履历 · 仅代表当时")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /关于林澄/ })).toHaveAttribute("href", page.url);
    fireEvent.click(screen.getByText(/身份依据/));
    fireEvent.click(screen.getByText("排除本页"));
    expect(post).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("确认排除"));
    await waitFor(() => expect(post).toHaveBeenCalledWith("/api/v1/experts/8/public/6/exclude", {}, { errorPresentation: "inline" }));
    expect(await screen.findByText(/已停用/)).toBeInTheDocument();
    expect(screen.queryByText("排除本页")).toBeNull();
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ detail: 8 }));
  });

  it("分离待核对材料并显示暂停", async () => {
    get.mockResolvedValueOnce({ check: { status: "paused" }, sources: [{ ...page, status: "review", kind: "media" }] });
    render(<ExpertPublic expertID={8} />);
    expect(await screen.findByText("已暂停追踪")).toBeInTheDocument();
    expect(screen.getByText(/待核对/)).toBeInTheDocument();
    expect(screen.getByText(/问答不会引用/)).toBeInTheDocument();
    expect(screen.queryByText("重新核查")).toBeNull();
  });

  it("加载失败能重读，并可请求重新核查", async () => {
    get.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce({
      check: { status: "unavailable" }, sources: [], can_refresh: true,
    });
    post.mockResolvedValueOnce({ check: { status: "pending" }, sources: [] });
    render(<ExpertPublic expertID={8} />);
    fireEvent.click(await screen.findByText("重新读取"));
    fireEvent.click(await screen.findByText("重新核查"));
    expect(await screen.findByText(/已排队/)).toBeInTheDocument();
    expect(post).toHaveBeenCalledWith("/api/v1/experts/8/public/refresh", {}, { errorPresentation: "inline" });
  });
});
