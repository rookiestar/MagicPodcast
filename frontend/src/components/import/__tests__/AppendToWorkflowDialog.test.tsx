import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AppendToWorkflowDialog from "../AppendToWorkflowDialog";
import type { ImportNewPodcast } from "@/lib/api/importTasks";
import * as workflowModule from "@/lib/api/workflow";

vi.mock("@/lib/api/workflow", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api/workflow")>();
  return {
    ...actual,
    workflowApi: {
      ...actual.workflowApi,
      list: vi.fn(),
      appendPodcasts: vi.fn(),
    },
  };
});

const listWorkflows = vi.mocked(workflowModule.workflowApi.list);
const appendPodcasts = vi.mocked(workflowModule.workflowApi.appendPodcasts);

function podcast(overrides: Partial<ImportNewPodcast> & { id: number }): ImportNewPodcast {
  return {
    title: `节目${overrides.id}`,
    feed_url: `http://f/${overrides.id}.xml`,
    ready: true,
    is_subscribed: true,
    workflows: [],
    ...overrides,
  };
}

const targetWorkflow = {
  id: 11,
  name: "科技周报",
  description: "",
  schedule: "0 6 * * 1",
  scope_type: "specific_podcasts" as const,
  scope_config: { podcast_ids: [2] },
  rules_config: {},
  is_enabled: true,
  created_at: "",
  updated_at: "",
};

const globalWorkflow = {
  ...targetWorkflow,
  id: 99,
  name: "全部节目抓取",
  scope_type: "all_subscribed" as const,
  scope_config: {},
};

function renderDialog(
  podcasts: ImportNewPodcast[],
  selectedIds: number[] = podcasts.map((p) => p.id),
  onAppended = vi.fn(),
) {
  return render(
    <AppendToWorkflowDialog
      podcasts={podcasts}
      selectedIds={selectedIds}
      onCancel={vi.fn()}
      onAppended={onAppended}
    />,
  );
}

// 底部计数文案内含 <strong> 子元素，按节点整体文本匹配最内层容器。
function expectCounterText(text: string) {
  expect(
    screen.getByText(
      (_, node) => node?.textContent === text && node?.tagName === "P",
    ),
  ).toBeDefined();
}

beforeEach(() => {
  vi.clearAllMocks();
  listWorkflows.mockResolvedValue({
    workflows: [targetWorkflow, globalWorkflow],
    pagination: { page: 1, page_size: 100, total: 2, total_pages: 1 },
  });
  appendPodcasts.mockResolvedValue({
    success: true,
    workflow_id: 11,
    workflow_name: "科技周报",
    added: 1,
    already_member: 0,
    podcast_count: 1,
  });
});

describe("AppendToWorkflowDialog (#699 AC7/AC8)", () => {
  it("lists only specific-podcasts workflows as append targets", async () => {
    renderDialog([podcast({ id: 1 })]);

    await waitFor(() => expect(screen.getByText("科技周报")).toBeDefined());
    expect(screen.queryByText("全部节目抓取")).toBeNull();
  });

  it("counts included members versus actual additions and excludes pending by default", async () => {
    renderDialog([podcast({ id: 1 }), podcast({ id: 2 }), podcast({ id: 3, ready: false })]);

    await waitFor(() => expectCounterText("新增 1 档 · 已包含 1 档"));
    expect(screen.getByRole("button", { name: "添加 1 档" })).toBeEnabled();
  });

  it("disables the submit when the target is empty or nothing would be added", async () => {
    // 目标已包含全部所选节目：零新增时不得误提交。
    renderDialog([podcast({ id: 2 })]);
    await waitFor(() => expect(screen.getByText("科技周报")).toBeDefined());
    expectCounterText("新增 0 档 · 已包含 1 档");
    expect(screen.getByRole("button", { name: "添加 0 档" })).toBeDisabled();

    // 没有指定节目范围的工作流：同样无法提交。
    listWorkflows.mockResolvedValue({
      workflows: [globalWorkflow],
      pagination: { page: 1, page_size: 100, total: 1, total_pages: 1 },
    });
    renderDialog([podcast({ id: 5 })]);
    await waitFor(() =>
      expect(screen.getByText("没有指定节目范围的工作流")).toBeDefined(),
    );
  });

  it("explains that repeated appends never duplicate members", async () => {
    renderDialog([podcast({ id: 1 })]);
    await waitFor(() =>
      expect(screen.getByText(/重复添加不会产生重复成员/)).toBeDefined(),
    );
  });

  it("submits only the effective candidates once and reports through onAppended", async () => {
    const onAppended = vi.fn();
    renderDialog(
      [podcast({ id: 1 }), podcast({ id: 2 }), podcast({ id: 3, ready: false })],
      [1, 2, 3],
      onAppended,
    );

    const save = await screen.findByRole("button", { name: "添加 1 档" });
    fireEvent.click(save);
    fireEvent.click(save);
    await waitFor(() => expect(appendPodcasts).toHaveBeenCalledTimes(1));
    expect(appendPodcasts).toHaveBeenCalledWith(11, [1]);
    await waitFor(() => expect(onAppended).toHaveBeenCalledTimes(1));
  });
});
