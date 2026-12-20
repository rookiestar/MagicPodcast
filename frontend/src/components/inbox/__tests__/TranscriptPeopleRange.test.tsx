import { episodeCopilotApi } from "@/lib/api/episodeCopilot";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { EpisodePeoplePayload } from "@/types/episodeCopilot";

import { empty, proposal } from "./fixtures/TranscriptPeople";
import TranscriptAudioPlayer from "../TranscriptAudioPlayer";
vi.mock("@/lib/api/expert", () => ({
  expertApi: {
    list: vi.fn().mockResolvedValue({ items: [], total: 0 }),
    previewSeeds: vi.fn().mockResolvedValue({ previews: [] }),
    create: vi.fn(),
    get: vi.fn(),
    update: vi.fn(),
    setStatus: vi.fn(),
    addAppearances: vi.fn(),
    removeAppearance: vi.fn(),
    mergePreview: vi.fn(),
    merge: vi.fn(),
    splitPreview: vi.fn(),
    split: vi.fn(),
    operations: vi.fn().mockResolvedValue({ operations: [] }),
    undoPreview: vi.fn(),
    undo: vi.fn(),
    delete: vi.fn(),
    byPerson: vi.fn().mockResolvedValue(null),
  },
}));


vi.mock("@/lib/api/episodeCopilot", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api/episodeCopilot")>()),
  episodeCopilotApi: {
    getPeople: vi.fn(),
    preparePeople: vi.fn(),
    peopleDrafts: vi.fn(),
    reviewPeople: vi.fn(),
    manualPerson: vi.fn(),
  },
}));
beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(empty);
  vi.mocked(episodeCopilotApi.peopleDrafts).mockResolvedValue([]);
  vi.mocked(episodeCopilotApi.preparePeople).mockResolvedValue(proposal);
});

