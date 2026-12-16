// Input and output contain private questions and quotations. Keep them outside Git.
import { createRequire } from "node:module";
import {
  readFileSync,
  appendFileSync,
  existsSync,
  mkdirSync,
  writeFileSync,
} from "node:fs";
import { createHash } from "node:crypto";
import { join } from "node:path";
import { connect } from "node:net";
import { setTimeout as delay } from "node:timers/promises";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  options: {
    streams: { type: "string" },
    plan: { type: "string" },
    sources: { type: "string" },
    "transcript-start-marker": { type: "string" },
    questions: { type: "string" },
    output: { type: "string" },
  },
});
if (!values.plan || !values.questions || !values.output) {
  throw Error(
    "Usage: node scripts/persona-browser-benchmark.mjs --plan schedule.json --questions questions.json --output attempts.jsonl",
  );
}
const read = (path) => JSON.parse(readFileSync(path, "utf8"));
const plan = read(values.plan);
if (values.streams) mkdirSync(values.streams, { recursive: true, mode: 0o700 });
const sources = values.sources ? read(values.sources) : null;
const questions = new Map(
  read(values.questions).map((question) => [question.id, question]),
);
const completed = new Set(
  existsSync(values.output)
    ? readFileSync(values.output, "utf8")
        .trim()
        .split("\n")
        .filter(Boolean)
        .map((line) => JSON.parse(line).attempt)
    : [],
);
const { chromium, devices } = createRequire(import.meta.url)("playwright");
const browser = await chromium.launch({
  executablePath: process.env.PERSONA_CHROMIUM || undefined,
});
let interrupted = false;
const interrupt = () => {
  interrupted = true;
};
process.once("SIGINT", interrupt);
process.once("SIGTERM", interrupt);
const warmContexts = new Map();
let previousSubmission = 0;

async function modelObservation(path, operation = "runtime") {
  if (!path) return null;
  const response = await new Promise((resolve) => {
    const client = connect(path);
    let data = "";
    const done = (value) => {
      client.destroy();
      resolve(value);
    };
    client.setEncoding("utf8");
    client.setTimeout(1500, () => done({ error: "timeout" }));
    client.on("error", (error) =>
      done({ error: error.code || "socket_error" }),
    );
    client.on("connect", () =>
      client.write(JSON.stringify({ op: operation }) + "\n"),
    );
    client.on("data", (chunk) => {
      data += chunk;
      if (!data.includes("\n")) return;
      try {
        done(JSON.parse(data));
      } catch {
        done({ error: "invalid_response" });
      }
    });
    client.on("end", () => {
      if (!data.includes("\n")) done({ error: "incomplete_response" });
    });
  });
  if (operation === "runtime" && response?.error === "ValueError")
    return modelObservation(path, "status");
  if (response?.error) return response;
  return Object.fromEntries(
    [
      "generation",
      "process_started_at",
      "rank_requests",
      "encoded_texts_since_start",
      "backfill_encoded_texts",
      "backfill_generation",
      "backfill_progress_epoch_ms",
      "reranker",
    ]
      .filter((key) => key in response)
      .map((key) => [key, response[key]]),
  );
}

