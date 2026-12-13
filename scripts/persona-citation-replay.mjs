// Re-open every displayed source from a recorded real answer. Only the already
// completed answer stream is replayed; identity, navigation and transcripts use
// the real handlers. These observations are for integrity, not answer latency.
import { createRequire } from "node:module";
import { appendFileSync, existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  options: Object.fromEntries(
    ["observations", "questions", "sources", "streams", "out"].map((k) => [
      k,
      { type: "string" },
    ]),
  ),
});
for (const name of ["observations", "questions", "sources", "streams", "out"]) {
  if (!values[name]) throw Error("Missing --" + name);
}
const read = (p) => JSON.parse(readFileSync(p, "utf8"));
// A resumed run retains successes and failures from the original attempt.
const observationKey = (row) =>
  JSON.stringify([
    row.attempt,
    row.key ?? (row.missing_recording ? "missing_recording" : row.source_index),
  ]);
const observed = new Set(
  existsSync(values.out)
    ? readFileSync(values.out, "utf8")
        .split("\n")
        .filter(Boolean)
        .map((line) => observationKey(JSON.parse(line)))
    : [],
);
const questions = new Map(read(values.questions).map((q) => [q.id, q]));
const library = read(values.sources);
const { chromium, devices } = createRequire(import.meta.url)("playwright");
const browser = await chromium.launch({
  executablePath: process.env.PERSONA_CHROMIUM || undefined,
});
try {
  for (const line of readFileSync(values.observations, "utf8")
    .trim()
    .split("\n")
    .filter(Boolean)) {
    const trial = JSON.parse(line);
    if (!trial.recorded_stream) {
      const count = (trial.displayed_sources || []).length;
      if (
        (count || (trial.complete && !("displayed_sources" in trial))) &&
        !observed.has(
          observationKey({ attempt: trial.attempt, missing_recording: true }),
        )
      ) {
        appendFileSync(
          values.out,
          JSON.stringify({
            attempt: trial.attempt,
            verified: false,
            missing_recording: true,
            displayed_source_count: count,
          }) + "\n",
          { mode: 0o600 },
        );
      }
      continue;
    }
    const bytes = readFileSync(join(values.streams, trial.recorded_stream));
    const q = questions.get(trial.question);
    const context = await browser.newContext(
      trial.device === "mobile"
        ? devices["Pixel 7"]
        : { viewport: { width: 1440, height: 900 } },
    );
    try {
      if (trial.preview_only) {
        // Leave a recorded prefix open at the exact evidence update a reader
        // saw. Navigation, attribution checks and transcript loads remain live.
        await context.addInitScript((prefix) => {
          const original = window.fetch.bind(window);
          window.fetch = async (input, init) => {
            const url = input instanceof Request ? input.url : String(input);
            if (!new URL(url, location.href).pathname.endsWith("/copilot/questions"))
              return original(input, init);
            const stream = new ReadableStream({
              start(controller) {
                controller.enqueue(new TextEncoder().encode(prefix));
                const signal = init?.signal ?? input?.signal;
                signal?.addEventListener("abort", () => controller.close(), { once: true });
              },
            });
            return new Response(stream, { headers: { "Content-Type": "text/event-stream" } });
          };
        }, bytes.toString("utf8"));
      } else {
        await context.route("**/copilot/questions", (route) =>
          route.fulfill({
            status: 200,
            contentType: "text/event-stream",
            body: bytes,
          }),
        );
      }
      const tags = [
        ...(trial.final_text || "").matchAll(
          /\[库内 S(\d+)\] 单集 (\d+) · [^·\n]+ · 片段 (\d+) · 版本 ([^\s]+)/g,
        ),
      ];
      const locators = new Map();
      for (const [i, displayed] of (trial.displayed_sources || []).entries()) {
        const tag = tags[i];
        const source = displayed.sourceVersion
          ? displayed
          : {
              ...displayed,
              episodeId: tag?.[2],
              fragmentOrder: tag?.[3],
              sourceVersion: tag?.[4],
            };
        if (!source.sourceVersion) {
          if (
            observed.has(
              observationKey({ attempt: trial.attempt, source_index: i }),
            )
          )
            continue;
          appendFileSync(
            values.out,
            JSON.stringify({
              attempt: trial.attempt,
              source_index: i,
              verified: false,
              error: "displayed source has no matched locator",
            }) + "\n",
            { mode: 0o600 },
          );
          continue;
        }
        locators.set(
          [source.episodeId, source.sourceVersion, source.fragmentOrder].join(
            "/",
          ),
          source,
        );
      }
      for (const [key, source] of locators) {
        if (observed.has(observationKey({ attempt: trial.attempt, key })))
          continue;
        const page = await context.newPage();
        const result = { attempt: trial.attempt, key, verified: false };
        try {
          await page.goto(
            new URL("/episodes/" + q.episode_id + "?assistant=1", trial.origin)
              .href,
          );
          const box = page.getByRole("textbox", { name: "向单集助手提问" });
          await box.fill("@");
          await page.locator("#copilot-person-option-" + q.person_id).click();
          await box.fill(q.question);
          await page.getByRole("button", { name: "提问", exact: true }).click();
          if (trial.failure && !trial.preview_only) {
            await page.getByRole("alert").filter({ hasText: trial.failure.message }).waitFor();
          } else if (!trial.preview_only) {
            await page
              .getByRole("button", { name: "重新生成", exact: true })
              .waitFor();
          }
          let button = page.locator(
            'button[data-episode-id="' +
              source.episodeId +
              '"][data-source-version="' +
              source.sourceVersion +
              '"][data-fragment-order="' +
              source.fragmentOrder +
              '"]',
          );
          if (trial.preview_only) await button.waitFor({ state: "visible" });
          if ((await button.count()) === 0)
            button = page.getByRole("button", {
              name: source.label,
              exact: true,
            });
          if ((await button.count()) !== 1)
            throw Error("published source cannot be uniquely selected");
          await button.click();
          const elem =
            '[data-copilot-source="transcript"][data-copilot-episode-id="' +
            source.episodeId +
            '"] [data-fragment-order="' +
            source.fragmentOrder +
            '"]';
          await page.waitForFunction(
            ({ elem, source }) => {
              const params = new URLSearchParams(location.search),
                node = document.querySelector(elem);
              if (
                !node ||
                params.get("source") !== source.sourceVersion ||
                params.get("fragment") !== source.fragmentOrder
              )
                return false;
              const rect = node.getBoundingClientRect();
              return (
                rect.height > 0 && rect.top < innerHeight && rect.bottom > 0
              );
            },
            { elem, source },
            { timeout: 10000 },
          );
          const text = await page.locator(elem).innerText();
          const expected = library[key],
            compact = (s) => s.replace(/\s+/gu, "");
          result.verified = Boolean(
            expected &&
              expected.person_id === q.person_id &&
              compact(text).includes(compact(expected.text)),
          );
          if (!result.verified) result.error = "incorrect speaker or text";
        } catch (e) {
          result.error = e.message;
        } finally {
          await page.close();
          appendFileSync(values.out, JSON.stringify(result) + "\n", {
            mode: 0o600,
          });
        }
      }
    } finally {
      await context.close();
    }
  }
} finally {
  await browser.close();
}
