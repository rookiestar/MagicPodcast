import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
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

function sessionReply(answer: string) {
  return {
    ok: true,
    json: async () => ({
      success: true,
      data: {
        active_thread: thread.id,
        threads: [{ ...thread, turns: [{ ...turn, answer }] }],
        conclusions: [],
      },
    }),
  };
}

function askWhileOpen() {
  vi.stubGlobal("requestAnimationFrame", () => 0);
  render(<ExpertChat id={4} name="同名甲" start={{ topic: "扩张" }} />);
}

function delayedReply() {
  let resolve!: (r: ReturnType<typeof sessionReply>) => void;
  const result = new Promise<ReturnType<typeof sessionReply>>((finish) => {
    resolve = finish;
  });
  return { result, resolve };
}

describe("来源变化时的专家对话", () => {
  it("提问中撤回来源，合并通知并等待核实，旧回答不能先露出", async () => {
    const reply = delayedReply();
    const verified = delayedReply();
    const network = vi
      .fn()
      .mockResolvedValueOnce(sessionReply("初始资料"))
      .mockReturnValueOnce(reply.result)
      .mockReturnValueOnce(verified.result);
    vi.stubGlobal("fetch", network);
    askWhileOpen();
    await screen.findByText("初始资料");
    fireEvent.change(screen.getByLabelText("向专家提问"), { target: { value: "是否应该扩张？" } });
    fireEvent.click(screen.getByText("发送"));
    expect(network).toHaveBeenCalledTimes(2);
    fireEvent(window, new CustomEvent("expert-public-changed", { detail: 4 }));
    fireEvent(window, new Event("focus"));
    fireEvent(window, new CustomEvent("expert-public-changed", { detail: 4 }));
    expect(network).toHaveBeenCalledTimes(2);
    await act(async () => reply.resolve(sessionReply("失效结论，不应出现")));
    expect(screen.queryByText("失效结论，不应出现")).toBeNull();
    expect(network).toHaveBeenCalledTimes(3);
    expect(network.mock.calls.filter(([, init]) => init.body)).toHaveLength(1);
    await act(async () => verified.resolve(sessionReply("依据已变化，请重新询问")));
    expect(screen.getByText("依据已变化，请重新询问")).toBeVisible();
    expect(screen.queryByText("失效结论，不应出现")).toBeNull();
  });

  it("早于提问的读请求即使在回答后才送达也不能覆盖回答", async () => {
    const old = delayedReply();
    const network = vi
      .fn()
      .mockResolvedValueOnce(sessionReply("初始资料"))
      .mockReturnValueOnce(old.result)
      .mockResolvedValueOnce(sessionReply("当前有效答复"));
    vi.stubGlobal("fetch", network);
    askWhileOpen();
    await screen.findByText("初始资料");
    fireEvent(window, new Event("focus"));
    await waitFor(() => expect(network).toHaveBeenCalledTimes(2));
    fireEvent.change(screen.getByLabelText("向专家提问"), { target: { value: "是否应该扩张？" } });
    fireEvent.click(screen.getByText("发送"));
    await screen.findByText("当前有效答复");
    await act(async () => old.resolve(sessionReply("已过期的旧历史")));
    expect(screen.queryByText("已过期的旧历史")).toBeNull();
    expect(screen.getByText("当前有效答复")).toBeVisible();
    expect(network).toHaveBeenCalledTimes(3);
  });

  it("其他专家的通知不妨碍本轮正常作答", async () => {
    const receipt = delayedReply();
    const network = vi
      .fn()
      .mockResolvedValueOnce(sessionReply("初始资料"))
      .mockReturnValueOnce(receipt.result);
    vi.stubGlobal("fetch", network);
    askWhileOpen();
    await screen.findByText("初始资料");
    fireEvent.change(screen.getByLabelText("向专家提问"), { target: { value: "现在的主张是什么？" } });
    fireEvent.click(screen.getByText("发送"));
    fireEvent(window, new CustomEvent("expert-public-changed", { detail: 5 }));
    await act(async () => receipt.resolve(sessionReply("作者仍坚持先小规模验证")));
    expect(screen.getByText("作者仍坚持先小规模验证")).toBeVisible();
    expect(network).toHaveBeenCalledTimes(2);
  });

  it("提交失败且来源变更时仍刷新历史并保留问题，禁止自动补发", async () => {
    const receipt = delayedReply();
    const network = vi
      .fn()
      .mockResolvedValueOnce(sessionReply("初始资料"))
      .mockReturnValueOnce(receipt.result)
      .mockResolvedValueOnce(sessionReply("资料已撤销，没有符合条件的原话"));
    vi.stubGlobal("fetch", network);
    askWhileOpen();
    await screen.findByText("初始资料");
    const question = screen.getByLabelText("向专家提问");
    fireEvent.change(question, { target: { value: "现在的主张是什么？" } });
    fireEvent.click(screen.getByText("发送"));
    fireEvent(window, new CustomEvent("expert-public-changed", { detail: 4 }));
    await act(async () => receipt.resolve({ ok: false, json: async () => Promise.reject(new TypeError()) }));
    expect(await screen.findByText("资料已撤销，没有符合条件的原话")).toBeVisible();
    expect(question).toHaveValue("现在的主张是什么？");
    expect(network).toHaveBeenCalledTimes(3);
    expect(network.mock.calls.filter(([, init]) => init.body)).toHaveLength(1);
  });

  it("撤销后的核对断网，重试只读历史且不展示迟到结论", async () => {
    const reply = delayedReply();
    const network = vi
      .fn()
      .mockResolvedValueOnce(sessionReply("初始资料"))
      .mockReturnValueOnce(reply.result)
      .mockRejectedValueOnce(new TypeError())
      .mockResolvedValueOnce(sessionReply("依据或结论已变化，请重新提问。"));
    vi.stubGlobal("fetch", network);
    askWhileOpen();
    await screen.findByText("初始资料");
    fireEvent.change(screen.getByLabelText("向专家提问"), { target: { value: "是否应该扩张？" } });
    fireEvent.click(screen.getByText("发送"));
    fireEvent(window, new CustomEvent("expert-public-changed", { detail: 4 }));
    await act(async () => reply.resolve(sessionReply("已经失效的回答")));
    const status = await screen.findByRole("alert");
    expect(status).toHaveTextContent("无法读取私人对话");
    expect(screen.queryByText("已经失效的回答")).toBeNull();
    fireEvent.click(screen.getByText("重新加载"));
    expect(await screen.findByText("依据或结论已变化，请重新提问。")).toBeVisible();
    expect(screen.queryByText("已经失效的回答")).toBeNull();
    expect(network.mock.calls.filter(([, init]) => init.body)).toHaveLength(1);
  });
});
