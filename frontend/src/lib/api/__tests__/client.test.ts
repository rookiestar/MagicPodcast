import { describe, expect, it, vi } from "vitest";
import { getNoteSaveError } from "@/lib/errorMessage";
import { api } from "../client";
import { episodeApi } from "../episode";
import { podcastApi } from "../podcasts";
import {
  inlineApiErrorConfig,
  shouldPresentApiErrorGlobally,
} from "../client";

describe("API error presentation", () => {
  it("keeps locally rendered failures out of global toast handling", () => {
    expect(shouldPresentApiErrorGlobally(inlineApiErrorConfig)).toBe(false);
  });

  it("lets the note editor present a single actionable save error", async () => {
    const failure = new Error("Network Error");
    const request = vi.spyOn(api, "put").mockRejectedValue(failure);
    try {
      await expect(podcastApi.updateNotes(2, "更新", "原文")).rejects.toBe(failure);
      await expect(episodeApi.updateNotes(3, "更新")).rejects.toBe(failure);
      expect(request).toHaveBeenCalledWith("/api/v1/podcasts/2/notes", { notes: "更新", original_notes: "原文" }, inlineApiErrorConfig);
      expect(request).toHaveBeenCalledWith("/api/v1/episodes/3/notes", { notes: "更新" }, inlineApiErrorConfig);
      expect(getNoteSaveError(failure)).toContain("检查网络");
      const timeout = Object.assign(new Error("timeout"), { code: "ECONNABORTED" });
      expect(getNoteSaveError(timeout)).toContain("核对");
      expect(getNoteSaveError(new Error("请复制草稿"))).toBe("请复制草稿");
    } finally {
      request.mockRestore();
    }
  });

  it("keeps the existing global presentation by default", () => {
    expect(shouldPresentApiErrorGlobally()).toBe(true);
  });
});
