// Real-browser check of the persona benchmark's visible-text sampling and the
// #580 first-answer rules: offscreen, occluded, visible-after-scroll and
// initially visible paragraphs, plus content that must never stop the clock
// (progress text, bare quotes, source labels, non-answering text).
//
// The sampling callback is extracted verbatim from persona-browser-benchmark.mjs
// and run in a real Chromium against a controlled answer page, then scored with
// persona-evaluation.py, covering sampling, review and scoring end to end.
//
// Usage: node scripts/test-persona-viewport-sampling.mjs
// PERSONA_CHROMIUM selects the Chromium executable; PERSONA_PLAYWRIGHT points
// at a directory containing playwright-core when plain resolution fails.
import { createRequire } from "node:module";
import { readFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { spawnSync } from "node:child_process";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import assert from "node:assert/strict";

const here = dirname(fileURLToPath(import.meta.url));
const benchmarkSource = readFileSync(
  join(here, "persona-browser-benchmark.mjs"),
  "utf8",
);

// Extract the sampling callback the benchmark injects with page.evaluate, so
// this check always exercises the exact production sampler, never a copy.
const marker =
  'page.evaluate(() => {\n      const root = document.querySelector("#episode-copilot-workspace");';
const start = benchmarkSource.indexOf(marker);
assert(start >= 0, "sampling callback not found in persona-browser-benchmark.mjs");
const bodyStart = start + "page.evaluate(".length;
let depth = 0;
let bodyEnd = -1;
for (let i = bodyStart; i < benchmarkSource.length; i++) {
  if (benchmarkSource[i] === "{") depth++;
  else if (benchmarkSource[i] === "}") {
    depth--;
    if (depth === 0) {
      bodyEnd = i + 1;
      break;
    }
  }
}
assert(bodyEnd > 0, "unbalanced sampling callback in persona-browser-benchmark.mjs");
const sampler = new Function(
  "return (" + benchmarkSource.slice(bodyStart, bodyEnd) + ");",
)();

const playwrightDir = process.env.PERSONA_PLAYWRIGHT;
const requireFrom = playwrightDir
  ? createRequire(join(playwrightDir, "package.json"))
  : createRequire(import.meta.url);
const { chromium } = requireFrom(
  playwrightDir ? join(playwrightDir, "playwright-core") : "playwright-core",
);

const replica = `<!doctype html><html lang="zh-CN"><meta charset="utf-8">
<body style="margin:0">
<div id="episode-copilot-workspace" style="position:relative;padding:10px">
  <button aria-label="提问" id="ask">提问</button>
  <div role="status" style="visibility:hidden">正在搜索库内资料…</div>
  <div class="copilotConversation" style="position:relative;height:560px;overflow-y:auto;border:1px solid #ccc">
    <div class="copilotAnswer">
      <p id="empty" style="visibility:hidden;margin:0;padding:0;font-size:0;line-height:0;height:0"> </p>
      <p id="distractor" style="visibility:hidden;margin:0;padding:4px">相关但未答题的背景文字</p>
      <p id="first" style="visibility:hidden;margin:0;padding:4px">起初可见且回答了问题的正文</p>
      <p id="covered" style="visibility:hidden;margin:0;padding:4px">被遮挡的回答正文</p>
      <div style="height:470px"></div>
      <p id="offscreen" style="visibility:hidden;margin:0;padding:4px">已排版但始终在屏幕外的正文</p>
      <p id="later" style="visibility:hidden;margin:0;padding:4px">遮挡解除后到达的后续文字</p>
    </div>
    <div id="overlay" style="position:absolute;left:0;right:0;background:#333;display:none;z-index:50"></div>
  </div>
  <button data-persona-evidence data-person-id="7" data-episode-id="8"
    data-source-version="v1" data-fragment-order="3" style="margin-top:8px">
    <span class="copilotEvidenceText">某某主持人 被折叠引文不是回答正文</span></button>
  <button id="regen" style="display:none">重新生成</button>
</div>
<script>window.stage = (ms, fn) => setTimeout(fn, ms);</script>
</body></html>`;

// Stage sources are reconstructed inside the page. All paragraphs keep their
// layout from the start (visibility only), so reveals never shift the
// geometry. An empty card is painted first and must leave no record; the
// distractor becomes visible before the answering paragraph,
// the overlay sits over the covered paragraph before it renders, and the
// reveals (scroll, overlay removal) happen well after painting. The sampler
// recomputes visibility when text or scroll changes, so the later paragraph
// delivers the frame that captures the occlusion being lifted while the
// covered paragraph is still on screen.
const stages = [
  [30, "document.getElementById('empty').style.visibility = 'visible'"],
  [80, "document.getElementById('distractor').style.visibility = 'visible'"],
  [130, "document.querySelector('[role=status]').style.visibility = 'visible'"],
  [180, `
    const target = document.getElementById('covered');
    const overlay = document.getElementById('overlay');
    overlay.style.top = target.offsetTop + 'px';
    overlay.style.height = target.offsetHeight + 'px';
    overlay.style.display = 'block';
  `],
  [240, "document.getElementById('first').style.visibility = 'visible'"],
  [300, "document.getElementById('covered').style.visibility = 'visible'"],
  [380, "document.getElementById('offscreen').style.visibility = 'visible'"],
  [1000, "document.querySelector('.copilotConversation').scrollTop = 30"],
  [1300, "document.getElementById('overlay').style.display = 'none'"],
  [1400, "document.getElementById('later').style.visibility = 'visible'"],
  [1700, "document.getElementById('regen').style.display = 'block'"],
];

const browser = await chromium.launch({
  executablePath: process.env.PERSONA_CHROMIUM || undefined,
});
try {
  const context = await browser.newContext({
    viewport: { width: 1200, height: 800 },
  });
  const page = await context.newPage();
  await page.setContent(replica);
  await page.evaluate(sampler);
  await page.evaluate((stages) => {
    for (const [ms, source] of stages) {
      window.stage(ms, new Function(source));
    }
  }, stages);
  await page.getByRole("button", { name: "提问" }).click();
  await page.waitForFunction(
    () => window.personaTiming && window.personaTiming.complete !== null,
    undefined,
    { timeout: 20000 },
  );
  const timing = await page.evaluate(() => window.personaTiming);
  await context.close();

  const findFrame = (frames, needle) =>
    frames.find((f) => f.text.includes(needle));

  // The empty card is painted before any text, yet produces no record: the
  // first painted and the first visible frames hold the distractor alone.
  for (const frames of [timing.paragraphs, timing.viewport_paragraphs]) {
    assert.equal(
      frames[0]?.text,
      "相关但未答题的背景文字",
      "an empty card produced the first paragraph record",
    );
  }
  assert(
    timing.paragraphs.every((f) => f.text.trim()),
    "an empty card produced a paragraph record",
  );
  // Painted record: every paragraph renders, in appearance order.
  for (const needle of ["相关但未答题", "起初可见", "屏幕外", "被遮挡", "后续文字"]) {
    assert(findFrame(timing.paragraphs, needle), "painted record misses " + needle);
  }
  // Progress text, bare quotes and source labels are not answer paragraphs.
  for (const needle of ["正在搜索", "被折叠引文"]) {
    assert(!findFrame(timing.paragraphs, needle), "non-answer text leaked into paragraphs: " + needle);
    assert(!findFrame(timing.viewport_paragraphs, needle), "non-answer text leaked into viewport: " + needle);
  }

  // Initially visible: the earlier non-answering text is on screen first, and
  // the answering paragraph joins it within one frame of being painted.
  const initial = timing.viewport_paragraphs[0];
  assert(initial, "no initial viewport record");
  assert(initial.text.includes("相关但未答题"), "non-answering text missing from first viewport frame");
  assert(!initial.text.includes("起初可见"), "answering text appeared before it was rendered");
  const answerPainted = findFrame(timing.paragraphs, "起初可见").ms;
  const answerVisible = findFrame(timing.viewport_paragraphs, "起初可见");
  assert(answerVisible, "answering paragraph never became visible");
  assert(
    answerVisible.ms - answerPainted < 400,
    "initially visible text entered the viewport record late: " +
      answerVisible.ms + " vs painted " + answerPainted,
  );

  // Offscreen: painted before the scroll, visible only after it.
  const offscreenPainted = findFrame(timing.paragraphs, "屏幕外").ms;
  const offscreenVisible = findFrame(timing.viewport_paragraphs, "屏幕外");
  assert(offscreenVisible, "offscreen paragraph never became visible");
  assert(
    offscreenVisible.ms > offscreenPainted + 300,
    "offscreen text was treated as visible when painted: " +
      offscreenVisible.ms + " vs " + offscreenPainted,
  );
  assert(
    timing.viewport_paragraphs
      .filter((f) => f.text.includes("屏幕外"))
      .every((f) => f.ms > 800),
    "offscreen text appeared in a viewport frame before the scroll",
  );

  // Occluded: rendered under the overlay, visible only after the overlay is
  // lifted and later text triggers a fresh visibility pass.
  const coveredPainted = findFrame(timing.paragraphs, "被遮挡").ms;
  const coveredVisible = findFrame(timing.viewport_paragraphs, "被遮挡");
  assert(coveredVisible, "occluded paragraph never became visible");
  assert(
    coveredVisible.ms > coveredPainted + 500 && coveredVisible.ms > 1200,
    "occluded text was treated as visible: " +
      coveredVisible.ms + " vs " + coveredPainted,
  );

  // Scoring on the same record: only the confirmed answering paragraph stops
  // the clock — not the earlier non-answering text, and not the offscreen
  // paragraph's layout time. Reviews confirm the recorded frame text, exactly
  // like the production blind review.
  const digest = (needle) =>
    createHash("sha256")
      .update(findFrame(timing.viewport_paragraphs, needle).text)
      .digest("hex");
  const row = {
    attempt: "harness",
    question: "q",
    actual_path: "library",
    preview_verified: true,
    paragraphs: timing.paragraphs,
    viewport_paragraphs: timing.viewport_paragraphs,
  };
  const scored = spawnSync(
    "python3",
    [
      "-c",
      `
import importlib.util, json, sys
spec = importlib.util.spec_from_file_location("pe", ${JSON.stringify(join(here, "persona-evaluation.py"))})
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
row = json.loads(sys.argv[1])
for name in ("answer", "distractor", "offscreen"):
    clone = json.loads(json.dumps(row))
    mod.apply_frame_reviews([clone], [{
        "attempt": "harness", "status": "supported", "reviewer": "harness",
        "reason": "确认该段回答问题并带正确出处",
        "paragraph_sha256": sys.argv[2 + ["answer", "distractor", "offscreen"].index(name)],
    }])
    print(name, clone["effective_answer_ms"], clone.get("effective_answer_gap"))
`,
      JSON.stringify(row),
      digest("起初可见"),
      digest("相关但未答题"),
      digest("屏幕外"),
    ],
    { encoding: "utf8" },
  );
  assert.equal(scored.status, 0, "scoring failed: " + scored.stderr);
  const results = Object.fromEntries(
    scored.stdout.trim().split("\n").map((line) => line.split(" ")),
  );
  const answerMs = Number(results["answer"]);
  const distractorMs = Number(results["distractor"]);
  const offscreenScored = Number(results["offscreen"]);
  assert(
    answerMs > distractorMs,
    "the non-answering text stopped the clock: scored " +
      answerMs + " against distractor " + distractorMs,
  );
  assert(
    offscreenScored >= offscreenVisible.ms,
    "offscreen text was scored at its layout time: " +
      offscreenScored + " < visible " + offscreenVisible.ms,
  );

  console.log(
    JSON.stringify(
      {
        painted_paragraphs: timing.paragraphs.length,
        viewport_frames: timing.viewport_paragraphs.length,
        answer_visible_ms: answerMs,
        distractor_visible_ms: distractorMs,
        offscreen_painted_ms: offscreenPainted,
        offscreen_visible_ms: offscreenVisible.ms,
        covered_painted_ms: coveredPainted,
        covered_visible_ms: coveredVisible.ms,
      },
      null,
      2,
    ),
  );
  console.log("viewport sampling and first-answer scoring verified");
} finally {
  await browser.close();
}
