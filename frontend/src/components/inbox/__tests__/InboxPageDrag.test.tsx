import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import {
  type ConsumptionItem,
  type ConsumptionQueue,
  type ConsumptionQueuePayload,
} from "@/types/consumption";
import {
  render,
  apiMocks,
  dndMocks,
  dragMedia,
  inboxItem,
  emptySummary,
  queuePayload,
  queueSection,
  setDragMediaMatches,
  dragEvent,
  resetMocks,
} from "./fixtures/InboxPageClient";
import InboxPageClient from "../InboxPageClient";

describe("InboxPageClient", () => {
  beforeEach(resetMocks);

  it("仅在宽屏横屏显示独立拖拽把手", async () => {
    render(<InboxPageClient />);
    await screen.findByText("可处理单集");

    expect(
      screen.queryByRole("button", { name: "拖动《可处理单集》调整队列" }),
    ).toBeNull();

    act(() => setDragMediaMatches(true));
    expect(
      await screen.findByRole("button", {
        name: "拖动《可处理单集》调整队列",
      }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("dnd-context")).toBeInTheDocument();

    act(() => setDragMediaMatches(false));
    await waitFor(() => {
      expect(
        screen.queryByRole("button", {
          name: "拖动《可处理单集》调整队列",
        }),
      ).toBeNull();
    });
  });

  it("同泳道拖放按目标卡后方保存规范顺序", async () => {
    const first: ConsumptionItem = {
      ...inboxItem,
      episode_id: 201,
      episode_title: "第一项",
    };
    const second: ConsumptionItem = {
      ...inboxItem,
      episode_id: 202,
      episode_title: "第二项",
    };
    apiMocks.getSummary.mockResolvedValue({
      ...emptySummary,
      counts: { ...emptySummary.counts, inbox: 2 },
    });
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      queue_state: queue,
      revision: queue === "inbox" ? 6 : 1,
      items: queue === "inbox" ? [first, second] : [],
      has_more: false,
    }));
    apiMocks.placeQueue.mockResolvedValue({
      queues: {
        inbox: {
          queue_state: "inbox",
          revision: 7,
          items: [second, first],
          has_more: false,
        },
      },
    });
    dragMedia.matches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《第一项》调整队列" });
    await waitFor(() => expect(dndMocks.onDragStart).toBeDefined());

    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({
          source: "inbox",
          activeEpisodeId: first.episode_id,
          target: "inbox",
        }),
      ),
    );
    act(() =>
      dndMocks.onDragOver?.(
        dragEvent({
          source: "inbox",
          activeEpisodeId: first.episode_id,
          target: "inbox",
          overEpisodeId: second.episode_id,
          activeTop: 100,
          overTop: 0,
        }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({
          source: "inbox",
          activeEpisodeId: first.episode_id,
          target: "inbox",
          overEpisodeId: second.episode_id,
          activeTop: 100,
          overTop: 0,
        }),
      ),
    );

    await waitFor(() => {
      expect(apiMocks.placeQueue).toHaveBeenCalledWith(first.episode_id, {
        queue_state: "inbox",
        before_episode_id: null,
        expected_revisions: { inbox: 6 },
        acknowledge_focus_limit: false,
      });
    });
    const cards = within(queueSection("inbox")).getAllByRole("button", {
      name: /打开 .* 明细/,
    });
    expect(cards.map((card) => card.getAttribute("aria-label"))).toEqual([
      "打开 第二项 明细",
      "打开 第一项 明细",
    ]);
    expect(apiMocks.setQueue).not.toHaveBeenCalled();
  });

  it("拖放保存失败时恢复顺序，默认只显示中文提示", async () => {
    const second = { ...inboxItem, episode_id: 102, episode_title: "第二集" };
    const rawMessage = "Request failed with status code 405";
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      ...queuePayload(queue),
      items: queue === "inbox" ? [inboxItem, second] : [],
    }));
    apiMocks.placeQueue.mockRejectedValueOnce(new Error(rawMessage));
    apiMocks.getConsumptionErrorDetails.mockReturnValueOnce({
      message: rawMessage,
      status: 405,
    });
    dragMedia.matches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《第二集》调整队列" });

    act(() => {
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      );
      dndMocks.onDragEnd?.(
        dragEvent({
          source: "inbox",
          activeEpisodeId: 101,
          target: "inbox",
          overEpisodeId: second.episode_id,
          activeTop: 100,
        }),
      );
    });

    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText(
      "这次调整没有保存，卡片已回到原位。请刷新页面后再试。",
    )).toBeVisible();
    const details = within(alert).getByText("排障详情").closest("details");
    expect(details).not.toHaveAttribute("open");
    expect(within(alert).getByText("HTTP 405")).not.toBeVisible();
    expect(within(alert).getByText(rawMessage)).not.toBeVisible();
    expect(
      within(queueSection("inbox")).getAllByRole("button", { name: /打开 .* 明细/ })
        .map((card) => card.getAttribute("aria-label")),
    ).toEqual(["打开 可处理单集 明细", "打开 第二集 明细"]);
  });

  it("支持跨泳道落入空队列", async () => {
    apiMocks.placeQueue.mockResolvedValue({
      queues: {
        inbox: {
          queue_state: "inbox",
          revision: 2,
          items: [],
          has_more: false,
        },
        done: {
          queue_state: "done",
          revision: 2,
          items: [
            { ...inboxItem, queue_state: "done", in_progress_at: undefined },
          ],
          has_more: false,
        },
      },
      completion_undo: {
        token: "drag-undo",
        expires_at: new Date(Date.now() + 5_000).toISOString(),
      },
    });
    dragMedia.matches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《可处理单集》调整队列" });
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());
    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "done" }),
      ),
    );

    await waitFor(() => {
      expect(apiMocks.placeQueue).toHaveBeenCalledWith(101, {
        queue_state: "done",
        before_episode_id: null,
        expected_revisions: { inbox: 1, done: 1 },
        acknowledge_focus_limit: false,
      });
    });
    expect(
      within(queueSection("done")).getByText("可处理单集"),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "撤销完成 可处理单集" })).toBeEnabled();
  });

  it("recent completions cannot be reordered but can be dragged out precisely", async () => {
    const completedItem: ConsumptionItem = {
      ...inboxItem,
      episode_id: 202,
      episode_title: "最近完成项",
      queue_state: "done",
      completed_at: "2026-08-23T08:30:00Z",
    };
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      queue_state: queue,
      revision: queue === "done" ? 3 : 1,
      items:
        queue === "done"
          ? [completedItem]
          : queue === "inbox"
            ? [inboxItem]
            : [],
      has_more: false,
    }));
    apiMocks.placeQueue.mockResolvedValue({
      queues: {
        done: {
          queue_state: "done",
          revision: 4,
          items: [],
          has_more: false,
        },
        inbox: {
          queue_state: "inbox",
          revision: 2,
          items: [{ ...completedItem, queue_state: "inbox" }, inboxItem],
          has_more: false,
        },
      },
    });
    dragMedia.matches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", {
      name: "拖动《最近完成项》重新处理",
    });
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());
    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({
          source: "done",
          activeEpisodeId: completedItem.episode_id,
          target: "done",
        }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({
          source: "done",
          activeEpisodeId: completedItem.episode_id,
          target: "inbox",
          overEpisodeId: inboxItem.episode_id,
        }),
      ),
    );

    await waitFor(() =>
      expect(apiMocks.placeQueue).toHaveBeenCalledWith(
        completedItem.episode_id,
        {
          queue_state: "inbox",
          before_episode_id: inboxItem.episode_id,
          expected_revisions: { inbox: 1, done: 3 },
          acknowledge_focus_limit: false,
        },
      ),
    );
    expect(
      within(queueSection("inbox")).getAllByRole("button", {
        name: /打开 .* 明细/,
      })[0],
    ).toHaveAttribute("aria-label", "打开 最近完成项 明细");
  });

  it("拖放成功后不让旧的队列加载结果覆盖规范顺序", async () => {
    const doneItem: ConsumptionItem = {
      ...inboxItem,
      episode_id: 202,
      episode_title: "已有完成项",
      queue_state: "done",
    };
    let resolveStaleDone!: (payload: ConsumptionQueuePayload) => void;
    const staleDone = new Promise<ConsumptionQueuePayload>((resolve) => {
      resolveStaleDone = resolve;
    });
    let doneLoadCount = 0;
    apiMocks.getSummary.mockResolvedValue({
      ...emptySummary,
      counts: { ...emptySummary.counts, done: 1 },
    });
    apiMocks.listQueue.mockImplementation((queue: ConsumptionQueue) => {
      if (queue === "done") {
        doneLoadCount += 1;
        if (doneLoadCount === 2) return staleDone;
        return Promise.resolve({
          queue_state: "done",
          revision: 1,
          items: [doneItem],
          has_more: false,
        });
      }
      return Promise.resolve({
        queue_state: queue,
        revision: 1,
        items: queue === "inbox" ? [inboxItem] : [],
        has_more: false,
      });
    });
    apiMocks.setQueue.mockResolvedValue({ ...doneItem, queue_state: "inbox" });
    apiMocks.placeQueue.mockResolvedValue({
      queues: {
        inbox: {
          queue_state: "inbox",
          revision: 2,
          items: [],
          has_more: false,
        },
        done: {
          queue_state: "done",
          revision: 2,
          items: [{ ...inboxItem, queue_state: "done" }],
          has_more: false,
        },
      },
    });
    dragMedia.matches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《可处理单集》调整队列" });
    await within(queueSection("done")).findByText("已有完成项");

    fireEvent.click(
      screen.getByRole("button", { name: "将 已有完成项 移动到其他队列" }),
    );
    fireEvent.click(screen.getByRole("menuitem", { name: "移至 Inbox" }));
    await waitFor(() => expect(doneLoadCount).toBe(2));
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());

    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "done" }),
      ),
    );

    await waitFor(() => {
      expect(apiMocks.placeQueue).toHaveBeenCalledWith(101, {
        queue_state: "done",
        before_episode_id: null,
        expected_revisions: { inbox: 1, done: 1 },
        acknowledge_focus_limit: false,
      });
    });
    expect(
      within(queueSection("done")).getByText("可处理单集"),
    ).toBeInTheDocument();

    await act(async () => {
      resolveStaleDone({
        queue_state: "done",
        revision: 1,
        items: [],
        has_more: false,
      });
      await Promise.resolve();
    });

    expect(
      within(queueSection("done")).getByText("可处理单集"),
    ).toBeInTheDocument();
  });

  it("队列版本冲突时恢复并提示重新拖放", async () => {
    apiMocks.placeQueue.mockRejectedValueOnce(new Error("过期布局"));
    apiMocks.isQueueOrderConflict.mockReturnValueOnce(true);
    dragMedia.matches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《可处理单集》调整队列" });
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());
    const initialQueueLoads = apiMocks.listQueue.mock.calls.length;
    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "done" }),
      ),
    );

    expect(
      await screen.findByText("队列顺序已在另一设备修改，请重新拖放。"),
    ).toBeInTheDocument();
    expect(
      within(queueSection("inbox")).getByText("可处理单集"),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "重试移动 可处理单集" }),
    ).toBeNull();
    await waitFor(() => {
      expect(apiMocks.listQueue).toHaveBeenCalledTimes(initialQueueLoads + 4);
    });
  });

  it("Focus 满额时确认前不移动，确认后以最新队列版本保存", async () => {
    const focusItems = Array.from({ length: 7 }, (_, index) => ({
      ...inboxItem,
      episode_id: 301 + index,
      episode_title: `Focus ${index + 1}`,
      queue_state: "focus" as const,
    }));
    apiMocks.getSummary.mockResolvedValue({
      ...emptySummary,
      counts: { ...emptySummary.counts, focus: 7 },
    });
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      queue_state: queue,
      revision: queue === "focus" ? 9 : 4,
      items:
        queue === "inbox" ? [inboxItem] : queue === "focus" ? focusItems : [],
      has_more: false,
    }));
    apiMocks.getItem.mockResolvedValue(inboxItem);
    apiMocks.placeQueue.mockResolvedValue({
      queues: {
        inbox: {
          queue_state: "inbox",
          revision: 5,
          items: [],
          has_more: false,
        },
        focus: {
          queue_state: "focus",
          revision: 10,
          items: [...focusItems, { ...inboxItem, queue_state: "focus" }],
          has_more: false,
        },
      },
    });
    dragMedia.matches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《可处理单集》调整队列" });
    await within(queueSection("focus")).findByText("Focus 7");
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());
    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "focus" }),
      ),
    );

    expect(
      await screen.findByRole("alertdialog", { name: "Focus 已有 7 项" }),
    ).toBeInTheDocument();
    expect(apiMocks.placeQueue).not.toHaveBeenCalled();
    expect(
      within(queueSection("inbox")).getByText("可处理单集"),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "仍加入 Focus" }));
    await waitFor(() => {
      expect(apiMocks.placeQueue).toHaveBeenCalledWith(101, {
        queue_state: "focus",
        before_episode_id: null,
        expected_revisions: { inbox: 4, focus: 9 },
        acknowledge_focus_limit: true,
      });
    });
    expect(apiMocks.getItem).toHaveBeenCalledWith(101);
  });

  it("Focus 确认不覆盖另一设备已改变的归属", async () => {
    const focusItems = Array.from({ length: 7 }, (_, index) => ({
      ...inboxItem,
      episode_id: 301 + index,
      episode_title: `Focus ${index + 1}`,
      queue_state: "focus" as const,
    }));
    const remotelyMoved = { ...inboxItem, queue_state: "someday" as const };
    let remoteMoveObserved = false;
    apiMocks.getSummary.mockResolvedValue({
      ...emptySummary,
      counts: { ...emptySummary.counts, focus: 7 },
    });
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      queue_state: queue,
      revision: queue === "focus" ? 9 : 4,
      items:
        queue === "inbox"
          ? remoteMoveObserved
            ? []
            : [inboxItem]
          : queue === "focus"
            ? focusItems
            : queue === "someday" && remoteMoveObserved
              ? [remotelyMoved]
              : [],
      has_more: false,
    }));
    apiMocks.getItem.mockImplementation(async () => {
      remoteMoveObserved = true;
      return remotelyMoved;
    });
    dragMedia.matches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《可处理单集》调整队列" });
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());
    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "focus" }),
      ),
    );
    await screen.findByRole(
      "alertdialog",
      { name: "Focus 已有 7 项" },
      { timeout: 3000 },
    );

    fireEvent.click(screen.getByRole("button", { name: "仍加入 Focus" }));

    expect(
      await screen.findByText("队列顺序已在另一设备修改，请重新拖放。"),
    ).toBeInTheDocument();
    expect(apiMocks.placeQueue).not.toHaveBeenCalled();
    expect(
      within(queueSection("someday")).getByText("可处理单集"),
    ).toBeInTheDocument();
  });
});
