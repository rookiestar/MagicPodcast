import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useMemo, type ComponentProps } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Episode } from "@/types";
import { useQueuedEpisodeImage } from "@/hooks/useQueuedEpisodeImage";
import {
  createEpisodeShowNotesStore,
  type EpisodeShowNotesStore,
} from "@/lib/episodeShowNotesStore";
import EpisodeCard from "../EpisodeCard";

vi.mock("@/components/RichText", () => ({
  default: ({ html, className }: { html: string; className?: string }) => (
    <div className={className} data-testid="rich-text">
      {html}
    </div>
  ),
}));

vi.mock("@/hooks/useQueuedEpisodeImage", () => ({
  useQueuedEpisodeImage: vi.fn(() => ({
    imageLoaded: true,
    imageError: false,
    imgRef: { current: null },
  })),
}));

const useQueuedEpisodeImageMock = vi.mocked(useQueuedEpisodeImage);
const getShowNotesMock = vi.fn((episodeId: number) =>
  Promise.resolve({
    episode_id: episodeId,
    show_notes_document: {
      content: `<h2>完整正文 ${episodeId}</h2><p>可滚动内容</p>`,
      format: "html" as const,
    },
  }),
);

type TestEpisodeCardProps = Omit<
  ComponentProps<typeof EpisodeCard>,
  "showNotesStore"
> & { showNotesStore?: EpisodeShowNotesStore };

function TestEpisodeCard({
  showNotesStore,
  ...props
}: TestEpisodeCardProps) {
  const fallbackStore = useMemo(
    () => createEpisodeShowNotesStore(getShowNotesMock),
    [],
  );
  return (
    <EpisodeCard
      {...props}
      showNotesStore={showNotesStore ?? fallbackStore}
    />
  );
}

function EpisodeCardPairHarness() {
  const showNotesStore = useMemo(
    () => createEpisodeShowNotesStore(getShowNotesMock),
    [],
  );
  const episodeUrl = (id: number) =>
    `https://www.xiaoyuzhoufm.com/episode/${id}?utm_source=rss`;

  return (
    <>
      <EpisodeCard
        episode={makeEpisode({ id: 1, title: "单集 A", link: episodeUrl(1) })}
          showNotesStore={showNotesStore}
      />
      <EpisodeCard
        episode={makeEpisode({ id: 2, title: "单集 B", link: episodeUrl(2) })}
          showNotesStore={showNotesStore}
      />
    </>
  );
}

function makeEpisode(overrides: Partial<Episode> = {}): Episode {
  return {
    id: 1,
    guid: "episode-1",
    podcast_id: 10,
    episode_no: "E12",
    title: "单集标题",
    medium_url: "https://example.com/audio.mp3",
    show_notes: "旧简介",
    published_date: "2026-01-01T00:00:00Z",
    duration: 3661,
    link: "https://example.com/episode",
    image_url: "https://i.typlog.com/episode.jpg",
    enclosure_type: "audio/mpeg",
    enclosure_length: 2.25 * 1024 * 1024,
    my_rate: 0,
    notes: "",
    ...overrides,
  };
}

