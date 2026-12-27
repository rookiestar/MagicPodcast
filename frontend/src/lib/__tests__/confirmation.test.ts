import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { requestTypedConfirmation } from "../confirmation";

describe("requestTypedConfirmation", () => {
  beforeEach(() => {
    vi.stubGlobal("confirm", vi.fn());
    vi.stubGlobal("prompt", vi.fn());
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("returns the exact phrase only after impact acknowledgement", () => {
    vi.mocked(window.confirm).mockReturnValue(true);
    vi.mocked(window.prompt).mockReturnValue("CLEAR CACHE");

    expect(
      requestTypedConfirmation({
        action: "清空缓存",
        impact: "后续请求会重新加载数据",
        phrase: "CLEAR CACHE",
      }),
    ).toBe("CLEAR CACHE");
    expect(window.confirm).toHaveBeenCalledWith(
      expect.stringContaining("后续请求会重新加载数据"),
    );
  });

  it("returns null and never prompts for text when cancelled", () => {
    vi.mocked(window.confirm).mockReturnValue(false);
    const prompt = vi.mocked(window.prompt);

    expect(
      requestTypedConfirmation({
        action: "删除工作流",
        impact: "不可恢复",
        phrase: "DELETE WORKFLOW 1",
      }),
    ).toBeNull();
    expect(prompt).not.toHaveBeenCalled();
  });

  it("rejects a mismatched phrase", () => {
    vi.mocked(window.confirm).mockReturnValue(true);
    vi.mocked(window.prompt).mockReturnValue("DELETE WORKFLOW 2");

    expect(
      requestTypedConfirmation({
        action: "删除工作流",
        impact: "不可恢复",
        phrase: "DELETE WORKFLOW 1",
      }),
    ).toBeNull();
  });
});
