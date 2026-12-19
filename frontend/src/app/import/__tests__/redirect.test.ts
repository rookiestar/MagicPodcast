import { describe, expect, it, vi } from "vitest";

// #696 M1：旧地址 /import?tab=sync 指向新的同步分区；其余情况不跳转。
const redirectMock = vi.hoisted(() => vi.fn());

vi.mock("next/navigation", () => ({
  redirect: redirectMock,
}));

describe("import page legacy address", () => {
  it("sends /import?tab=sync to the dedicated sync zone", async () => {
    const ImportPage = (await import("../page")).default;
    await ImportPage({
      searchParams: Promise.resolve({ tab: "sync" }),
    });
    expect(redirectMock).toHaveBeenCalledWith("/sync");
  });

  it("keeps the import zone for the default and unrelated tabs", async () => {
    redirectMock.mockClear();
    const ImportPage = (await import("../page")).default;
    await ImportPage({ searchParams: Promise.resolve({}) });
    expect(redirectMock).not.toHaveBeenCalled();

    await ImportPage({
      searchParams: Promise.resolve({ keep: "1" }),
    });
    expect(redirectMock).not.toHaveBeenCalled();
  });
});
