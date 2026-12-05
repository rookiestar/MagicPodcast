import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { resolve } from "node:path";
import postcss from "postcss";
import { describe, expect, it } from "vitest";

const require = createRequire(import.meta.url);
const editorialFontDisplay = require("../../../postcss/editorial-font-display.cjs");
const globalsCss = readFileSync(resolve("src/app/globals.css"), "utf8");
const layoutSource = readFileSync(resolve("src/app/layout.tsx"), "utf8");

describe("editorial asset critical path", () => {
  it("sets the initial font stacks without depending on deferred assets", () => {
    const base = globalsCss.match(/:root\s*{([\s\S]*?)\n  }/)?.[1];
    expect(base).toContain('--font-latin-display: "Newsreader Variable"');
    expect(base).toContain('--font-cjk-display: "LXGW WenKai Screen"');
    expect(base).toMatch(/--font-serif:\s*"Newsreader Variable", Georgia, "LXGW WenKai Screen"/);
    expect(base).toMatch(/--font-sans:\s*"IBM Plex Sans Variable"/);
    expect(base).toMatch(/--font-mono:\s*"IBM Plex Mono"/);
    expect(base).toContain("--editorial-paper-texture: none");
    expect(globalsCss).not.toMatch(/\.editorial-(assets|typography)-ready/);
  });

  it.each([
    "lxgw-wenkai-screen-webfont/lxgwwenkaigbscreen.css",
    "@fontsource-variable/ibm-plex-sans/wght.css",
    "@fontsource/ibm-plex-mono/latin-500.css",
    "@fontsource/ibm-plex-mono/latin-600.css",
  ])("makes the packaged faces optional in %s without changing their glyph ranges", async (path) => {
    const from = require.resolve(path);
    const css = readFileSync(from, "utf8");
    const result = await postcss([editorialFontDisplay()]).process(css, { from });

    expect(result.css).toBe(css.replaceAll("font-display: swap", "font-display: optional"));
  });

  it("reuses the packaged Newsreader subsets for report headings that wait for the font", async () => {
    const from = require.resolve("@fontsource-variable/newsreader/wght.css");
    const css = readFileSync(from, "utf8");
    const result = await postcss([editorialFontDisplay()]).process(css, { from });
    const reportFaces: string[] = [];
    result.root.walkAtRules("font-face", (face) => {
      if (face.toString().includes('"Report Newsreader"')) {
        reportFaces.push(face.toString().replace('"Report Newsreader"', "'Newsreader Variable'"));
        face.remove();
      }
    });
    const originals = css.match(/@font-face\s*\{[^}]*\}/g);
    expect(reportFaces).toEqual(originals);
    expect(result.root.toString()).toBe(css.replaceAll("font-display: swap", "font-display: optional"));
  });

  it("uses the deferred texture token instead of eager background URLs", () => {
    const eagerTextureDeclarations =
      globalsCss.match(
        /background-image:\s*url\("\.\.\/assets\/warm-paper-grid-texture-v1\.jpg"\)/g,
      ) ?? [];

    expect(eagerTextureDeclarations).toHaveLength(0);
    expect(globalsCss).not.toContain("warm-paper-grid-texture-v1.jpg");
    expect(globalsCss).toContain(
      "background-image: var(--editorial-paper-wash), var(--editorial-paper-texture)",
    );
  });

  it("keeps the podcast library and dynamic card titles on system CJK fonts", () => {
    expect(globalsCss).toMatch(
      /\.podcast-library-shell\s*{\s*--font-cjk-display:\s*var\(--font-sans\);\s*--font-serif:\s*var\(--font-latin-display\),\s*var\(--font-sans\);\s*--font-display:\s*var\(--font-serif\);\s*--font-display-bold:\s*var\(--font-serif\);/s,
    );
    expect(globalsCss).toMatch(
      /\.podcast-library-card-copy h3\s*{[\s\S]*font-family:\s*var\(--font-sans\)/,
    );
  });

  it("loads only the weight axis for Newsreader", () => {
    expect(layoutSource).toContain(
      '"@fontsource-variable/newsreader/wght.css"',
    );
    expect(layoutSource).not.toContain(
      '"@fontsource-variable/newsreader/standard.css"',
    );
  });
});
