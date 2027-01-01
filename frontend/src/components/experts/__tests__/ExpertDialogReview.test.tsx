import { fireEvent, render, screen, waitFor, act } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import ExpertCreateDialog from "../ExpertCreateDialog";

const { previewSeeds, checkSeed, addAppearances, create, get, push } = vi.hoisted(() => ({
  previewSeeds: vi.fn(),
  checkSeed: vi.fn(),
  addAppearances: vi.fn(),
  create: vi.fn(),
  get: vi.fn(),
  push: vi.fn(),
}));
vi.mock("next/navigation", () => ({ useRouter: () => ({ push }) }));
vi.mock("@/lib/api/expert", () => ({
  expertApi: {
    previewSeeds,
    checkSeed,
    addAppearances,
    create,
    get,
    list: async () => ({
      items: [
        { id: 5, display_name: "甲" },
        { id: 6, display_name: "乙" },
      ],
      total: 2,
    }),
  },
}));
function speaker(episode: number) {
  return {
    episode_id: episode,
    person_id: episode,
    person_name: "李四",
    episode_title: "访谈" + episode,
    podcast_title: "实验室",
    ok: true,
    revision: "revision" + episode,
    confirmed_speech: 1,
    samples: [
      {
        text: "我是李四，来自青木实验室。",
        start_ms: 3000,
        fragment_order: 2,
        source_version: "artifact-" + episode,
      },
    ],
  };
}
const first = { ...speaker(2), aliases: ["小李"] };
const other = speaker(3);

const rows = [first, other];
beforeEach(() => {
  vi.resetAllMocks();
  previewSeeds.mockImplementation(async (seeds: typeof rows) => ({
    previews: rows.filter((row) => seeds.some((s) => s.episode_id === row.episode_id)),
  }));
  addAppearances.mockResolvedValue({ id: 6 });
});
it("切换档案取消旧核验，迟到冲突不影响新选择和提交", async () => {
  render(<ExpertCreateDialog isOpen initialSeeds={rows} onClose={vi.fn()} />);
  fireEvent.click(await screen.findByRole("radio", { name: /关联到已有/ }));
  const picker = screen.getByRole("combobox");
  fireEvent.change(picker, { target: { value: "5" } });
  await screen.findAllByText("核验身份与发言");
  fireEvent.click(screen.getAllByRole("checkbox", { name: /已核对/ })[0]);
  fireEvent.click(screen.getAllByText("留到档案待核对")[1]);
  expect(screen.getByText("补充 1 集")).toBeEnabled();
  fireEvent.click(screen.getByRole("radio", { name: /新建档案/ }));
  fireEvent.click(await screen.findByRole("radio", { name: /关联到已有/ }));
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "5" } });
  const current = await screen.findAllByRole("checkbox", { name: /已核对/ });
  expect(current).toHaveLength(2);
  current.forEach((box) => expect(box).not.toBeChecked());
  expect(screen.queryByText("恢复核对")).toBeNull();
  expect(screen.getByText("补充 2 集")).toBeDisabled();
  let answer!: (result: unknown) => void;
  checkSeed.mockReturnValue(
    new Promise((resolve) => {
      answer = resolve;
    }),
  );
  fireEvent.click(screen.getAllByText("核验身份与发言")[0]);
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "6" } });
  await screen.findAllByText("核验身份与发言");
  expect(checkSeed.mock.calls[0][3].aborted).toBe(true);
  await act(async () => answer({ status: "conflict", reason: "旧目标冲突", revision: first.revision }));
  expect(screen.queryByText("旧目标冲突")).toBeNull();
  screen.getAllByRole("checkbox", { name: /已核对/ }).forEach((box) => fireEvent.click(box));
  fireEvent.click(screen.getByText("补充 2 集"));
  await waitFor(() =>
    expect(addAppearances).toHaveBeenCalledWith(
      6,
      expect.arrayContaining(rows.map((row) => expect.objectContaining({ episode_id: row.episode_id }))),
    ),
  );
});

