import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import postcss from "postcss";
import { describe, expect, it } from "vitest";

const cssRoot = postcss.parse(
  readFileSync(resolve("src/app/globals.css"), "utf8"),
  { from: "src/app/globals.css" },
);

function declarations(
  selector: string,
  includeMediaRules = true,
): Record<string, string> {
  const result: Record<string, string> = {};

  cssRoot.walkRules((rule) => {
    if (!rule.selectors.includes(selector)) return;
    if (!includeMediaRules) {
      if (rule.parent?.type === "atrule" && rule.parent.name === "media") return;
    }
    rule.walkDecls((declaration) => {
      result[declaration.prop] = declaration.value.trim();
    });
  });

  return result;
}

describe("overlay chrome contract", () => {
  it("keeps the search sheet compact and single-column", () => {
    expect(declarations(".search-workbench--drawer", false)).toMatchObject({
      width: "min(100%, 584px)",
      "flex-direction": "column",
      "border-inline-start": "1px solid var(--editorial-rule)",
    });
    expect(declarations(".search-results--mixed")).not.toHaveProperty(
      "grid-template-columns",
    );
    expect(declarations(".search-workbench--page .search-results--mixed")).toMatchObject({
      display: "grid",
      "grid-template-columns": "minmax(0, 1fr) minmax(0, 2fr)",
    });
  });

  it("keeps 44px icon controls for closing overlays", () => {
    expect(declarations(".editorial-quiet-action--icon")).toMatchObject({
      width: "44px",
      height: "44px",
    });
    expect(declarations(".editorial-modal-close")).toMatchObject({
      width: "44px",
      height: "44px",
      border: "1px solid #171717",
    });
  });
});
