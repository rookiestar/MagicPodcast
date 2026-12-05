import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import postcss from "postcss";
import { describe, expect, it } from "vitest";

const cssRoot = postcss.parse(
  readFileSync(resolve("src/app/globals.css"), "utf8"),
);

function getDeclarations(selector: string, media?: string) {
  const declarations: Record<string, string> = {};
  cssRoot.walkRules(selector, (rule) => {
    const parent = rule.parent;
    const ruleMedia = parent?.type === "atrule" && parent.name === "media"
      ? parent.params
      : undefined;
    if (ruleMedia !== media) return;
    rule.walkDecls((declaration) => {
      declarations[declaration.prop] = declaration.value.trim();
    });
  });
  return declarations;
}

describe("podcast detail cover layout", () => {
  it("uses one square cover sized for desktop and mobile", () => {
    expect(getDeclarations(".podcast-reading-cover")).toMatchObject({
      width: "96px",
      "aspect-ratio": "1",
    });
    expect(getDeclarations(".podcast-reading-cover", "(max-width: 767px)")).toMatchObject({
      width: "72px",
    });
  });

  it("letterboxes non-square covers at every width", () => {
    expect(getDeclarations(".podcast-reading-cover img")["object-fit"]).toBe("contain");
  });
});