it("补充目标可原地重试，提交时焦点停留在弹窗", async () => {
  get.mockRejectedValueOnce(new Error("读取目标失败")).mockResolvedValue({ id: 6, display_name: "乙" });
  render(<ExpertCreateDialog isOpen initialSeeds={rows} targetID={6} onClose={vi.fn()} />);
  const retry = await screen.findByText("重试读取目标档案");
  expect(screen.getByText("补充 2 集")).toBeDisabled();
  fireEvent.click(retry);
  await screen.findByText("补充单集 · 乙");
  screen.getAllByRole("checkbox", { name: /已核对/ }).forEach((box) => fireEvent.click(box));
  let finish!: (value: unknown) => void;
  addAppearances.mockReturnValue(
    new Promise((resolve) => {
      finish = resolve;
    }),
  );
  fireEvent.click(screen.getByText("补充 2 集"));
  const dialog = screen.getByRole("dialog");
  expect(document.activeElement).toBe(dialog);
  for (const key of ["Tab", "Enter", " "]) expect(fireEvent.keyDown(dialog, { key })).toBe(false);
  expect(fireEvent.keyDown(dialog, { key: "Tab", shiftKey: true })).toBe(false);
  await act(async () => finish({ id: 6 }));
  expect(addAppearances).toHaveBeenCalledTimes(1);
  expect(push).toHaveBeenCalledWith("/experts/6");
});
it("关闭和移除图标提示用途与节目", async () => {
  render(<ExpertCreateDialog isOpen initialSeeds={rows} onClose={vi.fn()} />);
  expect(screen.getByLabelText("关闭")).toHaveAttribute("data-tooltip", "关闭建档弹窗");
  expect(await screen.findByLabelText("移除访谈2的李四")).toHaveAttribute("data-tooltip", "移除访谈2的李四");
});

it("首建失败保留资料和焦点，可重试一次并打开正确档案", async () => {
  create.mockRejectedValueOnce(new Error("保存超时")).mockResolvedValueOnce({ id: 42 });
  render(<ExpertCreateDialog isOpen initialSeeds={[first]} onClose={vi.fn()} />);
  const name = await screen.findByLabelText("展示名");
  fireEvent.change(name, { target: { value: "人工资料" } });
  fireEvent.click(screen.getByText("用 1 集建立档案"));
  const error = await screen.findByRole("alert");
  expect(error).toHaveFocus();
  expect(name).toHaveValue("人工资料");
  fireEvent.click(screen.getByText("用 1 集建立档案"));
  await waitFor(() => expect(push).toHaveBeenCalledWith("/experts/42"));
  expect(create).toHaveBeenCalledTimes(2);
});
it("切换目标后旧档案迟到不能覆盖，也不能写入已变化目标", async () => {
  let answer!: (value: unknown) => void;
  get
    .mockReturnValueOnce(
      new Promise((resolve) => {
        answer = resolve;
      }),
    )
    .mockResolvedValueOnce({ id: 5, display_name: "甲" });
  const view = render(<ExpertCreateDialog isOpen initialSeeds={rows} targetID={5} onClose={vi.fn()} />);
  view.rerender(<ExpertCreateDialog isOpen initialSeeds={rows} targetID={6} onClose={vi.fn()} />);
  await screen.findByText(/目标档案已变化/);
  await act(async () => answer({ id: 5, display_name: "甲" }));
  expect(screen.queryByText("补充单集 · 甲")).toBeNull();
  expect(screen.getByText("补充 2 集")).toBeDisabled();
  expect(addAppearances).not.toHaveBeenCalled();
});

it("关闭时恢复触发按钮焦点，原话可由键盘访问", async () => {
  const trigger = document.createElement("button");
  document.body.appendChild(trigger);
  trigger.focus();
  const close = vi.fn();
  const view = render(<ExpertCreateDialog isOpen initialSeeds={rows} onClose={close} />);
  const link = (await screen.findAllByRole("link", { name: /回看/ }))[0];
  link.focus();
  expect(link).toHaveFocus();
  fireEvent.keyDown(link, { key: "Escape" });
  expect(close).toHaveBeenCalledOnce();
  view.unmount();
  expect(trigger).toHaveFocus();
  trigger.remove();
});

it("人工排除的出场提供原档案入口，并禁止直接追加", async () => {
  get.mockResolvedValue({ id: 6, display_name: "乙" });
  previewSeeds.mockResolvedValue({ previews: [{ ...first, ok: false, reason: "rejected" }] });
  render(<ExpertCreateDialog isOpen initialSeeds={[first]} targetID={6} onClose={vi.fn()} />);
  const link = await screen.findByRole("link", { name: /原档案/ });
  expect(link).toHaveAttribute("href", "/experts/6");
  expect(screen.getByText(/已人工排除/)).toBeInTheDocument();
  expect(screen.getByRole("button", { name: /补充|保留/ })).toBeDisabled();
});
