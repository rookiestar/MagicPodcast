import { describe, expect, it } from "vitest";
import {
  getSafeOriginalUrl,
  ORIGINAL_EPISODE_MISSING_TEXT,
  ORIGINAL_EPISODE_REJECTED_TEXT,
  originalEpisodeAccessText,
  originalEpisodeWebLabel,
  planOriginalEpisodeAccess,
} from "../originalEpisodeOpen";

const XYZ_ID = "6a8cf80a1352af56ff3b7e2d";

describe("Xiaoyuzhou app access", () => {
  it.each([
    `https://www.xiaoyuzhoufm.com/episode/${XYZ_ID}?utm_source=rss`,
    `https://xiaoyuzhoufm.com/episode/${XYZ_ID}`,
    `https://www.xiaoyuzhoufm.com./episode/${XYZ_ID}`,
    `https://web.xiaoyuzhoufm.com/episode/${XYZ_ID}/`,
  ])("preserves the web destination and derives the app link from %s", (openUrl) => {
    const access = planOriginalEpisodeAccess(openUrl);
    if (access.state !== "openable") throw new Error(openUrl);
    expect(originalEpisodeWebLabel(access)).toBe("在小宇宙打开");
    expect(access).toEqual({
      state: "openable",
      openUrl,
      appUrl: `cosmos://page.cos/episode/${XYZ_ID}`,
    });
  });

  it.each([
    `https://www.xiaoyuzhoufm.com/podcast/${XYZ_ID}`,
    `https://www.xiaoyuzhoufm.com/episode/${XYZ_ID}/comments`,
    "https://www.xiaoyuzhoufm.com/episode/",
    "https://example.com/episode/201",
    `https://www.xiaoyuzhoufm.com.example.com/episode/${XYZ_ID}`,
  ])("leaves %s web-only", (openUrl) => {
    expect(planOriginalEpisodeAccess(openUrl)).toEqual({
      state: "openable",
      openUrl,
    });
  });

  it("keeps the app link for any nonempty Xiaoyuzhou episode path segment", () => {
    const episodeId = "a".repeat(129);
    const openUrl = `https://www.xiaoyuzhoufm.com/episode/${episodeId}`;
    expect(planOriginalEpisodeAccess(openUrl)).toEqual({
      state: "openable",
      openUrl,
      appUrl: `cosmos://page.cos/episode/${episodeId}`,
    });
  });
});

describe("getSafeOriginalUrl", () => {
  it("keeps ordinary http(s) links and strips active schemes", () => {
    expect(getSafeOriginalUrl(`https://www.xiaoyuzhoufm.com/episode/${XYZ_ID}`)).toBe(
      `https://www.xiaoyuzhoufm.com/episode/${XYZ_ID}`,
    );
    expect(getSafeOriginalUrl("javascript:alert(1)")).toBe("");
    expect(getSafeOriginalUrl("data:text/html,<p>x</p>")).toBe("");
  });
});

describe("planOriginalEpisodeAccess", () => {
  it("opens legal absolute HTTPS and HTTP addresses with a host", () => {
    const httpsAccess = planOriginalEpisodeAccess(
      "https://hosting.wavpub.cn/pie/ep229/",
    );
    expect(httpsAccess.state).toBe("openable");
    assertOpenable(httpsAccess, "https://hosting.wavpub.cn/pie/ep229/");

    const httpAccess = planOriginalEpisodeAccess("http://example.com/episode");
    expect(httpAccess.state).toBe("openable");
    assertOpenable(httpAccess, "http://example.com/episode");
  });

  it("treats empty, undefined, and blank values as missing", () => {
    expect(planOriginalEpisodeAccess("")).toEqual({ state: "missing" });
    expect(planOriginalEpisodeAccess(null)).toEqual({ state: "missing" });
    expect(planOriginalEpisodeAccess(undefined)).toEqual({ state: "missing" });
    expect(planOriginalEpisodeAccess("   ")).toEqual({ state: "missing" });
    expect(originalEpisodeAccessText({ state: "missing" })).toBe(
      ORIGINAL_EPISODE_MISSING_TEXT,
    );
  });

  it("rejects incomplete schemes, dangerous protocols, and parse failures", () => {
    for (const value of [
      "https:example.com",
      "https:///example.org",
      "https://",
      "http://",
      "javascript:alert(1)",
      "data:text/html,<script>alert(1)</script>",
      "mailto:hello@example.com",
      "tel:+8612345678901",
      "not a url",
      "/episode/relative",
      "//protocol-relative.example.com/episode",
    ]) {
      const access = planOriginalEpisodeAccess(value);
      expect(access.state, value).toBe("rejected");
      expect(
        originalEpisodeAccessText(access as { state: "rejected" }),
        value,
      ).toBe(ORIGINAL_EPISODE_REJECTED_TEXT);
    }
  });

  it("never exposes an openable navigation for rejected or missing values", () => {
    for (const value of [
      "",
      "   ",
      "https://",
      "javascript:alert(1)",
      "data:text/html,<p>x</p>",
    ]) {
      const access = planOriginalEpisodeAccess(value);
      if (access.state !== "openable") {
        expect("openUrl" in access && Boolean(access.openUrl)).toBe(false);
      } else {
        expect.fail(`value ${value} must not be openable`);
      }
    }
  });
});

function assertOpenable(
  access: ReturnType<typeof planOriginalEpisodeAccess>,
  openUrl: string,
) {
  if (access.state !== "openable") {
    throw new Error(`expected openable access, got ${access.state}`);
  }
  expect(access.openUrl).toBe(openUrl);
}
