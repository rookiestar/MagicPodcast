import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Profiler, StrictMode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import EpisodeCopilotPanel from "../EpisodeCopilotPanel";
import { parseEpisodeRoute } from "@/lib/navigation";
import { episodeCopilotApi } from "@/lib/api/episodeCopilot";
import type { ConsumptionItem } from "@/types/consumption";
import type {
  EpisodeCopilotContextScope,
  EpisodeCopilotStreamEvent,
  EpisodeLibraryEvidence,
  EpisodePeoplePayload,
} from "@/types/episodeCopilot";

const copilotMocks = vi.hoisted(() => ({
  getContext: vi.fn(),
  ask: vi.fn(),
  getPeople: vi.fn(),
  correctName: vi.fn(),
  correctAttribution: vi.fn(),
  correctAppearance: vi.fn(),
  preparePeople: vi.fn(),
  isCancellation: vi.fn(),
  writeText: vi.fn(),
}));

vi.mock("@/lib/api/episodeCopilot", () => ({
  episodeCopilotApi: {
    getContext: copilotMocks.getContext,
    ask: copilotMocks.ask,
    getPeople: copilotMocks.getPeople,
    correctName: copilotMocks.correctName,
    correctAttribution: copilotMocks.correctAttribution,
    correctAppearance: copilotMocks.correctAppearance,
    preparePeople: copilotMocks.preparePeople,
  },
  isEpisodeCopilotCancellation: copilotMocks.isCancellation,
}));

const navigate = vi.fn();
vi.mock("@/lib/navigation", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  navigate: (href: string) => navigate(href),
}));

const item: ConsumptionItem = {
  episode_id: 201,
  podcast_id: 20,
  podcast_title: "测试节目",
  podcast_author: "测试作者",
  podcast_cover_url: "",
  episode_title: "单集助手测试",
  episode_no: "201",
  duration: 2400,
  published_date: "2026-08-10T08:00:00Z",
  show_notes: "",
  original_url: "",
  image_url: "",
  notes: "",
  tags: [],
  queue_state: "focus",
};

const scope: EpisodeCopilotContextScope = {
  episode_id: 201,
  show_notes_available: false,
  transcript_available: false,
  private_note_available: false,
  profiles: [
    {
      id: "balanced",
      model: "m",
      effort: "medium",
      service_tier: "priority",
      service_tier_name: "标准",
      is_default: true,
    },
  ],
  default_profile_id: "balanced",
  index_ready: true,
  people: [
    {
      id: 41,
      display_name: "陈晨",
      aliases: [],
      identity_note: "",
      role: "guest" as const,
      status: "confirmed" as const,
      status_reason: "",
    },
  ],
};

const localHit: EpisodeLibraryEvidence = {
  episode_id: 201,
  episode_title: "本期",
  podcast_title: "测试节目",
  source_version: "artifact-9",
  fragment_order: 3,
  person_id: 41,
  start_ms: 72000,
  published_at: "2025-05-01",
  text: "每次复盘都先听原话。",
};

const otherHit: EpisodeLibraryEvidence = {
  episode_id: 202,
  episode_title: "另一期访谈",
  podcast_title: "测试节目",
  source_version: "artifact-4",
  fragment_order: 7,
  person_id: 41,
  start_ms: 86000,
  published_at: "2025-06-01",
  text: "另一集的关键原话。",
};

const attribution = (episodeId: number, version: string, order: number, text: string) => ({
  id: order,
  person_id: 41,
  display_name: "陈晨",
  source_kind: "transcript",
  source_version: version,
  fragment_order: order,
  speaker_label: "嘉宾",
  start_ms: 60000 + order * 1000,
  text,
  status: "confirmed",
  user_confirmed: true,
});

