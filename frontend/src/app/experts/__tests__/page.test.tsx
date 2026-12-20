import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const listMock = vi.hoisted(() => vi.fn());
const previewSeedsMock = vi.hoisted(() => vi.fn());
const createMock = vi.hoisted(() => vi.fn());
const pushMock = vi.hoisted(() => vi.fn());

vi.mock("@/lib/api/expert", () => ({
  expertApi: {
    list: listMock,
    previewSeeds: previewSeedsMock,
    create: createMock,
    get: vi.fn(),
    update: vi.fn(),
    setStatus: vi.fn(),
    addAppearances: vi.fn(),
    removeAppearance: vi.fn(),
    mergePreview: vi.fn(),
    merge: vi.fn(),
    splitPreview: vi.fn(),
    split: vi.fn(),
    operations: vi.fn(),
    undoPreview: vi.fn(),
    undo: vi.fn(),
    delete: vi.fn(),
    byPerson: vi.fn(),
  },
}));

vi.mock("next/navigation", async () => {
  const actual = await vi.importActual<typeof import("vitest")>("vitest");
  void actual;
  return {
    useRouter: () => ({ push: pushMock, back: vi.fn(), replace: vi.fn() }),
    usePathname: () => "/experts",
    useSearchParams: () => new URLSearchParams(window.location.search),
    useParams: () => ({}),
  };
});

vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ rootClassName, className, children }: any) => (
    <div className={rootClassName}>
      <div className={className}>{children}</div>
    </div>
  ),
}));

import ExpertsPage from "../page";

beforeEach(() => {
  listMock.mockReset();
  previewSeedsMock.mockReset();
  createMock.mockReset();
  pushMock.mockReset();
  window.history.replaceState({}, "", "/experts");
});

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

describe("experts list page (#768)", () => {
  it("renders expert cards with affiliation, aliases and episode count", async () => {
    listMock.mockResolvedValue({
      items: [
        {
          id: 1,
          display_name: "李四",
          affiliation: "甲公司",
          disambiguation_note: "常谈增长",
          aliases: ["老李"],
          status: "active",
          episode_count: 3,
          created_at: "2026-12-20T00:00:00Z",
          updated_at: "2026-12-20T00:00:00Z",
        },
        {
          id: 2,
          display_name: "王五",
          affiliation: "",
          disambiguation_note: "",
          aliases: [],
          status: "paused",
          episode_count: 1,
          created_at: "2026-12-20T00:00:00Z",
          updated_at: "2026-12-20T00:00:00Z",
        },
      ],
      total: 2,
    });
    render(<ExpertsPage />);
    await settle();

    expect(screen.getByText("2 位专家")).toBeInTheDocument();
    const card = screen.getByRole("link", { name: /李四/ });
    expect(card).toHaveAttribute("href", "/experts/1");
    expect(screen.getByText("甲公司")).toBeInTheDocument();
    expect(screen.getByText("老李")).toBeInTheDocument();
    expect(screen.getAllByText("已暂停").length).toBeGreaterThan(0);
    expect(screen.getByText("3 集")).toBeInTheDocument();
  });

  it("shows an empty state with guidance and does not auto-create profiles", async () => {
    listMock.mockResolvedValue({ items: [], total: 0 });
    render(<ExpertsPage />);
    await settle();

    expect(screen.getByText("还没有专家档案")).toBeInTheDocument();
    expect(screen.getByText(/系统不会自动为库中人物建档/)).toBeInTheDocument();
    expect(listMock).toHaveBeenCalledWith({ q: undefined, limit: 200 });
  });

  it("writes search query into the URL so returning restores it", async () => {
    listMock.mockResolvedValue({ items: [], total: 0 });
    render(<ExpertsPage />);
    await settle();

    fireEvent.change(screen.getByRole("searchbox", { name: "查找专家" }), {
      target: { value: "李四" },
    });
    await waitFor(
      () => {
        expect(window.location.search).toContain("q=");
      },
      { timeout: 1500 },
    );
    expect(listMock).toHaveBeenCalledWith({ q: "李四", limit: 200 });
  });

  it("passes the URL query to list on load", async () => {
    window.history.replaceState({}, "", "/experts?q=%E6%9D%8E%E5%9B%9B");
    listMock.mockResolvedValue({ items: [], total: 0 });
    render(<ExpertsPage />);
    await settle();

    expect(listMock).toHaveBeenCalledWith({ q: "李四", limit: 200 });
    const input = screen.getByRole("searchbox", { name: "查找专家" }) as HTMLInputElement;
    expect(input.value).toBe("李四");
  });

  it("opens the create dialog from the empty state CTA", async () => {
    listMock.mockResolvedValue({ items: [], total: 0 });
    render(<ExpertsPage />);
    await settle();

    const buttons = screen.getAllByRole("button", { name: "从单集建档" });
    fireEvent.click(buttons[buttons.length - 1]);
    await settle();
    expect(screen.getByRole("dialog", { name: /建立专家档案/ })).toBeInTheDocument();
    expect(screen.getByText(/不会重复建档/)).toBeInTheDocument();
  });
});