describe("长范围吸顶与收起", () => {
  // 145 段的真实长列表滚动/吸顶由浏览器验收覆盖（Issue #445 Testing Decisions）；
  // 这里用较小的多段列表验证同一组行为断言，保证 CI 机器上的稳定耗时。
  const longSegments = [
    ...Array.from({ length: 45 }, (_, i) => ({
      order: i + 1,
      speaker: "Speaker 1",
      start_ms: i * 15000,
      text: `第 ${i + 1} 段：这一段发言来自第一位说话人，用来构造需要滚动核对的长列表场景，文本足够长以检查换行与遮挡表现。`,
    })),
    ...Array.from({ length: 5 }, (_, i) => ({
      order: 46 + i,
      speaker: "Speaker 2",
      start_ms: 675000 + i * 15000,
      text: `第 ${46 + i} 段：第二位说话人的补充发言，用于验证收起后可以继续核对后续人物。`,
    })),
  ];
  function relationPayload(): EpisodePeoplePayload {
    const relation = (id: string, name: string) => ({
      version: 1, state: "inferred", reason: "请核对对应关系",
      candidates: [{ id, display_name: name, role: "host", status: "confirmed", identity_note: "", level: "inferred", reason: "名单匹配", evidence_locator: "{}", evidence: [], counter_evidence: [] }],
    });
    return { ...proposal, draft: { ...proposal.draft!, matches: [
      { key: "speaker:Speaker 1", display_name: "小林", role: "host", speaker_label: "Speaker 1",
        orders: longSegments.filter(s => s.speaker === "Speaker 1").map(s => s.order),
        selected: true, uncertain: false, choice: "person:0", relation: relation("person:0", "小林") },
      { key: "speaker:Speaker 2", display_name: "Speaker 2", role: "guest", speaker_label: "Speaker 2",
        orders: [46, 47, 48, 49, 50], selected: false, uncertain: false, choice: "", relation: relation("person:1", "小周") },
    ] } };
  }
  function LongPlayer() {
    return (
      <TranscriptAudioPlayer
        episodeId={7}
        artifactSetId={8}
        segments={longSegments}
        mediaAvailable={false}
        playbackRate={1}
        onPlaybackRateChange={() => {}}
      />
    );
  }
  async function openRelationPanel() {
    vi.mocked(episodeCopilotApi.getPeople).mockResolvedValue(relationPayload());
    render(<LongPlayer />);
    fireEvent.click(await screen.findByRole("button", { name: "继续核对" }));
  }
  function rangeDetails(region: HTMLElement) {
    return within(region).getByText(/^调整范围 ·/).closest("details")!;
  }
  function rangeBar(region: HTMLElement) {
    return within(region).getByRole("button", { name: "收起范围" }).closest("div")!;
  }

  it("shows the sticky identity bar when expanded and collapses in one click", async () => {
    await openRelationPanel();
    const region = screen.getByRole("region", { name: "核对 Speaker 1" });
    fireEvent.click(within(region).getByText(/^调整范围 ·/));
    expect(rangeDetails(region)).toHaveAttribute("open");
    expect(rangeBar(region).textContent).toContain("Speaker 1→小林");
    expect(within(rangeBar(region)).getByText("已选 45 / 45 段")).toBeVisible();
    fireEvent.click(within(region).getByRole("button", { name: "收起范围" }));
    expect(rangeDetails(region)).not.toHaveAttribute("open");
    expect(within(region).getByText(/^调整范围 ·/)).toBeVisible();
  }, 30000);

  it("keeps edits and unsaved state across collapse and re-expand without write requests", async () => {
    await openRelationPanel();
    const region = screen.getByRole("region", { name: "核对 Speaker 1" });
    fireEvent.click(within(region).getByText(/^调整范围 ·/));
    fireEvent.click(within(region).getByRole("button", { name: "更换人物" }));
    fireEvent.change(within(region).getByRole("textbox", { name: "Speaker 1 姓名" }), { target: { value: "林老师" } });
    fireEvent.click(within(region).getByRole("checkbox", { name: "选择片段 3" }));
    expect(within(region).getByText("已选 44 / 45 段")).toBeVisible();
    fireEvent.click(within(region).getByRole("button", { name: "收起范围" }));
    expect(rangeDetails(region)).not.toHaveAttribute("open");
    expect(episodeCopilotApi.reviewPeople).not.toHaveBeenCalled();
    expect(episodeCopilotApi.manualPerson).not.toHaveBeenCalled();
    expect(episodeCopilotApi.preparePeople).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "保存草稿" })).toBeEnabled();
    expect(screen.getByText("修改尚未保存")).toBeVisible();
    fireEvent.click(within(region).getByText(/^调整范围 ·/));
    expect(within(region).getByRole("textbox", { name: "Speaker 1 姓名" })).toHaveValue("林老师");
    expect(within(region).getByRole("checkbox", { name: "选择片段 3" })).not.toBeChecked();
    expect(within(region).getByText("已选 44 / 45 段")).toBeVisible();
  }, 30000);

  it("returns focus to the range summary after collapsing and supports re-expand", async () => {
    await openRelationPanel();
    const region = screen.getByRole("region", { name: "核对 Speaker 1" });
    const summary = within(region).getByText(/^调整范围 ·/);
    fireEvent.click(summary);
    fireEvent.click(within(region).getByRole("button", { name: "收起范围" }));
    expect(summary).toHaveFocus();
    fireEvent.click(summary);
    expect(rangeDetails(region)).toHaveAttribute("open");
  }, 30000);

  it("collapses one expanded group without touching another group's state", async () => {
    await openRelationPanel();
    const first = screen.getByRole("region", { name: "核对 Speaker 1" });
    const second = screen.getByRole("region", { name: "核对 Speaker 2" });
    fireEvent.click(within(first).getByText(/^调整范围 ·/));
    fireEvent.click(within(second).getByText(/^调整范围 ·/));
    expect(rangeDetails(second)).toHaveAttribute("open");
    expect(rangeBar(second).textContent).toContain("Speaker 2→未匹配");
    expect(within(rangeBar(second)).getByText("已选 5 / 5 段")).toBeVisible();
    fireEvent.click(within(first).getByRole("button", { name: "收起范围" }));
    expect(rangeDetails(first)).not.toHaveAttribute("open");
    expect(rangeDetails(second)).toHaveAttribute("open");
    expect(within(second).getByRole("button", { name: "收起范围" })).toBeVisible();
  }, 30000);
});
