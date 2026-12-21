import { act, fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Tag } from "@/types";

const getTagMock = vi.hoisted(() => vi.fn());
const deleteTagMock = vi.hoisted(() => vi.fn());
const mockTagState = vi.hoisted(() => ({ tags: [] as Tag[] }));

// PageLayout passthrough: applies rootClassName / className / toolbar.className
// so the editorial chrome contract is observable in the DOM.
vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ rootClassName, className, toolbar, children }: any) => (
    <div className={rootClassName}>
      {toolbar && (
        <div className={toolbar.className} data-testid="toolbar">
          {toolbar.breadcrumbs?.map((item: any) => (
            <a key={item.label} href={item.href}>
              {item.label}
            </a>
          ))}
          {toolbar.rightContent}
        </div>
      )}
      <div className={className}>{children}</div>
    </div>
  ),
}));

const tagMutate = vi.fn();
vi.mock("@/hooks/useTagSWR", () => ({
  useTags: () => ({ tags: mockTagState.tags, isLoading: false, isError: false, mutate: tagMutate }),
}));

vi.mock("@/hooks/usePodcastSWR", () => ({
  usePodcast: () => ({ podcast: null, isLoading: false, isError: false }),
  usePodcastTags: () => ({ tags: [] as Tag[], mutate: vi.fn() }),
}));

vi.mock("@/lib/api", () => ({
  tagApi: { get: getTagMock, create: vi.fn(), update: vi.fn(), delete: deleteTagMock },
  podcastApi: { addTag: vi.fn(), removeTag: vi.fn() },
}));

vi.mock("@/lib/toast", () => ({
  toast: { error: vi.fn(), success: vi.fn(), warning: vi.fn() },
}));

vi.mock("@/components/podcasts/PodcastCover", () => ({
  default: ({ title }: any) => <div>{title}</div>,
}));

vi.mock("@/components/tags/TagInput", () => ({
  default: () => <div data-testid="tag-input" />,
}));

vi.mock("pinyin-pro", () => ({ pinyin: () => "Z" }));

import TagsPage from "../page";

beforeEach(() => {
  mockTagState.tags = [];
  getTagMock.mockReset();
  deleteTagMock.mockReset();
  window.history.replaceState({}, "", "/tags");
});

async function settleAsyncEffects() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

