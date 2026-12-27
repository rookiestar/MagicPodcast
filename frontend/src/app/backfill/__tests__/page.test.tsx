import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

// #696 M1：历史补录独立分区。挂载即读候选预览（只读），不发起任何补录写入。
vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ children, className }: any) => (
    <div className={className}>{children}</div>
  ),
}));

const previewMock = vi.hoisted(() => vi.fn());

vi.mock("@/lib/api/syncBatch", () => ({
  backfillApi: {
    preview: previewMock,
    start: vi.fn(),
  },
}));

import BackfillPageClient from "../BackfillPageClient";

describe("BackfillPage（历史补录分区）", () => {
  beforeEach(() => {
    previewMock.mockReset();
  });

  it("renders the zone shell and loads backfill candidates read-only", async () => {
    previewMock.mockResolvedValue([
      {
        id: 7,
        title: "示例节目",
        bucket: "missing",
        actual: 0,
        claimed: 0,
        estimated_new: 12,
        feed_url_valid: true,
        fetch_error_count: 0,
      },
    ]);
    render(<BackfillPageClient />);

    expect(screen.getByRole("heading", { name: "历史补录" })).toBeInTheDocument();
    const zoneNav = document.querySelector("nav[aria-label='管理分区']");
    expect(zoneNav?.querySelector("[aria-current='page']")?.textContent).toContain(
      "历史补录",
    );

    await screen.findByRole("tab", { name: /全部 1/ });
    expect(screen.getByRole("tab", { name: /未同步/ })).toBeInTheDocument();
    // 默认零选择：预览补录按钮禁用，不发起写入。
    expect(screen.getByRole("button", { name: /预览补录/ })).toBeDisabled();
    expect(previewMock).toHaveBeenCalledTimes(1);
  });

  it("shows a load error instead of pretending an empty library", async () => {
    previewMock.mockRejectedValue(new Error("查询补录候选失败"));
    render(<BackfillPageClient />);

    await screen.findByText("查询补录候选失败");
    expect(screen.queryByRole("tab")).not.toBeInTheDocument();
  });
});
