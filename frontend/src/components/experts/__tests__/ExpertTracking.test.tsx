import { act,fireEvent, render, screen, waitFor } from "@testing-library/react";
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
  it("暂停时也响应本档案纠错，移除旧原文和确认入口", async()=>{
    const entry = {id:12,revision:4,episode_id:14,title:"孤岛访谈",podcast:"群岛",status:"review",name:"林宁",fragments:1,
      samples:[{fragment_order:1,source_version:"artifact-5",start_ms:5600,text:"今天只讨论一个问题。"}]}
    const before={paused:true,checked:1,total:1,missing:0,requests:0,extractions:0,allowance:0,items:[entry]}
    get.mockReset().mockResolvedValueOnce(before).mockResolvedValue({...before,items:[{...entry,status:"conflict",reason:"档案参照已变化",samples:[]}]})
    render(<SWRConfig value={{provider:()=>new Map()}}><ExpertTracking expertId={5} onChange={vi.fn()}/></SWRConfig>)
    expect(await screen.findByText(/今天只讨论一个问题/)).toBeInTheDocument()
    act(()=>{window.dispatchEvent(new CustomEvent("expert-public-changed",{detail:8}))})
    expect(get).toHaveBeenCalledTimes(1)
    act(()=>{window.dispatchEvent(new CustomEvent("expert-public-changed",{detail:5}))})
    expect(await screen.findByText(/档案参照已变化/)).toBeInTheDocument()
    expect(screen.queryByText(/今天只讨论一个问题/)).toBeNull()
    expect(screen.queryByRole("checkbox")).toBeNull()
  })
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