describe("tags page editorial chrome (#53)", () => {
  it("restores an edit target outside the currently loaded tag list", async () => {
    window.history.replaceState({}, "", "/tags?dialog=edit&tag=3001&sort_by=alphabetical");
    getTagMock.mockResolvedValue({ id: 3001, name: "地址中的标签", color: "#2563eb" });
    render(<TagsPage />);
    expect(await screen.findByDisplayValue("地址中的标签")).toBeInTheDocument();
    expect(getTagMock).toHaveBeenCalledWith(3001);
    fireEvent.click(screen.getByRole("button", { name: "关闭" }));
    expect(window.location.search).toBe("?sort_by=alphabetical");
  });

  it("adopts the management shell chrome with tags as the current zone (#768)", async () => {
    const { container } = render(<TagsPage />);
    await settleAsyncEffects();

    expect(container.querySelector(".editorial-page-shell")).toBeTruthy();
    expect(container.querySelector(".tag-page")).toBeTruthy();
    // 标签管理移入管理分区：分区导航存在且 /tags 是当前分区。
    const zoneNav = container.querySelector("nav[aria-label='管理分区']");
    expect(zoneNav).toBeTruthy();
    const current = zoneNav?.querySelector("[aria-current='page']");
    expect(current).toBeTruthy();
    expect(current?.textContent).toContain("标签管理");
    // 标题与操作区由 ManagementShell 承担，不再重复页面级工具栏。
    expect(container.querySelector(".editorial-page-toolbar")).toBeNull();
    expect(screen.getByRole("heading", { name: "标签管理" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "新建" })).toBeInTheDocument();
  });

  it("does not repeat the global home navigation in the page toolbar", async () => {
    render(<TagsPage />);
    await settleAsyncEffects();

    expect(screen.queryByRole("link", { name: "返回首页" })).not.toBeInTheDocument();
  });

  it("renders the editorial empty state with the create CTA", async () => {
    render(<TagsPage />);
    await settleAsyncEffects();

    const state = screen.getByText("还没有创建任何标签").closest(".editorial-state");
    expect(state).toBeTruthy();
    expect(screen.getByRole("button", { name: "创建第一个标签" })).toBeTruthy();
  });

  it("uses the editorial primary button for 新建 and underlined sort choices", async () => {
    render(<TagsPage />);
    await settleAsyncEffects();

    const createBtn = screen.getByRole("button", { name: "新建" });
    expect(createBtn.className).toContain("editorial-btn--primary");

    const sortTabs = document.querySelector(".tag-toolbar-sort .editorial-tabs");
    const popularity = screen.getByRole("button", { name: "热度" });
    const alphabetical = screen.getByRole("button", { name: "字母" });
    expect(sortTabs).toContainElement(popularity);
    expect(sortTabs).toContainElement(alphabetical);
    // default sort is popularity → active
    expect(popularity.getAttribute("aria-pressed")).toBe("true");
    expect(alphabetical.getAttribute("aria-pressed")).toBe("false");
  });

  it("separates page actions from the tag sort choices", async () => {
    render(<TagsPage />);
    await settleAsyncEffects();

    const actions = document.querySelector(".tag-toolbar-primary");
    const sortGroup = screen.getByRole("group", { name: "标签排序" });

    expect(actions).toContainElement(screen.getByRole("button", { name: "新建" }));
    expect(actions).toContainElement(screen.getByRole("button", { name: "多选" }));
    expect(actions).not.toContainElement(sortGroup);
    expect(sortGroup).toHaveClass("tag-toolbar-sort");
    expect(screen.getByText("排序")).toHaveClass("tag-toolbar-sort-label");
  });

  it("opens editing from the label and starts deletion from its sibling button", async () => {
    const tag = { id: 1, name: "技术与产品", color: "#a85432", podcast_count: 3 };
    mockTagState.tags = [tag];
    getTagMock.mockResolvedValue(tag);

    render(<TagsPage />);
    await settleAsyncEffects();

    const editButton = await screen.findByRole("button", {
      name: "编辑标签 技术与产品",
    });
    const deleteButton = screen.getByRole("button", { name: "删除标签 技术与产品" });
    const card = editButton.closest(".tag-card");

    expect(deleteButton.parentElement).toBe(card);
    expect(screen.queryByRole("button", { name: /更多操作/ })).not.toBeInTheDocument();

    fireEvent.click(editButton);
    expect(await screen.findByDisplayValue(tag.name)).toBeInTheDocument();
    expect(deleteTagMock).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "关闭" }));
    getTagMock.mockClear();

    deleteTagMock.mockResolvedValue(undefined);
    fireEvent.click(deleteButton);
    expect(deleteTagMock).toHaveBeenCalledExactlyOnceWith(tag.id, expect.any(Object));
    expect(editButton).toBeDisabled();
    expect(deleteButton).toBeDisabled();
    await settleAsyncEffects();
    expect(getTagMock).not.toHaveBeenCalled();
    expect(tagMutate).toHaveBeenCalledWith(expect.any(Function));
  });

  it("keeps tag cards wide enough and exposes the full name on hover", async () => {
    mockTagState.tags = [
      { id: 1, name: "技术与产品", color: "#a85432", podcast_count: 3 },
    ];

    const { container } = render(<TagsPage />);
    await settleAsyncEffects();

    expect(container.querySelector(".tag-grid")).toBeTruthy();
    expect(
      container.querySelector(".tag-card-name > span"),
    ).toHaveAttribute("title", "技术与产品");
  });
});