const factsFor202 = (): EpisodePeoplePayload => ({
  episode_id: 202,
  source_version: "artifact-4",
  index_ready: true,
  people: scope.people!,
  attributions: [
    attribution(202, "artifact-4", 5, "前一邻段的发言。"),
    {
      ...attribution(202, "artifact-4", 6, "前邻段的发言。"),
      speaker_label: "第 1 段 · Speaker 2",
      reading_speaker: "Speaker 2",
      display_name: "未核对姓名",
      person_id: null,
      status: "pending",
      user_confirmed: false,
    },
    attribution(202, "artifact-4", 7, "另一集的关键原话。"),
    attribution(202, "artifact-4", 8, "后邻段的发言。"),
    attribution(202, "artifact-4", 9, "后一邻段的发言。"),
  ],
});

const appendixFor = (evidence: EpisodeLibraryEvidence[]) =>
  evidence
    .map(
      (entry, index) =>
        `- [库内 S${index + 1}] 单集 ${entry.episode_id} · ${entry.published_at} · 片段 ${entry.fragment_order} · 版本 ${entry.source_version} · 标题 ${entry.podcast_title} / ${entry.episode_title}\n`,
    )
    .join("");

let emitEvent: ((event: EpisodeCopilotStreamEvent) => void) | null = null;
let releaseAsk: (() => void) | null = null;

