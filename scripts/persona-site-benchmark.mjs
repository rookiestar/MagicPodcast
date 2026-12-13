// Measure the same two visible endpoints as performance-baseline.mjs while
// toggling only the backfill of an explicitly supplied isolated generation.
import { appendFileSync } from "node:fs";
import { createRequire } from "node:module";
import { connect } from "node:net";
import { setTimeout as sleep } from "node:timers/promises";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  options: {
    origin: { type: "string" },
    socket: { type: "string" },
    output: { type: "string" },
    runs: { type: "string", default: "20" },
  },
});
if (
  !values.origin ||
  !values.socket ||
  !values.output ||
  Number(values.runs) < 1
)
  throw Error(
    "Specify an isolated origin, generation socket, output and number of paired runs",
  );

function control(op) {
  return new Promise((resolve, reject) => {
    const channel = connect(values.socket);
    let data = "";
    channel.on("connect", () => channel.write(JSON.stringify({ op }) + "\n"));
    channel.on("data", (part) => {
      data += part;
      if (!data.includes("\n")) return;
      channel.destroy();
      try {
        const reply = JSON.parse(data.split("\n", 1)[0]);
        if (reply.error) throw Error(reply.error);
        resolve(reply);
      } catch (e) {
        reject(e);
      }
    });
    channel.on("error", reject);
    channel.setTimeout(10000, () =>
      channel.destroy(Error("generation control timeout")),
    );
  });
}

const { chromium } = createRequire(import.meta.url)("playwright");
const browser = await chromium.launch({
  executablePath: process.env.PERSONA_CHROMIUM || undefined,
});
const context = await browser.newContext({
  viewport: { width: 1440, height: 900 },
});
const original = await control("status");
async function observe(route) {
  const page = await context.newPage();
  try {
    await page.addInitScript(
      ({ route }) => {
        const selector =
          route === "home"
            ? ".workflow-report-body p, .workflow-report-body li"
            : ".search-result-title";
        let start = route === "home" ? 0 : null;
        document.addEventListener(
          "input",
          (e) => {
            if (
              start === null &&
              e.target.matches('input[aria-label="搜索节目和单集"]')
            )
              start = performance.now();
          },
          true,
        );
        function sample(now) {
          if (start !== null) {
            for (const node of document.querySelectorAll(selector)) {
              const r = node.getBoundingClientRect();
              if (
                node.innerText.trim() &&
                r.height &&
                r.top < innerHeight &&
                r.bottom > 0 &&
                getComputedStyle(node).visibility === "visible"
              ) {
                window.siteObservation = {
                  ms: Math.round(now - start),
                  characters: node.innerText.trim().length,
                };
                return;
              }
            }
          }
          requestAnimationFrame(sample);
        }
        requestAnimationFrame(sample);
      },
      { route },
    );
    await page.goto(
      new URL(route === "home" ? "/" : "/search", values.origin).href,
      { waitUntil: "domcontentloaded" },
    );
    if (route === "search")
      await page.getByRole("textbox", { name: "搜索节目和单集" }).fill("AI");
    await page.waitForFunction(() => window.siteObservation, undefined, {
      timeout: 10000,
    });
    return await page.evaluate(() => window.siteObservation);
  } finally {
    await page.close();
  }
}
try {
  for (let n = 0; n < Number(values.runs); n++) {
    for (const active of n % 2 === 0 ? [false, true] : [true, false]) {
      await control(active ? "resume" : "pause");
      await sleep(300);
      let before = await control("status");
      // Pause may have one outstanding batch, and resume can wake a sleeping
      // worker. Start the browser clock after the requested state is observed.
      for (let i = 0; i < 24 && before.ready < before.eligible; i++) {
        await sleep(250);
        const next = await control("status");
        const ready = active
          ? next.ready > before.ready
          : next.ready === before.ready;
        before = next;
        if (ready) break;
      }
      const result = {
        n,
        active,
        before: before.ready,
        eligible: before.eligible,
      };
      for (const route of ["home", "search"]) {
        try {
          result[route] = await observe(route);
        } catch (e) {
          result[route] = { error: e.message };
        }
      }
      const after = await control("status");
      result.after = after.ready;
      result.valid_load = active
        ? !after.paused &&
          before.ready < before.eligible &&
          after.ready > before.ready
        : after.paused && after.ready === before.ready;
      appendFileSync(values.output, JSON.stringify(result) + "\n", {
        mode: 0o600,
      });
      if (active && after.ready === after.eligible) break;
    }
    if ((await control("status")).ready === original.eligible) break;
  }
} finally {
  try {
    await control(original.paused ? "pause" : "resume");
  } finally {
    await browser.close();
  }
}
