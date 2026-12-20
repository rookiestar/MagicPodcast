import { act, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import EditorialTitle from "../EditorialTitle";

const { load, register } = vi.hoisted(() => ({ load: vi.fn(), register: vi.fn() }));
vi.mock("@/lib/editorialFonts", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/editorialFonts")>();
  return {
    ...actual,
    canPrepareEditorialFonts: () => true,
    loadEditorialFonts: load,
    registerEditorialFaces: register,
  };
});

afterEach(() => vi.resetAllMocks());

it("reveals each title only after its fonts settle and ignores a replaced title's late download", async () => {
  let resolveFirst!: (result: [FontFace[], boolean]) => void;
  let rejectSecond!: () => void;
  load.mockReturnValueOnce(new Promise((resolve) => { resolveFirst = resolve; }))
    .mockReturnValueOnce(new Promise((_resolve, reject) => {
      rejectSecond = () => reject(new Error("Font unavailable"));
    }))
    .mockResolvedValueOnce([[{ family: "LoadedWenKai" }], true]);

  const { rerender } = render(<EditorialTitle as="h2">第一集</EditorialTitle>);
  const heading = screen.getByRole("heading");
  expect(heading).toHaveAttribute("data-editorial-title-pending");

  rerender(<EditorialTitle as="h2">第二集</EditorialTitle>);
  await act(async () => rejectSecond());
  expect(heading).not.toHaveAttribute("data-editorial-title-pending");
  expect(heading.style.fontFamily).toContain("Songti SC");
  await act(async () => resolveFirst([[{ family: "LateWenKai" } as FontFace], false]));
  expect(heading.style.fontFamily).not.toContain("LateWenKai");
  expect(register).toHaveBeenCalledTimes(1);

  await act(async () => rerender(<EditorialTitle as="h2">Podcast 第三集</EditorialTitle>));
  expect(heading).not.toHaveAttribute("data-editorial-title-pending");
  expect(heading.style.fontFamily).toMatch(/LoadedWenKai.*Report Newsreader/);
});

it("restores a collection title's visible font choice immediately after a client-side return", async () => {
  vi.useFakeTimers();
  try {
    load.mockReturnValue(new Promise(() => {}));
    const title = <EditorialTitle as="h2" fontWaitMs={350} collectionList>慢网清单标题</EditorialTitle>;
    const firstVisit = render(title);
    expect(screen.getByRole("heading")).toHaveAttribute("data-editorial-title-pending");
    await act(async () => vi.advanceTimersByTimeAsync(350));
    const fallback = screen.getByRole("heading").style.fontFamily;
    expect(fallback).toContain("Songti SC");
    firstVisit.unmount();

    render(title);
    expect(screen.getByRole("heading")).not.toHaveAttribute("data-editorial-title-pending");
    expect(screen.getByRole("heading").style.fontFamily).toBe(fallback);
    expect(load).toHaveBeenCalledTimes(1);
  } finally {
    vi.useRealTimers();
  }
});