async function measure(context, trial, question, result) {
  const page = await context.newPage();
  const rankedPreviewOnly = trial.measurement === "ranked_source_and_link";
  if (values.streams || rankedPreviewOnly) {
    await page.addInitScript((watchRanking) => {
      const original = window.fetch;
      window.fetch = async function (...args) {
        const response = await original.apply(this, args);
        if (
          !response.url ||
          !new URL(response.url).pathname.endsWith("/copilot/questions") ||
          !response.headers.get("content-type")?.includes("text/event-stream")
        )
          return response;
        // Chromium can discard an EventSource response body when the page
        // finishes reading it. Keep a copy of the same stream, without another request.
        const reader = response.clone().body.getReader();
        window.personaRecordedStream = (async () => {
          const chunks = [],
            decoder = new TextDecoder();
          window.personaStreamSnapshot = () => chunks.join("");
          let pending = "";
          try {
            while (true) {
              const { done, value } = await reader.read();
              if (done) break;
              const text = decoder.decode(value, { stream: true });
              chunks.push(text);
              if (watchRanking && !window.personaRankingFinished) {
                const lines = (pending + text).split("\n");
                pending = lines.pop();
                for (const line of lines) {
                  if (!line.startsWith("data: ")) continue;
                  const event = JSON.parse(line.slice(6));
                  if (event.type === "library_evidence") {
                    (window.personaLibraryStages ||= []).push({
                      semantic: event.semantic_status || null,
                      failure: event.semantic_failure || null,
                      reranking: event.reranking_status || null,
                      passages: event.evidence?.length || 0,
                    });
                  }
                  if (
                    event.stage === "library_search" &&
                    ["completed", "updated", "failed"].includes(
                      event.activity?.state,
                    )
                  ) {
                    // Only synchronization uses the stream. Source times still come from the visible DOM.
                    requestAnimationFrame(() =>
                      requestAnimationFrame(() => {
                        window.personaRankingFinished = true;
                      }),
                    );
                  }
                }
              }
            }
          } catch {
            /* The product can cancel the reader after its terminal event. */
          }
          return chunks.join("") + decoder.decode();
        })();
        return response;
      };
    }, rankedPreviewOnly);
  }
  try {
    await page.goto(
      new URL("/episodes/" + question.episode_id + "?assistant=1", trial.origin)
        .href,
      { waitUntil: "domcontentloaded" },
    );
    const box = page.getByRole("textbox", { name: "向单集助手提问" });
    if (trial.profile) {
      const label = {quick:"快速", balanced:"均衡", deep:"深度"}[trial.profile];
      if (!label) throw Error("invalid profile");
      await page.getByRole("button", {name:/回答档位：/}).click();
      await page.getByRole("menuitemradio", {name:new RegExp(label)}).click();
      await page.getByRole("button", {name:"回答档位："+label}).waitFor();
    }
    if (question.person_id) {
      await box.fill("@");
      await page.locator("#copilot-person-option-" + question.person_id).click();
    } else if (!trial.profile) throw Error("missing target person");
    if (question.history) {
      await page.route("**/copilot/questions", route => {
        const body = route.request().postDataJSON();
        const [questionText, answer] = question.history;
        return route.continue({postData: JSON.stringify({...body, previous_turn:{question:questionText,answer}})});
      });
    }
    if (question.selection) {
      const type = question.selection_source || "transcript";
      if (type === "transcript") {
        const transcript = page.getByRole("tab", { name: "转写", exact: true });
        if (await transcript.count()) await transcript.click();
        const material = page.locator("#processing-artifact-tab-transcript");
        if (await material.isVisible()) await material.click();
      }
      await page
        .locator(
          '[data-copilot-source="' +
            type +
            '"][data-copilot-episode-id="' +
            question.episode_id +
            '"]',
        )
        .first()
        .waitFor();
      const found = await page.evaluate(
        ({ selected, type, ep }) => {
          for (const root of document.querySelectorAll(
            '[data-copilot-source="' +
              type +
              '"][data-copilot-episode-id="' +
              ep +
              '"]',
          )) {
            const walker = document.createTreeWalker(
              root,
              NodeFilter.SHOW_TEXT,
            );
            for (let node = walker.nextNode(); node; node = walker.nextNode()) {
              const offset = node.data.indexOf(selected);
              if (offset < 0) continue;
              const range = new Range();
              range.setStart(node, offset);
              range.setEnd(node, offset + selected.length);
              window.getSelection().removeAllRanges();
              window.getSelection().addRange(range);
              document.dispatchEvent(new Event("selectionchange"));
              return true;
            }
          }
          return false;
        },
        { selected: question.selection, type, ep: question.episode_id },
      );
      if (!found) throw Error("scheduled selection unavailable in the source");
      await page.getByRole("button", { name: "清除助手选区" }).waitFor();
    }
    await box.fill(question.question);
    // Collect visible DOM revisions with a browser clock, including provisional
    // paragraphs for later blind review. SSE delivery is earlier than paint.
    await page.evaluate(() => {
      const root = document.querySelector("#episode-copilot-workspace");
      const timings = {
        paragraphs: [],
        viewport_paragraphs: [],
        quotation_frames: [],
        started: null,
        source: null,
        complete: null,
        failure: null,
        status: null,
        preview: null,
      };
      window.personaTiming = timings;
      const submit = root.querySelector('button[aria-label="提问"]');
      submit.addEventListener(
        "click",
        () => {
          timings.started = performance.now();
          timings.started_epoch_ms = performance.timeOrigin + timings.started;
        },
        { once: true, capture: true },
      );
      // innerText includes the lines hidden by the quotation's three-line clamp.
      // The final text node contains the actual quotation after the speaker label.
      function readableQuote(button) {
        const box = button.querySelector('[class*="copilotEvidenceText"]');
        const node = box?.lastChild;
        if (!node || node.nodeType !== Node.TEXT_NODE) return "";
        const bounds = box.getBoundingClientRect();
        const range = document.createRange();
        let excerpt = "";
        for (let i = 0; i < node.length; i++) {
          range.setStart(node, i);
          range.setEnd(node, i + 1);
          const rect = range.getBoundingClientRect();
          const x = rect.left + rect.width / 2,
            y = rect.top + rect.height / 2;
          if (y >= Math.min(bounds.bottom, innerHeight)) break;
          if (
            rect.width &&
            x >= Math.max(0, bounds.left) &&
            x < Math.min(innerWidth, bounds.right) &&
            y >= Math.max(0, bounds.top) &&
            box.contains(document.elementFromPoint(x, y))
          )
            excerpt += node.data[i];
          else if (excerpt.trim()) break;
        }
        return excerpt.trim();
      }
      const conversation = root.querySelector('[class*="copilotConversation"]');
      let previous = "";
      let previousViewport = "";
      let previousScroll = "";
      function sample() {
        if (timings.started !== null) {
          const ms = Math.round(performance.now() - timings.started);
          const painted = (node) =>
            node?.getClientRects().length > 0 &&
            getComputedStyle(node).visibility !== "hidden";
          const actionable = (node) => {
            if (!painted(node)) return false;
            const rect = node.getBoundingClientRect();
            const x = Math.max(
              0,
              Math.min(innerWidth - 1, rect.left + rect.width / 2),
            );
            const y = Math.max(
              0,
              Math.min(innerHeight - 1, rect.top + rect.height / 2),
            );
            if (
              rect.bottom <= 0 ||
              rect.top >= innerHeight ||
              rect.right <= 0 ||
              rect.left >= innerWidth
            )
              return false;
            return node.contains(document.elementFromPoint(x, y));
          };
          const buttons = [...root.querySelectorAll("button")].filter(painted);
          // The previous UI's links showed a title only. Its first readable
          // quotation is timed on the transcript page after opening that link.
          const source = buttons.find(
            (b) => b.hasAttribute("data-persona-evidence") && actionable(b),
          );
          if (source) {
            const location = { ...source.dataset };
            const key = [
              location.personId,
              location.episodeId,
              location.sourceVersion,
              location.fragmentOrder,
            ].join("/");
            if (timings.quotation_frames.at(-1)?.key !== key) {
              const excerpt = readableQuote(source);
              if (excerpt) {
                timings.quotation_frames.push({
                  ms,
                  key,
                  location,
                  text: source.innerText,
                  excerpt,
                });
                if (timings.source === null) {
                  timings.source = ms;
                  timings.preview = source.innerText;
                  timings.preview_location = location;
                  timings.preview_excerpt = excerpt;
                }
              }
            }
          }
          const paragraphs = [
            ...root.querySelectorAll(
              '[class*="copilotAnswer"] p, [class*="copilotAnswer"] li',
            ),
          ].filter(painted);
          const joined = paragraphs
            .map((n) => n.innerText.trim())
            .filter(Boolean)
            .join("\n");
          const scroll = [
            window.scrollY,
            conversation?.scrollTop,
            conversation?.clientHeight,
          ].join("/");
          if (joined && (joined !== previous || scroll !== previousScroll)) {
            // Preserve the full rendered-answer record and a separate record of
            // complete paragraphs a reader could actually see without scrolling.
            const clip =
              conversation?.getBoundingClientRect() ||
              root.getBoundingClientRect();
            const visible = paragraphs
              .filter((n) => {
                const rect = n.getBoundingClientRect();
                if (
                  rect.top < Math.max(0, clip.top) - 1 ||
                  rect.bottom > Math.min(innerHeight, clip.bottom) + 1
                )
                  return false;
                const range = document.createRange();
                range.selectNodeContents(n);
                const lines = [...range.getClientRects()].filter(
                  (r) => r.width && r.height,
                );
                return (
                  lines.length &&
                  lines.every((r) =>
                    n.contains(
                      document.elementFromPoint(
                        r.left + r.width / 2,
                        r.top + r.height / 2,
                      ),
                    ),
                  )
                );
              })
              .map((n) => n.innerText.trim())
              .filter(Boolean)
              .join("\n");
            if (visible !== previousViewport) {
              timings.viewport_paragraphs.push({ ms, text: visible });
              previousViewport = visible;
            }
            previousScroll = scroll;
          }
          if (joined && joined !== previous) {
            timings.paragraphs.push({ ms, text: joined });
            previous = joined;
          }
          const status = root.querySelector("[role=status]");
          if (painted(status) && timings.status === null) timings.status = ms;
          if (buttons.some((b) => b.textContent.trim() === "重新生成"))
            timings.complete ??= ms;
          const alert = root.querySelector("[role=alert]");
          if (painted(alert))
            timings.failure ??= { ms, message: alert.innerText };
        }
        if (timings.complete === null && timings.failure === null)
          requestAnimationFrame(sample);
      }
      requestAnimationFrame(sample);
    });
    if (trial.min_interval_ms) {
      await delay(
        Math.max(0, previousSubmission + trial.min_interval_ms - Date.now()),
      );
    }
    const marker = values["transcript-start-marker"];
    if (marker && trial.load === "feed_transcript_backfill" &&
        ["source_and_link", "ranked_source_and_link"].includes(trial.measurement)) {
      // Submit shortly before the next scheduled job. The scorer verifies
      // actual start/end times separately from this pacing signal.
      const deadline = Date.now() + 20000;
      let submitAt;
      do {
        if (Date.now() >= deadline) throw Error("No upcoming transcript job");
        const next = existsSync(marker) ? Date.parse(readFileSync(marker, "utf8")) : NaN;
        submitAt = next - 120;
        if (submitAt > Date.now()) break;
        await delay(10);
      } while (true);
      await delay(submitAt - Date.now());
    }
    if (trial.model_socket && trial.load === "feed_transcript_backfill")
      result.model_at_submission = await modelObservation(trial.model_socket);
    previousSubmission = Date.now();
    await page.getByRole("button", { name: "提问", exact: true }).click();
    try {
      await page.waitForFunction(
        (measurement) =>
          window.personaTiming.complete !== null ||
          (measurement === "source_and_link" &&
            window.personaTiming.source !== null) ||
          (measurement === "ranked_source_and_link" &&
            window.personaRankingFinished === true) ||
          window.personaTiming.failure !== null,
        trial.measurement || "full_answer",
        { timeout: trial.timeout_ms },
      );
    } catch (e) {
      if (e.name !== "TimeoutError") throw e;
      result.timeout = true;
    }
    const timing = await page.evaluate(() => window.personaTiming);
    Object.assign(result, timing);
    if (rankedPreviewOnly)
      result.library_stages = await page.evaluate(
        () => window.personaLibraryStages || [],
      );
    const root = page.locator("#episode-copilot-workspace");
    if (sources && timing.preview_location?.sourceVersion) {
      const at = timing.preview_location;
      const ref =
        sources[[at.episodeId, at.sourceVersion, at.fragmentOrder].join("/")];
      const compact = (text) => text.replace(/\s+/gu, "");
      result.preview_verified = Boolean(
        ref &&
          ref.person_id === question.person_id &&
          String(ref.person_id) === at.personId &&
          compact(timing.preview || "").includes(compact(ref.text)) &&
          Boolean(timing.preview_excerpt) &&
          ref.text.includes(timing.preview_excerpt),
      );
      if (!result.preview_verified) {
        result.source = null;
        result.preview_error =
          "first source differs from frozen speaker or text";
      }
    }
    if (sources) {
      for (const frame of result.quotation_frames) {
        const at = frame.location;
        const ref =
          sources[[at.episodeId, at.sourceVersion, at.fragmentOrder].join("/")];
        const compact = (text) => text.replace(/\s+/gu, "");
        frame.verified = Boolean(
          ref &&
            ref.person_id === question.person_id &&
            String(ref.person_id) === at.personId &&
            compact(frame.text).includes(compact(ref.text)) &&
            Boolean(frame.excerpt) &&
            ref.text.includes(frame.excerpt),
        );
      }
    }
    result.final_text = await root.innerText();
    if (result.final_text.includes("未额外搜索网页"))
      result.actual_path = "library";
    else if (
      /公开外部来源|公开搜索失败|公开资料检索 Runtime 已就绪/.test(
        result.final_text,
      )
    )
      result.actual_path = "web";
    else result.actual_path = "unknown";
    if (values.streams && (timing.complete !== null || timing.failure || result.timeout)) {
      const captured = await page.evaluate(() => {
        if (!window.personaRecordedStream) return "";
        return Promise.race([
          window.personaRecordedStream,
          new Promise((resolve) => {
            setTimeout(() => resolve(window.personaStreamSnapshot?.() || ""), 1000);
          }),
        ]);
      });
      if (captured) {
        const bytes = Buffer.from(captured, "utf8");
        const file =
          createHash("sha256").update(trial.attempt).digest("hex") + ".sse";
        writeFileSync(join(values.streams, file), bytes, { mode: 0o600 });
        result.recorded_stream = file;
        // A timeout can interrupt a data line. Only complete lines can
        // establish whether this attempt actually started public research.
        const events = captured
          .slice(0, captured.lastIndexOf("\n") + 1)
          .split("\n")
          .filter((l) => l.startsWith("data: "))
          .map((l) => JSON.parse(l.slice(6)));
        result.recorded_terminal_event =
          events.findLast((event) => event.type === "complete" || event.type === "error")?.type ?? null;
        if (
          events.some(
            (e) =>
              e.stage === "research_runtime" || e.stage === "public_research",
          )
        )
          result.actual_path = "web";
        else if (events.some((e) => e.type === "complete"))
          result.actual_path = "library";
      }
    }
    const sourceButtons =
      (trial.measurement === "source_and_link" || rankedPreviewOnly) &&
      timing.preview_location?.sourceVersion
        ? root.locator("button[data-persona-evidence]").first()
        : root.locator("button").filter({ hasText: /打开来源/ });
    if (await sourceButtons.count()) {
      // Leave the failure visible if navigation times out before a target is observed.
      if (sources) result.link_verified = false;
      const index =
        timing.source === null
          ? 0
          : (trial.citation_index || 0) % (await sourceButtons.count());
      const button = sourceButtons.nth(index);
      result.chosen_source = await button.innerText();
      const label = await root.innerText();
      const tags = [
        ...label.matchAll(
          /\[库内 S(\d+)\] 单集 (\d+) · [^·\n]+ · 片段 (\d+) · 版本 ([^\s]+)/g,
        ),
      ];
      const meta = await button.evaluate((node) => ({ ...node.dataset }));
      const tag = meta.sourceVersion
        ? [null, null, meta.episodeId, meta.fragmentOrder, meta.sourceVersion]
        : tags[index];
      result.displayed_sources = await sourceButtons.evaluateAll((nodes) =>
        nodes.map((n) => ({ label: n.innerText, ...n.dataset })),
      );
      if (!tag) {
        result.link_error = "无法从显示的来源区匹配原文位置";
        return;
      }
      const before = await page.evaluate(
        () => performance.timeOrigin + performance.now(),
      );
      await button.click();
      const [, , ep, order, version] = tag;
      const selector =
        '[data-copilot-source="transcript"][data-copilot-episode-id="' +
        ep +
        '"] [data-fragment-order="' +
        order +
        '"]';
      await page.waitForFunction(
        ({ selector, version, order }) => {
          const node = document.querySelector(selector);
          if (!node) return false;
          // Same-episode citations locate in the transcript tab through URL
          // parameters. A cross-episode citation locates inside the assistant's
          // own reading area, whose container carries the verified version.
          const reading = node.closest("[data-copilot-reading]");
          const versionOk = reading
            ? reading.getAttribute("data-source-version") === version &&
              node.closest(`[data-reading-target]`) !== null
            : (() => {
                const params = new URLSearchParams(location.search);
                return (
                  params.get("source") === version &&
                  params.get("fragment") === order
                );
              })();
          if (!versionOk) return false;
          const rect = node.getBoundingClientRect();
          return rect.height > 0 && rect.top < innerHeight && rect.bottom > 0;
        },
        { selector, version, order },
        { timeout: 10000 },
      );
      const located = await page.evaluate(async (selector) => {
        await new Promise(requestAnimationFrame);
        return {
          at: performance.timeOrigin + performance.now(),
          text: document.querySelector(selector).innerText,
        };
      }, selector);
      result.link_ms = located.at - before;
      result.link_end_epoch_ms = located.at;
      result.located = {
        episode_id: Number(ep),
        fragment_order: Number(order),
        source_version: version,
        text: located.text,
      };
      if (sources) {
        const ref = sources[[Number(ep), version, Number(order)].join("/")];
        const compact = (text) => text.replace(/\s+/gu, "");
        result.link_verified = Boolean(
          ref &&
            ref.person_id === question.person_id &&
            compact(located.text).includes(compact(ref.text)),
        );
        if (
          !timing.preview_location?.sourceVersion &&
          result.link_verified &&
          index === 0
        ) {
          result.preview_verified = true;
          result.source = Math.round(located.at - timing.started_epoch_ms);
          result.first_source_observed_at = "verified_transcript_paint";
        }
        if (!result.link_verified) {
          result.link_error = "原文、归属或版本与冻结快照不一致";
          result.link_ms = null;
        }
      }
    }
  } finally {
    await page.close();
  }
}
try {
  for (const trial of plan) {
    if (completed.has(trial.attempt)) continue;
    if (interrupted || !browser.isConnected()) {
      throw Error("Browser session ended before the remaining trials were attempted.");
    }
    const question = questions.get(trial.question);
    if (!question || !trial.attempt || !trial.timeout_ms)
      throw Error("Incomplete trial definition");
    const key = JSON.stringify([trial.arm, trial.device, trial.origin]);
    const warm = trial.browser_state === "warm";
    let context = warm && warmContexts.get(key);
    if (!context) {
      context = await browser.newContext(
        trial.device === "mobile"
          ? devices["Pixel 7"]
          : { viewport: { width: 1440, height: 900 } },
      );
      if (warm && trial.pair) {
        // Resuming an interrupted pair: rewarm the page, never replay a model request.
        const initial = await context.newPage();
        await initial.goto(new URL("/episodes/" + question.episode_id + "?assistant=1", trial.origin).href);
        await initial.getByRole("textbox", { name: "向单集助手提问" }).waitFor();
        await initial.close();
        trial.rewarmed = true;
      }
      if (warm || trial.pair) warmContexts.set(key, context);
    }
    const result = { ...trial, started_at: new Date().toISOString() };
    try {
      if (trial.model_socket)
        result.model_before = await modelObservation(trial.model_socket);
      await measure(context, trial, question, result);
    } catch (e) {
      result.error = e.message;
    } finally {
      if (trial.model_socket)
        result.model_after = await modelObservation(trial.model_socket);
      if ((trial.pair ? warm : !warm) && browser.isConnected()) {
        await context.close();
        if (trial.pair) warmContexts.delete(key);
      }
    }
    appendFileSync(values.output, JSON.stringify(result) + "\n", {
      mode: 0o600,
    });
    console.log(
      result.attempt,
      result.timeout
        ? "timeout"
        : result.error || result.failure
          ? "failed"
          : "completed",
    );
  }
} finally {
  process.off("SIGINT", interrupt);
  process.off("SIGTERM", interrupt);
  await browser.close();
}
