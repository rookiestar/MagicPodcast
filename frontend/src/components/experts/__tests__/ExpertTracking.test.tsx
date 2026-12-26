import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { SWRConfig } from "swr";
import { describe, expect, it, vi } from "vitest";

import { ExpertTracking } from "../ExpertTracking";

const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }));
vi.mock("@/lib/api/client", () => ({
  api: { get, post },
  handleResponse: (data: unknown) => data,
  inlineApiErrorConfig: {},
}));

describe("专家追踪", () => {
  it("只可批量确认可核对的发言，保留试听位置、版本与冲突入口", async () => {
    const onChange = vi.fn();
    const item = {
      id: 1, revision: 3, episode_id: 31, artifact_id: 61, title: "第一集", podcast: "访谈",
      status: "review", name: "林林", speaker: "A", fragments: 5,
      reason: "本期嘉宾", warning: "核对同名",
      samples: [{ fragment_order: 3, source_version: "artifact-61", start_ms: 35000, text: "本人发言" }],
    };
    const result = { paused: false, checked: 3, total: 3, missing: 2, requests: 1, extractions: 1, allowance: 1,
      items: [item, { ...item, id: 2, episode_id: 32, title: "第二集" },
        { ...item, id: 3, episode_id: 33, title: "冲突集", status: "conflict" }] };
    get.mockResolvedValue(result);
    post.mockResolvedValue({ ...result, items: [{ ...item, status: "confirmed" }] });
    render(
      <SWRConfig value={{ provider: () => new Map() }}>
        <ExpertTracking expertId={5} onChange={onChange} />
      </SWRConfig>,
    );
    await screen.findByText("需单独核对");
    expect(screen.getByText(/去单集核对/).getAttribute("href")).toContain("/episodes/33");
    const choices = screen.getAllByRole("checkbox");
    expect(choices).toHaveLength(2);
    fireEvent.click(screen.getAllByText("试听")[0]);
    expect(screen.getByLabelText("试听 0:35").getAttribute("src")).toBe("/api/v1/artifact-sets/61/audio#t=35");
    choices.forEach((choice) => fireEvent.click(choice));
    fireEvent.click(screen.getByText(/确认所选 2 集.*10 段发言/));
    await waitFor(() => expect(onChange).toHaveBeenCalledOnce());
    expect(post).toHaveBeenCalledWith("/api/v1/experts/5/tracking", {
      action: "confirm", items: [{ id: 1, revision: 3 }, { id: 2, revision: 3 }],
    }, {});
    fireEvent.click(screen.getByText(/查看已处理/));
    expect(screen.getByText("用户确认")).toBeTruthy();
    expect(screen.getByText("撤销收录")).toBeTruthy();
  });
});
