import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import postcss from "postcss";
import { expect, it } from "vitest";

it("keeps the workflow name link focusable when the report drawer returns focus", () => {
  const css = postcss.parse(readFileSync(resolve("src/app/globals.css"), "utf8"));
  const hiddenLinks: string[] = [];

  // jsdom cannot tab through the actual layout. A link without a box also
  // loses its tab stop and cannot receive focus on drawer dismissal.
  css.walkRules((rule) => {
    if (!rule.selectors.some((selector) => selector.endsWith(".workflow-rhythm-name"))) return;
    rule.walkDecls("display", (declaration) => {
      if (declaration.value === "contents") {
        const parent = rule.parent;
        hiddenLinks.push(parent?.type === "atrule" ? parent.params : rule.selector);
      }
    });
  });

  expect(hiddenLinks).toEqual([]);
});
