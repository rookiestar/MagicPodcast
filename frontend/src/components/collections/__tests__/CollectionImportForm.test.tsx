import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { previewCollection, confirmCollectionImport } from "@/lib/collections";
import { toast } from "@/lib/toast";
import CollectionImportForm from "../CollectionImportForm";
import type { CollectionPreview } from "@/types/collection";

vi.mock("@/lib/collections", async (original) => ({
  ...(await original<typeof import("@/lib/collections")>()),
  previewCollection: vi.fn(),
  confirmCollectionImport: vi.fn(),
}));
vi.mock("@/lib/toast", () => ({ toast: { info: vi.fn(), success: vi.fn() } }));

const preview = {
  preview_id: "p1",
  title: "文学时刻",
  read_count: 5,
} as CollectionPreview;
const url = "https://collection.xiaoyuzhoufm.com/redLWF2026";

describe("CollectionImportForm", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    vi.mocked(previewCollection).mockResolvedValue(preview);
    vi.mocked(confirmCollectionImport).mockResolvedValue({
      collection_id: 9,
      duplicate: false,
    });
  });

  it.each([
    url,
    "https://h5.xiaoyuzhoufm.com/xyz-activity/forgenz",
    "https://www.xiaoyuzhoufm.com/collection/episode/6a20323b78a52c96d821a769",
  ])("imports a pasted link on Enter in one submission: %s", async (source) => {
    const user = userEvent.setup();
    const done = vi.fn();
    render(<CollectionImportForm onImported={done} />);
    await user.click(screen.getByLabelText("小宇宙清单链接"));
    await user.paste(source);
    await user.keyboard("{Enter}");
    await waitFor(() => expect(done).toHaveBeenCalledWith(9));
    expect(previewCollection).toHaveBeenCalledWith(
      source,
      expect.any(AbortSignal),
    );
    expect(confirmCollectionImport).toHaveBeenCalledWith("p1");
    expect(confirmCollectionImport).toHaveBeenCalledTimes(1);
  });

  it("opens the existing copy when another import won the race", async () => {
    vi.mocked(confirmCollectionImport).mockResolvedValue({
      collection_id: 3,
      duplicate: true,
    });
    const done = vi.fn();
    render(<CollectionImportForm onImported={done} />);
    await userEvent.type(screen.getByLabelText("小宇宙清单链接"), url);
    await userEvent.click(screen.getByRole("button", { name: "导入清单" }));
    await waitFor(() => expect(done).toHaveBeenCalledWith(3));
    expect(toast.info).toHaveBeenCalled();
  });

  it("retains the link on failure and retries with a fresh preview", async () => {
    vi.mocked(confirmCollectionImport).mockRejectedValueOnce(
      new Error("预览已过期"),
    );
    const done = vi.fn();
    render(<CollectionImportForm onImported={done} />);
    const input = screen.getByLabelText("小宇宙清单链接");
    await userEvent.type(input, url);
    await userEvent.click(screen.getByRole("button", { name: "导入清单" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("预览已过期");
    expect(input).toHaveValue(url);
    expect(done).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "导入清单" }));
    await waitFor(() => expect(done).toHaveBeenCalledWith(9));
    expect(previewCollection).toHaveBeenCalledTimes(2);
  });

  it("does not save or navigate when reading a source fails", async () => {
    vi.mocked(previewCollection).mockRejectedValue(new Error("来源拒绝了读取"));
    const done = vi.fn();
    render(<CollectionImportForm onImported={done} />);
    await userEvent.type(screen.getByLabelText("小宇宙清单链接"), url);
    await userEvent.click(screen.getByRole("button", { name: "导入清单" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "来源拒绝了读取",
    );
    expect(confirmCollectionImport).not.toHaveBeenCalled();
    expect(done).not.toHaveBeenCalled();
  });
});
