import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { CompletionUndoProvider, useCompletionUndo } from "@/components/inbox/CompletionUndoProvider";
import { toast, ToastNotices, ToastProvider } from "../toast";

afterEach(() => vi.useRealTimers());

function NotifyButton() {
  const { recordQueueChange } = useCompletionUndo();

  return (
    <button type="button" onClick={() => {
      recordQueueChange({ episode_id: 1, episode_title: "测试单集" }, {
        token: "test-undo",
        expires_at: new Date(Date.now() + 5000).toISOString(),
      });
      toast.success("清单已刷新");
      toast.error("同步失败");
    }}>显示提示</button>
  );
}

it("dismisses same-time notices independently while keeping Done undo available", () => {
  vi.useFakeTimers();
  render(
    <ToastProvider>
      <CompletionUndoProvider additionalNotices={<ToastNotices />}>
        <NotifyButton />
      </CompletionUndoProvider>
    </ToastProvider>,
  );

  fireEvent.click(screen.getByRole("button", { name: "显示提示" }));
  const notices = screen.getByRole("complementary", { name: "操作提示" });
  const completion = screen.getByRole("complementary", { name: "完成提示" });
  expect(within(notices).getByRole("status")).toHaveTextContent("清单已刷新");
  expect(within(notices).getByRole("alert")).toHaveTextContent("同步失败");

  fireEvent.click(within(notices).getByRole("button", { name: "关闭提示：清单已刷新" }));
  expect(within(notices).queryByRole("status")).not.toBeInTheDocument();
  expect(within(notices).getByRole("alert")).toBeVisible();
  expect(within(completion).getByRole("button", { name: "撤销完成 测试单集" })).toBeEnabled();

  act(() => vi.advanceTimersByTime(4999));
  expect(notices).toBeVisible();
  expect(completion).toBeVisible();
  act(() => vi.advanceTimersByTime(1));
  expect(notices).not.toBeInTheDocument();
  expect(completion).not.toBeInTheDocument();
});
