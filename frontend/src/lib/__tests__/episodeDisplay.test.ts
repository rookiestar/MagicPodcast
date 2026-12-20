import { describe, expect, it } from "vitest";
import {
	formatEpisodeNumber,
	formatEpisodeDuration,
  formatEpisodeFileSize,
  planEpisodeVideoAction,
  shouldShowEpisodePlayButton,
  shouldShowEpisodeShowNotes,
  shouldShowEpisodeTitleLink,
} from "../episodeDisplay";

describe("episodeDisplay", () => {
	it("formats reliable episode numbers with a hash prefix", () => {
		expect(formatEpisodeNumber("246")).toBe("#246");
		expect(formatEpisodeNumber("E246")).toBe("#246");
		expect(formatEpisodeNumber("S10E24")).toBe("S10E24");
		expect(formatEpisodeNumber("20240438")).toBeNull();
		expect(formatEpisodeNumber("")).toBeNull();
	});

  it("formats episode duration consistently", () => {
    expect(formatEpisodeDuration(0)).toBeNull();
    expect(formatEpisodeDuration(5)).toBe("5秒");
    expect(formatEpisodeDuration(60)).toBe("1分");
    expect(formatEpisodeDuration(3661)).toBe("1小时1分1秒");
  });

  it("formats positive file sizes as megabytes", () => {
    expect(formatEpisodeFileSize(0)).toBeNull();
    expect(formatEpisodeFileSize(1024 * 1024)).toBe("1.0 MB");
    expect(formatEpisodeFileSize(2.25 * 1024 * 1024)).toBe("2.3 MB");
  });

  it("keeps optional episode actions explicit", () => {
    expect(shouldShowEpisodeTitleLink("https://example.com")).toBe(true);
    expect(shouldShowEpisodeTitleLink("")).toBe(false);
    expect(shouldShowEpisodePlayButton("https://example.com/audio.mp3")).toBe(
      true,
    );
    expect(shouldShowEpisodePlayButton("")).toBe(false);
    expect(shouldShowEpisodeShowNotes("<p>notes</p>")).toBe(true);
    expect(shouldShowEpisodeShowNotes("")).toBe(false);
    expect(shouldShowEpisodeShowNotes("", true)).toBe(true);
    expect(shouldShowEpisodeShowNotes("preview", false)).toBe(false);
  });

  it("shows the video action only for available episodes with a safe page URL", () => {
    const xyz =
      "https://www.xiaoyuzhoufm.com/episode/6a734c29ab3a91c24a1067fa?utm_source=rss";
    expect(planEpisodeVideoAction("available", xyz)).toEqual({
      show: true,
      href: xyz,
    });
    expect(planEpisodeVideoAction("unknown", xyz)).toEqual({ show: false });
    expect(planEpisodeVideoAction("unavailable", xyz)).toEqual({ show: false });
    expect(planEpisodeVideoAction("available", "javascript:alert(1)")).toEqual({
      show: false,
    });
    expect(planEpisodeVideoAction("available", "")).toEqual({ show: false });
  });
});