describe("EpisodeCard", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    getShowNotesMock.mockImplementation((episodeId: number) =>
      Promise.resolve({
        episode_id: episodeId,
        show_notes_document: {
          content: `<h2>完整正文 ${episodeId}</h2><p>可滚动内容</p>`,
          format: "html" as const,
        },
      }),
    );
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      value: vi.fn((query: string) => ({
        matches: query === "(min-width: 768px)",
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });
  });

  it("renders core episode information and opens the audio link", () => {
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);

    render(<TestEpisodeCard episode={makeEpisode()} podcastCover="cover.jpg" />);

    expect(screen.getByRole("link", { name: "单集标题" })).toHaveAttribute(
      "href",
      "/episodes/1?from=podcast",
    );
    expect(screen.getByRole("heading", { name: "单集标题", level: 3 })).toBeVisible();
    expect(screen.getByText("#12")).toBeInTheDocument();
    expect(screen.getByText("1小时1分1秒")).toBeInTheDocument();
    expect(screen.getByText("2.3 MB")).toBeInTheDocument();
    expect(screen.getByAltText("单集标题")).toHaveAttribute(
      "decoding",
      "async",
    );

    fireEvent.click(screen.getByRole("button", { name: "听音频" }));

    expect(openSpy).toHaveBeenCalledWith(
      "https://example.com/audio.mp3",
      "_blank",
    );
    openSpy.mockRestore();
  });

  it("keeps the preview compact when the source repeats the episode number and host heading", () => {
    render(<TestEpisodeCard episode={makeEpisode({
      title: "12. 单集标题",
      show_notes: "【本期主播】\n\n本期主播：甲、乙\n\n【本期简介】\n\n摘要。",
    })} />);

    expect(screen.queryByText("#12")).not.toBeInTheDocument();
    expect(screen.getByText("本期主播：甲、乙 【本期简介】 摘要。")).toBeVisible();
    expect(screen.getByRole("button", { name: "阅读简介" })).toBeVisible();
  });

  it("shows 看视频 only for available episodes and opens the page instead of HLS", () => {
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
    const xyz =
      "https://www.xiaoyuzhoufm.com/episode/6a734c29ab3a91c24a1067fa?utm_source=rss";

    const { rerender } = render(
      <TestEpisodeCard
        episode={makeEpisode({
          link: xyz,
          video_availability: "available",
        })}
      />,
    );

    const videoLink = screen.getByRole("link", { name: "看视频" });
    expect(videoLink).toHaveAttribute("title", "看视频");
    expect(videoLink).toHaveAttribute("target", "_blank");
    expect(videoLink).toHaveAttribute("rel", "noopener noreferrer");
    expect(videoLink).not.toHaveTextContent("看视频");
    expect(screen.getByRole("button", { name: "听音频" })).toHaveAttribute(
      "title",
      "听音频",
    );
    expect(videoLink).toHaveAttribute("href", xyz);
    expect(videoLink.getAttribute("href")).not.toContain("m3u8");

    fireEvent.click(screen.getByRole("button", { name: "听音频" }));
    expect(openSpy).toHaveBeenCalledWith(
      "https://example.com/audio.mp3",
      "_blank",
    );

    expect(
      screen.queryByRole("region", { name: "原节目页恢复" }),
    ).not.toBeInTheDocument();

    rerender(
      <TestEpisodeCard
        episode={makeEpisode({
          link: xyz,
          video_availability: "unknown",
        })}
      />,
    );
    expect(screen.queryByRole("link", { name: "看视频" })).not.toBeInTheDocument();

    rerender(
      <TestEpisodeCard
        episode={makeEpisode({
          link: xyz,
          video_availability: "unavailable",
        })}
      />,
    );
    expect(screen.queryByRole("link", { name: "看视频" })).not.toBeInTheDocument();

    rerender(
      <TestEpisodeCard
        episode={makeEpisode({
          link: "javascript:alert(1)",
          video_availability: "available",
        })}
      />,
    );
    expect(screen.queryByRole("link", { name: "看视频" })).not.toBeInTheDocument();
    openSpy.mockRestore();
  });

  it("expresses the shared original-link tri-state contract", () => {
    const missing = render(
      <TestEpisodeCard episode={makeEpisode({ link: "" })} />,
    );
    expect(screen.getByText("原节目链接暂缺")).toHaveAttribute(
      "data-original-access",
      "missing",
    );
    expect(
      screen.queryByRole("link", { name: /原节目/ }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "单集标题" })).toHaveAttribute("href", "/episodes/1?from=podcast");
    missing.unmount();

    const rejected = render(
      <TestEpisodeCard episode={makeEpisode({ link: "https://" })} />,
    );
    expect(screen.getByText("原节目链接不可安全打开")).toHaveAttribute(
      "data-original-access",
      "rejected",
    );
    expect(
      screen.queryByRole("link", { name: /原节目/ }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "单集标题" })).toHaveAttribute("href", "/episodes/1?from=podcast");
    rejected.unmount();

    render(
      <TestEpisodeCard
        episode={makeEpisode({
          link: "https://hosting.wavpub.cn/pie/ep229/",
        })}
      />,
    );
    expect(screen.queryByText("原节目链接暂缺")).not.toBeInTheDocument();
    expect(screen.queryByText("原节目链接不可安全打开")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: /原节目/ })).toHaveAttribute(
      "href",
      "https://hosting.wavpub.cn/pie/ep229/",
    );
  });

  it("keeps each Xiaoyuzhou card's web and app destinations scoped to that episode", () => {
    render(<EpisodeCardPairHarness />);

    for (const [id, title] of [[1, "单集 A"], [2, "单集 B"]] as const) {
      const card = screen.getByRole("link", { name: title }).closest(".podcast-episode-card");
      expect(card).toBeInstanceOf(HTMLElement);
      const actions = within(card as HTMLElement).getByRole("group", { name: "打开原节目" });
      expect(within(actions).getByRole("link", { name: "原节目网页" })).toHaveAttribute(
        "href",
        `https://www.xiaoyuzhoufm.com/episode/${id}?utm_source=rss`,
      );
      expect(within(actions).getByRole("link", { name: "在小宇宙 App 中打开" })).toHaveAttribute(
        "href",
        `cosmos://page.cos/episode/${id}`,
      );
    }
  });

  it("queues only episode-specific cover images", () => {
    const episode = makeEpisode({ image_url: "https://another-image-cdn.com/episode.jpg" });
    render(<TestEpisodeCard episode={episode} podcastCover="cover.jpg" />);

    const queuedSource =
      useQueuedEpisodeImageMock.mock.calls[0]?.[0].src ?? "";
    const optimizerUrl = new URL(queuedSource, "http://localhost");
    expect(optimizerUrl.pathname).toBe("/_next/image.webp");
    expect(optimizerUrl.searchParams.get("url"))
      .toMatch(new RegExp(`^/images/covers/episodes/${episode.id}/[0-9a-f]{8}$`));
  });

  it("renders the podcast fallback cover directly without queueing it", () => {
    render(
      <TestEpisodeCard
        episode={makeEpisode({ image_url: "" })}
        podcastCover="cover.jpg"
      />,
    );

    expect(useQueuedEpisodeImageMock).toHaveBeenCalledWith(
      expect.objectContaining({
        src: "",
      }),
    );
    expect(screen.getByAltText("单集标题")).toHaveAttribute("src", "cover.jpg");
    expect(screen.getByAltText("单集标题")).toHaveAttribute("loading", "eager");
  });

  it("lazy-loads lower priority fallback cover images", () => {
    render(
      <TestEpisodeCard
        episode={makeEpisode({ image_url: "" })}
        podcastCover="cover.jpg"
        index={10}
      />,
    );

    expect(screen.getByAltText("单集标题")).toHaveAttribute("loading", "lazy");
  });

  it("loads full show notes only after an explicit expand action", async () => {
    render(<TestEpisodeCard episode={makeEpisode()} />);
    const card = screen.getByRole("link", { name: "单集标题" }).closest(
      ".podcast-episode-card",
    )!;

    expect(screen.getAllByText("旧简介")[0]).toBeVisible();
    expect(getShowNotesMock).not.toHaveBeenCalled();
    expect(screen.queryByTestId("rich-text")).not.toBeInTheDocument();

    fireEvent.mouseEnter(card);
    fireEvent.focus(screen.getByRole("link", { name: "单集标题" }));
    expect(getShowNotesMock).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "阅读简介" }));

    expect(await screen.findByRole("region", { name: "完整 Show Notes" })).toBeVisible();
    expect(await screen.findByTestId("rich-text")).toHaveTextContent("完整正文 1");
    expect(getShowNotesMock).toHaveBeenCalledTimes(1);
  });

  it("loads full show notes when the explicit availability flag has no text preview", async () => {
    render(
      <TestEpisodeCard
        episode={makeEpisode({ show_notes: "", has_show_notes: true })}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "阅读简介" }));

    expect(
      await screen.findByRole("region", { name: "完整 Show Notes" }),
    ).toBeVisible();
    expect(getShowNotesMock).toHaveBeenCalledWith(1);
  });

  it("keeps the preview during a slow request and reuses the successful result", async () => {
    let resolveRequest!: (value: Awaited<ReturnType<typeof getShowNotesMock>>) => void;
    getShowNotesMock.mockImplementationOnce(
      () => new Promise((resolve) => (resolveRequest = resolve)),
    );
    render(<TestEpisodeCard episode={makeEpisode()} />);
    const card = screen.getByRole("link", { name: "单集标题" }).closest(
      ".podcast-episode-card",
    )!;

    fireEvent.click(screen.getByRole("button", { name: "阅读简介" }));
    expect(screen.getAllByText("旧简介")[0]).toBeVisible();
    expect(screen.getByRole("status")).toHaveTextContent(
      "正在读取完整 Show Notes",
    );

    resolveRequest({
      episode_id: 1,
      show_notes_document: {
        content: "<h2>慢请求完成</h2>",
        format: "html",
      },
    });
    expect(await screen.findByText("<h2>慢请求完成</h2>")).toBeVisible();

    fireEvent.mouseLeave(card);
    expect(screen.getByText("<h2>慢请求完成</h2>")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "关闭简介" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.getAllByText("旧简介")[0]).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "阅读简介" }));
    expect(await screen.findByText("<h2>慢请求完成</h2>")).toBeVisible();
    expect(getShowNotesMock).toHaveBeenCalledTimes(1);
  });

  it("keeps the preview and original entry on failure, then retries", async () => {
    getShowNotesMock
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({
        episode_id: 1,
        show_notes_document: {
          content: "<h2>重试成功</h2>",
          format: "html",
        },
      });
    render(<TestEpisodeCard episode={makeEpisode()} />);

    fireEvent.click(screen.getByRole("button", { name: "阅读简介" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "预览仍可查看",
    );
    expect(screen.getAllByText("旧简介")[0]).toBeVisible();
    expect(screen.getByRole("link", { name: "单集标题" })).toHaveAttribute(
      "href",
      "/episodes/1?from=podcast",
    );

    fireEvent.click(screen.getByRole("button", { name: "重试全文" }));
    expect(await screen.findByText("<h2>重试成功</h2>")).toBeVisible();
    expect(getShowNotesMock).toHaveBeenCalledTimes(2);
  });

  it("does not collapse an expanded card when the pointer leaves", async () => {
    render(<TestEpisodeCard episode={makeEpisode()} />);
    const title = screen.getByRole("link", { name: "单集标题" });
    const card = title.closest(".podcast-episode-card")!;

    fireEvent.click(screen.getByRole("button", { name: "阅读简介" }));
    expect(await screen.findByRole("region", { name: "完整 Show Notes" })).toBeVisible();
    fireEvent.mouseLeave(card);

    expect(screen.getByRole("region", { name: "完整 Show Notes" })).toBeVisible();
  });

  it("ignores a late response after the card identity changes", async () => {
    let resolveFirst!: (value: Awaited<ReturnType<typeof getShowNotesMock>>) => void;
    getShowNotesMock
      .mockImplementationOnce(
        () => new Promise((resolve) => (resolveFirst = resolve)),
      )
      .mockResolvedValueOnce({
        episode_id: 2,
        show_notes_document: {
          content: "<h2>单集 B 全文</h2>",
          format: "html",
        },
      });
    const { rerender } = render(
      <TestEpisodeCard episode={makeEpisode({ id: 1, title: "单集 A" })} />,
    );
    fireEvent.click(screen.getByRole("button", { name: "阅读简介" }));

    rerender(
      <TestEpisodeCard episode={makeEpisode({ id: 2, title: "单集 B" })} />,
    );
    fireEvent.click(screen.getByRole("button", { name: "阅读简介" }));
    expect(await screen.findByText("<h2>单集 B 全文</h2>")).toBeVisible();

    resolveFirst({
      episode_id: 1,
      show_notes_document: {
        content: "<h2>迟到的单集 A</h2>",
        format: "html",
      },
    });
    await act(async () => Promise.resolve());
    expect(screen.queryByText("<h2>迟到的单集 A</h2>")).not.toBeInTheDocument();
    expect(screen.getByText("<h2>单集 B 全文</h2>")).toBeVisible();
  });

  it("does not request full show notes from hover in a mobile viewport", async () => {
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      value: vi.fn((query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });
    render(<TestEpisodeCard episode={makeEpisode()} />);
    const title = screen.getByRole("link", { name: "单集标题" });
    const card = title.closest(".podcast-episode-card")!;

    fireEvent.mouseEnter(card);
    fireEvent.focus(title);

    expect(screen.getAllByText("旧简介")[0]).toBeVisible();
    expect(screen.getByRole("link", { name: /原节目/ })).toBeVisible();
    expect(getShowNotesMock).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "阅读简介" }));
    expect(await screen.findByRole("region", { name: "完整 Show Notes" })).toBeVisible();
    expect(getShowNotesMock).toHaveBeenCalledTimes(1);
  });

  it("rerenders when memoized episode display fields change", () => {
    const episode = makeEpisode();
    const { rerender } = render(<TestEpisodeCard episode={episode} />);

    expect(screen.getAllByText("旧简介")).toHaveLength(1);

    rerender(
      <TestEpisodeCard
        episode={{
          ...episode,
          show_notes: "新简介",
          duration: 60,
          enclosure_length: 1024 * 1024,
        }}
      />,
    );

    expect(screen.queryByText("旧简介")).not.toBeInTheDocument();
    expect(screen.getAllByText("新简介")).toHaveLength(1);
    expect(screen.getByText("1分")).toBeInTheDocument();
    expect(screen.getByText("1.0 MB")).toBeInTheDocument();
  });
});
