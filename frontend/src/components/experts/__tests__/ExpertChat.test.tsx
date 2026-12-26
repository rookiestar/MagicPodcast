import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import ExpertChat from "../ExpertChat";

const turn = { id: "t1", question: "当时的条件？", mode: "actual", answer: "资料不足", sources: [] };
const thread = { id: "conversation", title: "讨论", turns: [turn] };
const draft = {
  id: "c",
  thread_id: thread.id,
  turn_ids: [turn.id],
  token: "old",
  operation: "new",
  revision: 1,
  conditions: "",
  topic: "扩张",
  text: "先做小规模验证",
  attribution: "personal",
  sources: [],
};
function setup() {
  const actions: Record<string, unknown>[] = [];
  const fetch = vi.fn(async (_: string, init: RequestInit) => {
    const action = init.body ? JSON.parse(String(init.body)) : undefined;
    if (action) actions.push(action);
    const data = {
      threads: [thread],
      active_thread: thread.id,
      conclusions: [],
      preview:
        action?.action === "preview"
          ? { ...draft, ...(action.text ? { text: action.text, token: "new" } : {}) }
          : undefined,
    };
    return { ok: true, json: async () => ({ success: true, data }) };
  });
  vi.stubGlobal("fetch", fetch);
  vi.stubGlobal("requestAnimationFrame", () => 0);
  render(<ExpertChat id={4} name="同名甲" start={{ topic: "扩张" }} />);
  return actions;
}
afterEach(() => vi.unstubAllGlobals());

describe("专家对话确认", () => {
  it("从所选轮次起草，修改后只能确认新预览", async () => {
    const actions = setup();
    fireEvent.click(await screen.findByLabelText("选取这轮对话"));
    fireEvent.click(screen.getByText(/预览结论/));
    const text = await screen.findByLabelText("拟写入的结论");
    expect(actions).toEqual([
      { action: "preview", topic: "扩张", thread_id: "conversation", turn_ids: ["t1"] },
    ]);
    fireEvent.change(text, { target: { value: "我会先试点" } });
    expect(screen.queryByText("确认写入")).toBeNull();
    fireEvent.click(screen.getByText("重新预览"));
    fireEvent.click(await screen.findByText("确认写入"));
    await waitFor(() => expect(actions.at(-1)).toEqual({ action: "confirm", token: "new" }));
    await waitFor(() => expect(screen.queryByText("确认写入")).toBeNull());
  });
  it("普通提问不会触发保存，删除前明确选择保留结论", async () => {
    const actions = setup();
    fireEvent.change(await screen.findByLabelText("向专家提问"), { target: { value: "请总结" } });
    fireEvent.click(screen.getByText("发送"));
    await waitFor(() => expect(screen.getByText("删除对话")).toBeEnabled());
    fireEvent.click(screen.getByText("删除对话"));
    expect(actions).toHaveLength(1);
    expect(actions[0]).toMatchObject({ action: "ask", mode: "actual", question: "请总结" });
    fireEvent.click(screen.getByText("保留结论并删除对话"));
    await waitFor(() =>
      expect(actions[1]).toEqual({ action: "delete_thread", thread_id: thread.id, keep_conclusions: true }),
    );
  });
});
