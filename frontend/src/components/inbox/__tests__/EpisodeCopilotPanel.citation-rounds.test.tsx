import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { StrictMode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import EpisodeCopilotPanel from "../EpisodeCopilotPanel";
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

vi.mock("@/lib/navigation", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  navigate: vi.fn(),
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

const hit201: EpisodeLibraryEvidence = {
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

const hit202: EpisodeLibraryEvidence = {
  episode_id: 202,
  episode_title: "另一集",
  podcast_title: "测试节目",
  source_version: "artifact-4",
  fragment_order: 7,
  person_id: 41,
  start_ms: 8000,
  published_at: "2025-06-01",
  text: "另一集的独立原话。",
};

const factsFor = (
  episodeId: number,
  sourceVersion: string,
  attributions: EpisodePeoplePayload["attributions"],
): EpisodePeoplePayload => ({
  episode_id: episodeId,
  source_version: sourceVersion,
  index_ready: true,
  people: scope.people!,
  attributions,
});

const fact = (episodeId: number, version: string, order: number) => ({
  id: order,
  person_id: 41,
  display_name: "陈晨",
  source_kind: "transcript",
  source_version: version,
  fragment_order: order,
  speaker_label: "嘉宾",
  start_ms: 1000 * order,
  text: `片段 ${order} 的内容。`,
  status: "confirmed",
  user_confirmed: true,
});

/** One in-flight ask at a time; events fire while the request is still active. */
let emitEvent: ((event: EpisodeCopilotStreamEvent) => void) | null = null;
let releaseAsk: (() => void) | null = null;

beforeEach(() => {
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

/** Submit one persona question and drive its whole lifecycle through mock events. */
async function askAndComplete(
  question: string,
  evidence: EpisodeLibraryEvidence[],
  answerText: string,
) {
  const input = await screen.findByRole("textbox", { name: "向单集助手提问" });
  fireEvent.change(input, { target: { value: question } });
  fireEvent.click(screen.getByRole("button", { name: "提问" }));
  await waitFor(() => expect(emitEvent).not.toBeNull());
  const onEvent = emitEvent!;
  const base = { transcript_used: true, private_note_included: false };
  const appendix = evidence
    .map(
      (entry, index) =>
        `- [库内 S${index + 1}] 单集 ${entry.episode_id} · ${entry.published_at} · 片段 ${entry.fragment_order} · 版本 ${entry.source_version} · 标题 ${entry.podcast_title} / ${entry.episode_title}\n`,
    )
    .join("");
  await act(async () => {
    onEvent({ ...base, type: "library_evidence", semantic_status: "ready", evidence });
    onEvent({ ...base, type: "answer_delta", message: answerText });
    onEvent({
      ...base,
      type: "answer_delta",
      message: "\n\n## 模拟说明\n\n## 库内来源\n\n" + appendix,
    });
    onEvent({ ...base, type: "complete", message: "" });
  });
  await screen.findByText(new RegExp(answerText.slice(4, 12).replace(/[.*+?${}()|[\]\\]/g, "\\$&")));
  await act(async () => {
    releaseAsk!();
  });
  emitEvent = null;
  releaseAsk = null;
}

describe("late citation checks keep independent rounds intact", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    copilotMocks.isCancellation.mockReturnValue(false);
    copilotMocks.getContext.mockResolvedValue(scope);
    copilotMocks.writeText?.mockResolvedValue(undefined);
  });

  it("does not clear the second answer when the first round's source check returns late", async () => {
    let releaseFirstCheck: ((value: EpisodePeoplePayload) => void) | undefined;
    copilotMocks.getPeople.mockImplementationOnce(
      () =>
        new Promise<EpisodePeoplePayload>((resolve) => {
          releaseFirstCheck = resolve;
        }),
    );
    copilotMocks.getPeople.mockResolvedValue(factsFor(202, "artifact-4", [fact(202, "artifact-4", 7)]));

    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    await askAndComplete("第一问：如何复盘？", [hit201], "第一答：他会先听录音。 [库内 S1]");
    const firstAnswer = screen.getByText(/他会先听录音/);

    // Click the first round's citation, but hold the verification response.
    fireEvent.click(screen.getAllByRole("button", { name: /打开来源 .* 本期/ })[0]);

    // Ask an independent second question answered from another episode.
    await askAndComplete("第二问：那次外访？", [hit202], "第二答：另一集的独立回答。 [库内 S1]");
    const secondAnswer = screen.getByText(/另一集的独立回答/);
    expect(firstAnswer).not.toBeInTheDocument(); // archived above the second turn

    // The first round's check now reports a changed version.
    await act(async () => {
      releaseFirstCheck!(factsFor(201, "artifact-10", [fact(201, "artifact-10", 3)]));
    });

    // The independent second answer, its evidence and reading position survive.
    expect(screen.getByText(/另一集的独立回答/)).toBe(secondAnswer);
    expect(screen.getByRole("button", { name: /打开来源 .* 另一集/ })).toBeInTheDocument();
    expect(screen.getByText("第二问：那次外访？")).toBeInTheDocument();
    // The archived first turn is withdrawn and the reader learns why.
    expect(screen.queryByText(/他会先听录音/)).not.toBeInTheDocument();
    expect(await screen.findByText(/该出处已更新/)).toBeInTheDocument();
    // The second round did not turn into a failure.
    expect(screen.queryByRole("button", { name: /重试/ })).not.toBeInTheDocument();
  });

  it("ignores a late successful navigation for a round that has moved on", async () => {
    const onOpenSourceEpisode = vi.fn();
    let releaseFirstCheck: ((value: EpisodePeoplePayload) => void) | undefined;
    copilotMocks.getPeople.mockImplementationOnce(
      () =>
        new Promise<EpisodePeoplePayload>((resolve) => {
          releaseFirstCheck = resolve;
        }),
    );
    copilotMocks.getPeople.mockResolvedValue(factsFor(202, "artifact-4", [fact(202, "artifact-4", 7)]));

    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} onOpenSourceEpisode={onOpenSourceEpisode} />
      </StrictMode>,
    );
    await askAndComplete("第一问：如何复盘？", [hit201], "第一答：他会先听录音。 [库内 S1]");
    fireEvent.click(screen.getAllByRole("button", { name: /打开来源 .* 本期/ })[0]);
    await askAndComplete("第二问：那次外访？", [hit202], "第二答：另一集的独立回答。 [库内 S1]");
    await act(async () => {
      releaseFirstCheck!(factsFor(201, "artifact-9", [fact(201, "artifact-9", 3)]));
    });
    // The stale success must not move the reader away from the new round.
    expect(onOpenSourceEpisode).not.toHaveBeenCalled();
  });

  it("still withdraws the current round when it really reuses the dead source", async () => {
    let releaseFirstCheck: ((value: EpisodePeoplePayload) => void) | undefined;
    copilotMocks.getPeople.mockImplementationOnce(
      () =>
        new Promise<EpisodePeoplePayload>((resolve) => {
          releaseFirstCheck = resolve;
        }),
    );
    copilotMocks.getPeople.mockResolvedValue(factsFor(202, "artifact-4", [fact(202, "artifact-4", 7)]));

    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    await askAndComplete("第一问：如何复盘？", [hit201], "第一答：他会先听录音。 [库内 S1]");
    fireEvent.click(screen.getAllByRole("button", { name: /打开来源 .* 本期/ })[0]);
    // The second round cites the SAME episode, version and fragment.
    await askAndComplete("第二问：再次复盘？", [hit201], "第二答：仍引用同一段。 [库内 S1]");
    await act(async () => {
      releaseFirstCheck!(factsFor(201, "artifact-10", [fact(201, "artifact-10", 3)]));
    });
    expect(await screen.findByText(/引用的发言已更新/)).toBeInTheDocument();
    expect(screen.queryByText(/仍引用同一段/)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /重试/ })).toBeInTheDocument();
  });

  it("keeps a new valid version of the same fragment when only the old one died", async () => {
    let releaseFirstCheck: ((value: EpisodePeoplePayload) => void) | undefined;
    copilotMocks.getPeople.mockImplementationOnce(
      () =>
        new Promise<EpisodePeoplePayload>((resolve) => {
          releaseFirstCheck = resolve;
        }),
    );
    copilotMocks.getPeople.mockResolvedValue(factsFor(202, "artifact-4", [fact(202, "artifact-4", 7)]));

    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    const revised: EpisodeLibraryEvidence = { ...hit201, source_version: "artifact-10" };
    await askAndComplete("第一问：如何复盘？", [hit201], "第一答：他会先听录音。 [库内 S1]");
    fireEvent.click(screen.getAllByRole("button", { name: /打开来源 .* 本期/ })[0]);
    await askAndComplete("第二问：修订后怎么看？", [revised], "第二答：引用的是新版本。 [库内 S1]");
    await act(async () => {
      releaseFirstCheck!(factsFor(201, "artifact-10", [fact(201, "artifact-10", 3)]));
    });
    // Same fragment order, but the current round cites the new version: keep it.
    expect(screen.getByText(/引用的是新版本/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /打开来源 .* 本期/ })).toBeInTheDocument();
  });

  it("keeps an answer whose body never cited a dead appendix source", async () => {
    let releaseCheck: ((value: EpisodePeoplePayload) => void) | undefined;
    // The clicked hit sits at evidence index 2 (S2) and its attribution died.
    const uncited = { ...hit202, episode_id: 203, source_version: "artifact-2", fragment_order: 9, text: "另一条检索到但未被正文引用的原话。" };
    copilotMocks.getPeople.mockImplementationOnce(
      () =>
        new Promise<EpisodePeoplePayload>((resolve) => {
          releaseCheck = resolve;
        }),
    );
    copilotMocks.getPeople.mockResolvedValue(factsFor(203, "artifact-3", [fact(203, "artifact-3", 9)]));
    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    // The body cites S1 only; the appendix also lists the uncited S2 hit.
    await askAndComplete("问：怎么复盘？", [hit201, uncited], "答：他会先听录音。 [库内 S1]");
    const chip = screen.getAllByRole("button", { name: /打开来源 .* 另一集/ })[0];
    fireEvent.click(chip);
    await act(async () => {
      releaseCheck!(factsFor(203, "artifact-9-replaced", [fact(203, "artifact-9-replaced", 9)]));
    });
    // The body never depended on the dead hit: it stays readable.
    expect(screen.getByText(/他会先听录音/)).toBeInTheDocument();
    expect(screen.getByText(/该出处已更新/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /重试/ })).not.toBeInTheDocument();
  });

  it("announces examined-versus-selected candidates only when truncated", async () => {
    copilotMocks.getPeople.mockResolvedValue(factsFor(202, "artifact-4", [fact(202, "artifact-4", 7)]));
    const hitExtra = { ...hit201, fragment_order: 5, text: "另一条候选原话。" };
    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    // 3 examined, 2 selected: the notice names the real numbers.
    const input = await screen.findByRole("textbox", { name: "向单集助手提问" });
    fireEvent.change(input, { target: { value: "问：怎么复盘？" } });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await waitFor(() => expect(emitEvent).not.toBeNull());
    const onEvent = emitEvent!;
    const base = { transcript_used: true, private_note_included: false };
    await act(async () => {
      onEvent({
        ...base,
        type: "library_evidence",
        semantic_status: "ready",
        candidates_examined: 3,
        candidates_selected: 2,
        evidence: [hit201, hitExtra],
      });
    });
    expect(await screen.findByText(/从 3 条候选中选取了其中 2 条/)).toBeInTheDocument();
    await act(async () => {
      onEvent({ ...base, type: "complete", message: "" });
      releaseAsk!();
    });
    // The notice does not linger into the next round.
    await askAndComplete("问：那次外访？", [hit201], "答：他会先听录音。 [库内 S1]");
    expect(screen.queryByText(/从 .* 条候选中选取/)).not.toBeInTheDocument();
  });

  it("stays silent when every candidate was selected", async () => {
    const hitExtra = { ...hit201, fragment_order: 5, text: "另一条候选原话。" };
    copilotMocks.getPeople.mockResolvedValue(factsFor(202, "artifact-4", [fact(202, "artifact-4", 7)]));
    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    const input = await screen.findByRole("textbox", { name: "向单集助手提问" });
    fireEvent.change(input, { target: { value: "问：怎么复盘？" } });
    fireEvent.click(screen.getByRole("button", { name: "提问" }));
    await waitFor(() => expect(emitEvent).not.toBeNull());
    const onEvent = emitEvent!;
    const base = { transcript_used: true, private_note_included: false };
    await act(async () => {
      onEvent({
        ...base,
        type: "library_evidence",
        semantic_status: "ready",
        candidates_examined: 2,
        candidates_selected: 2,
        evidence: [hit201, hitExtra],
      });
    });
    expect(screen.queryByText(/候选中选取/)).not.toBeInTheDocument();
    await act(async () => {
      onEvent({ ...base, type: "complete", message: "" });
      releaseAsk!();
    });
  });

  it("reports a late network error without clearing or blocking the new round", async () => {
    let rejectFirstCheck: ((reason: unknown) => void) | undefined;
    copilotMocks.getPeople.mockImplementationOnce(
      () =>
        new Promise<EpisodePeoplePayload>((_resolve, reject) => {
          rejectFirstCheck = reject;
        }),
    );
    copilotMocks.getPeople.mockResolvedValue(factsFor(202, "artifact-4", [fact(202, "artifact-4", 7)]));

    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} />
      </StrictMode>,
    );
    await askAndComplete("第一问：如何复盘？", [hit201], "第一答：他会先听录音。 [库内 S1]");
    fireEvent.click(screen.getAllByRole("button", { name: /打开来源 .* 本期/ })[0]);
    await askAndComplete("第二问：那次外访？", [hit202], "第二答：另一集的独立回答。 [库内 S1]");
    await act(async () => {
      rejectFirstCheck!(new Error("network gone"));
    });
    expect(screen.getByText(/另一集的独立回答/)).toBeInTheDocument();
    expect(await screen.findByText(/暂时无法核对/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /重试/ })).not.toBeInTheDocument();
  });

  it("ignores an earlier click in the same round that returns after a newer one", async () => {
    const onOpenSourceEpisode = vi.fn();
    const hit201b: EpisodeLibraryEvidence = { ...hit201, fragment_order: 5, text: "第二条本期原话。" };
    let releaseFirstCheck: ((value: EpisodePeoplePayload) => void) | undefined;
    copilotMocks.getPeople.mockImplementationOnce(
      () =>
        new Promise<EpisodePeoplePayload>((resolve) => {
          releaseFirstCheck = resolve;
        }),
    );
    const sameEpisode = factsFor(201, "artifact-9", [
      { ...fact(201, "artifact-9", 3), text: hit201.text },
      { ...fact(201, "artifact-9", 5), text: hit201b.text },
    ]);
    copilotMocks.getPeople.mockResolvedValue(sameEpisode);

    render(
      <StrictMode>
        <EpisodeCopilotPanel item={item} onOpenSourceEpisode={onOpenSourceEpisode} />
      </StrictMode>,
    );
    await askAndComplete("问：怎么复盘？", [hit201, hit201b], "答：他会先听录音。 [库内 S1] [库内 S2]");
    const chips = screen.getAllByRole("button", { name: /打开来源 .* 本期/ });
    fireEvent.click(chips[0]); // S1, held
    fireEvent.click(chips[1]); // S2, answers at once
    await waitFor(() => expect(onOpenSourceEpisode).toHaveBeenCalledTimes(1));
    await act(async () => {
      releaseFirstCheck!(sameEpisode);
    });
    // The older click must not pull the reader back to S1.
    expect(onOpenSourceEpisode).toHaveBeenCalledTimes(1);
  });

  it("does not navigate when a source check returns after the panel is gone", async () => {
    const onOpenSourceEpisode = vi.fn();
    let releaseCheck: ((value: EpisodePeoplePayload) => void) | undefined;
    copilotMocks.getPeople.mockImplementationOnce(
      () =>
        new Promise<EpisodePeoplePayload>((resolve) => {
          releaseCheck = resolve;
        }),
    );
    const view = render(<EpisodeCopilotPanel item={item} onOpenSourceEpisode={onOpenSourceEpisode} />);
    await askAndComplete("问：怎么复盘？", [hit201], "答：他会先听录音。 [库内 S1]");
    fireEvent.click(screen.getAllByRole("button", { name: /打开来源 .* 本期/ })[0]);
    view.unmount();
    await act(async () => {
      releaseCheck!(factsFor(201, "artifact-9", [{ ...fact(201, "artifact-9", 3), text: hit201.text }]));
    });
    expect(onOpenSourceEpisode).not.toHaveBeenCalled();
  });
});