describe("cross-episode reading keeps the original question alive", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    emitEvent = null;
    releaseAsk = null;
    copilotMocks.isCancellation.mockReturnValue(false);
    copilotMocks.getContext.mockResolvedValue(scope);
    copilotMocks.ask.mockImplementation(
      async (
        _id: number,
        _request: unknown,
        onEvent: (event: EpisodeCopilotStreamEvent) => void,
      ) => {
        emitEvent = onEvent;
        await new Promise<void>((resolve) => {
          releaseAsk = resolve;
        });
      },
    );
  });

  async function submit(question: string, evidence: EpisodeLibraryEvidence[]) {
    const input = await screen.findByRole("textbox", { name: "向单集助手提问" });
    fireEvent.change(input, { target: { value: question } });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await waitFor(() => expect(emitEvent).not.toBeNull());
    return emitEvent!;
  }

  it("reads another episode's quote mid-generation and finishes the same answer afterwards", async () => {
    const onOpenSourceEpisode = vi.fn();
    copilotMocks.getPeople.mockImplementation(async (episodeId: number) => {
      if (episodeId === 202) return factsFor202();
      return {
        episode_id: 201,
        source_version: "artifact-9",
        index_ready: true,
        people: scope.people!,
        attributions: [attribution(201, "artifact-9", 3, localHit.text)],
      };
    });
    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} onOpenSourceEpisode={onOpenSourceEpisode} />
      </StrictMode>,
    );
    const onEvent = await submit("对比两期的复盘方式？", [otherHit]);
    const base = { transcript_used: true, private_note_included: false };
    await act(async () => {
      onEvent({ ...base, type: "library_evidence", semantic_status: "ready", evidence: [otherHit] });
      onEvent({ ...base, type: "answer_delta", message: "两期分别是：\n\n" });
    });
    // The answer is still streaming when the reader opens the other episode's quote.
    fireEvent.click(screen.getByRole("button", { name: /打开来源 .* 另一期访谈/ }));

    const dialog = await screen.findByRole("dialog", { name: /阅读另一集原话：另一期访谈/ });
    expect(dialog).toHaveAttribute("data-source-version", "artifact-4");
    const target = within_(dialog).getByText("另一集的关键原话。").closest("[data-reading-target]");
    expect(target).not.toBeNull();
    expect(screen.getByText(/引用片段/)).toBeInTheDocument();
    expect(screen.getAllByText(/邻段/).length).toBeGreaterThan(0);
    expect(dialog).toHaveTextContent("引用片段 · 陈晨");
    expect(dialog).toHaveTextContent("邻段 · Speaker 2");
    expect(dialog).not.toHaveTextContent(/第 1 段|未核对姓名/);
    // No route change happened while the answer is still generating.
    expect(navigate).not.toHaveBeenCalled();
    expect(onOpenSourceEpisode).not.toHaveBeenCalled();

    // The same answer keeps streaming underneath and completes.
    await act(async () => {
      onEvent({ ...base, type: "answer_delta", message: "第一期强调复盘，第二期强调外访。 [库内 S1]" });
    });
    expect(screen.getByText(/第一期强调复盘/)).toBeInTheDocument();
    await act(async () => {
      onEvent({
        ...base,
        type: "answer_delta",
        message: `\n\n## 模拟说明\n\n## 库内来源\n\n${appendixFor([otherHit])}`,
      });
      onEvent({ ...base, type: "complete", message: "" });
    });
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /重新生成/ })).toBeInTheDocument(),
    );
    // The question was submitted exactly once.
    expect(copilotMocks.ask).toHaveBeenCalledTimes(1);

    // Closing the reading area returns to the finished answer untouched.
    fireEvent.click(screen.getByRole("button", { name: "关闭跨集原话阅读" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByText(/第一期强调复盘/)).toBeInTheDocument();
  });

  it("keeps same-episode citations jumping in place", async () => {
    const onOpenEpisodeMaterial = vi.fn();
    copilotMocks.getPeople.mockResolvedValue({
      episode_id: 201,
      source_version: "artifact-9",
      index_ready: true,
      people: scope.people!,
      attributions: [attribution(201, "artifact-9", 3, localHit.text)],
    });
    render(
      <StrictMode>
        <EpisodeCopilotPanel
          item={item}
          routeState={parseEpisodeRoute("/inbox/episodes/201?assistant=1")}
          onOpenEpisodeMaterial={onOpenEpisodeMaterial}
        />
      </StrictMode>,
    );
    const onEvent = await submit("如何复盘？", [localHit]);
    const base = { transcript_used: true, private_note_included: false };
    await act(async () => {
      onEvent({ ...base, type: "library_evidence", semantic_status: "ready", evidence: [localHit] });
      onEvent({ ...base, type: "answer_delta", message: "他会先听录音。 [库内 S1]" });
      onEvent({
        ...base,
        type: "answer_delta",
        message: `\n\n## 模拟说明\n\n## 库内来源\n\n${appendixFor([localHit])}`,
      });
      onEvent({ ...base, type: "complete", message: "" });
    });
    await screen.findByRole("button", { name: /重新生成/ });
    fireEvent.click(screen.getByRole("button", { name: /打开来源 .* 本期/ }));
    await waitFor(() =>
      expect(onOpenEpisodeMaterial).toHaveBeenCalledWith("transcript", {
        sourceVersion: "artifact-9",
        fragmentOrder: 3,
      }),
    );
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(navigate).not.toHaveBeenCalled();
  });

  it("replaces the reading area on a quick second click and closes on Escape", async () => {
    copilotMocks.getPeople.mockResolvedValue(factsFor202());
    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    const onEvent = await submit("那次外访？", [otherHit]);
    const base = { transcript_used: true, private_note_included: false };
    await act(async () => {
      onEvent({ ...base, type: "library_evidence", semantic_status: "ready", evidence: [otherHit] });
    });
    const buttons = screen.getAllByRole("button", { name: /打开来源 .* 另一期访谈/ });
    fireEvent.click(buttons[0]);
    const dialog = await screen.findByRole("dialog");
    expect(dialog.getAttribute("data-source-version")).toBe("artifact-4");
    // A second click (same panel, another target) re-opens the reading area
    // without leaving a stale copy behind.
    fireEvent.click(buttons[0]);
    await screen.findByRole("dialog");
    expect(screen.getAllByRole("dialog").length).toBe(1);
    fireEvent.keyDown(document, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await act(async () => {
      releaseAsk!();
    });
  });

  it("refreshes a speaker correction dispatched as soon as the reader opens", async () => {
    copilotMocks.getPeople.mockResolvedValue(factsFor202());
    const updated = factsFor202();
    updated.attributions[1].reading_speaker = "Speaker 5";
    let sent = false;
    // Dispatch after layout, before the first passive effects of the open dialog.
    const onRender = () => {
      if (sent || !screen.queryByRole("dialog")) return;
      sent = true;
      copilotMocks.getPeople.mockResolvedValue(updated);
      window.dispatchEvent(new CustomEvent("episode-people-changed", { detail: 202 }));
    };
    render(
      <Profiler id="reader" onRender={onRender}>
        <EpisodeCopilotPanel item={item} />
      </Profiler>,
    );
    const onEvent = await submit("那次外访？", [otherHit]);
    const base = { transcript_used: true, private_note_included: false };
    await act(async () => {
      onEvent({ ...base, type: "library_evidence", semantic_status: "ready", evidence: [otherHit] });
    });
    fireEvent.click(screen.getByRole("button", { name: /打开来源 .* 另一期访谈/ }));
    await waitFor(() => expect(screen.getByRole("dialog")).toHaveTextContent("邻段 · Speaker 5"));
    expect(screen.getByRole("dialog")).not.toHaveTextContent("邻段 · Speaker 2");
    await act(async () => {
      releaseAsk!();
    });
  });

  it("closes the reading area when the cited version is replaced", async () => {
    copilotMocks.getPeople.mockResolvedValue(factsFor202());
    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    const onEvent = await submit("那次外访？", [otherHit]);
    const base = { transcript_used: true, private_note_included: false };
    await act(async () => {
      onEvent({ ...base, type: "library_evidence", semantic_status: "ready", evidence: [otherHit] });
    });
    fireEvent.click(screen.getByRole("button", { name: /打开来源 .* 另一期访谈/ }));
    await screen.findByRole("dialog");
    const updated = factsFor202();
    updated.attributions[1].reading_speaker = "Speaker 5";
    copilotMocks.getPeople.mockResolvedValue(updated);
    await act(async () => {
      window.dispatchEvent(new CustomEvent("episode-people-changed", { detail: 202 }));
    });
    await waitFor(() => expect(screen.getByRole("dialog")).toHaveTextContent("邻段 · Speaker 5"));
    expect(screen.getByRole("dialog")).not.toHaveTextContent("邻段 · Speaker 2");
    // The cited episode re-publishes a new version while the reader reads.
    copilotMocks.getPeople.mockResolvedValue({
      ...factsFor202(),
      source_version: "artifact-5",
    });
    await act(async () => {
      window.dispatchEvent(new CustomEvent("episode-people-changed", { detail: 202 }));
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(await screen.findByText(/已关闭跨集阅读/)).toBeInTheDocument();
    await act(async () => {
      releaseAsk!();
    });
  });

  it("closes the reading area when the cited fragment is reassigned to someone else", async () => {
    copilotMocks.getPeople.mockResolvedValue(factsFor202());
    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    const onEvent = await submit("那次外访？", [otherHit]);
    const base = { transcript_used: true, private_note_included: false };
    await act(async () => {
      onEvent({ ...base, type: "library_evidence", semantic_status: "ready", evidence: [otherHit] });
    });
    fireEvent.click(screen.getByRole("button", { name: /打开来源 .* 另一期访谈/ }));
    await screen.findByRole("dialog");
    // Same version and fragment, still confirmed, but now another person's.
    const reassigned = factsFor202();
    reassigned.attributions = reassigned.attributions.map((fact) =>
      fact.fragment_order === 7 ? { ...fact, person_id: 42, display_name: "王五" } : fact,
    );
    copilotMocks.getPeople.mockResolvedValue(reassigned);
    await act(async () => {
      window.dispatchEvent(new CustomEvent("episode-people-changed", { detail: 202 }));
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await act(async () => {
      releaseAsk!();
    });
  });
});

function within_(element: HTMLElement) {
  // Local helper: testing-library's within re-export avoids clashing names.
  return {
    getByText(text: string) {
      const nodes = [...element.querySelectorAll("*")].filter(
        (node) => node.textContent === text && node.children.length === 0,
      );
      if (!nodes.length) throw new Error("text not found in dialog: " + text);
      return nodes[0];
    },
  };
}
