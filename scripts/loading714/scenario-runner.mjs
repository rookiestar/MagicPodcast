#!/usr/bin/env node
// 加载体验专项（#714）场景驱动器。
//
// 用真实 Chromium 打开页面，对指定接口注入延迟/阻断，逐帧记录关键元素的
// 位置轨迹与阶段截图（初入/持续等待/完成），用于前后对照（位移、连续换版、
// 可读时间、横向溢出）。
//
// 用法：
//   NODE_PATH=<playwright 目录> node scripts/loading714/scenario-runner.mjs \
//     --base-url http://127.0.0.1:13314 --scenario podcasts-390 --out-dir <目录>
//
// 场景定义见 scripts/loading714/scenarios.mjs。

import { createRequire } from "node:module";
import { mkdirSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";
import { SCENARIOS } from "./scenarios.mjs";

function loadPlaywright() {
  for (const from of [import.meta.url, join(process.cwd(), "package.json")]) {
    try {
      return createRequire(from)("playwright");
    } catch {
      /* try next */
    }
  }
  throw new Error("playwright 未找到：请先安装（NODE_PATH 或本地 node_modules）");
}
const { chromium } = loadPlaywright();

const VIEWPORTS = {
  "320": { width: 320, height: 844 },
  "390": { width: 390, height: 844 },
  "767": { width: 767, height: 900 },
  "768": { width: 768, height: 1000 },
  "1440": { width: 1440, height: 900 },
  "1728": { width: 1728, height: 1000 },
};

// 逐帧采样器（注入页面）：记录标记元素相对文档的几何位置（含滚动补偿）。
// mark = { selectors: [...], text?: bool }
function installSampler(marks) {
  const markList = Object.entries(marks).map(([name, mark]) => ({
    name,
    kind: mark.text ? "text" : "rect",
    selectors: mark.selectors ?? [mark.selector],
  }));
  window.__layoutTrace = { marks: markList.map((m) => m.name), frames: [] };
  const frames = window.__layoutTrace.frames;

  function readTextMark(element) {
    const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
    let node;
    while ((node = walker.nextNode())) {
      if (!node.textContent.trim()) continue;
      const parent = node.parentElement;
      if (!parent.checkVisibility?.({ opacityProperty: true, visibilityProperty: true })) continue;
      const range = document.createRange();
      range.selectNodeContents(node);
      const rect = [...range.getClientRects()].find((r) =>
        r.width > 0 && r.height > 0 && r.bottom > 0 && r.top < innerHeight && r.right > 0 && r.left < innerWidth);
      if (rect) {
        return {
          top: Math.round((rect.top + scrollY) * 10) / 10,
          text: node.textContent.trim().slice(0, 24),
        };
      }
    }
    return null;
  }

  function sample() {
    if (window.__layoutTraceStopped || frames.length >= 6000) return;
    sampleBody();
    requestAnimationFrame(sample);
  }

  function sampleBody() {
    const frame = {
      t: Math.round(performance.now() * 10) / 10,
      vh: innerHeight,
      vw: innerWidth,
      scrollY: Math.round(scrollY),
      docHeight: Math.round(document.documentElement.scrollHeight),
      marks: {},
    };
    for (const mark of markList) {
      let value = null;
      for (const selector of mark.selectors) {
        for (const element of document.querySelectorAll(selector)) {
          if (!element.checkVisibility({ opacityProperty: true, visibilityProperty: true, contentVisibilityAuto: true })) continue;
          if (mark.kind === "text") {
            value = readTextMark(element);
          } else {
            const rect = element.getBoundingClientRect();
            if (rect.width <= 0 || rect.height <= 0) continue;
            value = {
              top: Math.round((rect.top + scrollY) * 10) / 10,
              left: Math.round(rect.left * 10) / 10,
              height: Math.round(rect.height * 10) / 10,
              width: Math.round(rect.width * 10) / 10,
            };
          }
          if (value) break;
        }
        if (value) break;
      }
      frame.marks[mark.name] = value;
    }
    const last = frames.at(-1);
    if (!last || frame.t - last.t >= 200 ||
        JSON.stringify(frame.marks) !== JSON.stringify(last.marks) ||
        last.scrollY !== frame.scrollY || last.vh !== frame.vh) {
      frames.push(frame);
    }
  }
  requestAnimationFrame(sample);
}

// jump 摘要：waiting 阶段稳定值 vs loaded 阶段最终值的位移，及 waiting 阶段换版次数。
function summarizeJump(frames, markName, loadedAt) {
  const waiting = [];
  const loaded = [];
  for (const frame of frames) {
    const value = frame.marks[markName];
    if (!value || value.top == null) continue;
    (loadedAt != null && frame.t >= loadedAt ? loaded : waiting).push(value);
  }
  if (!waiting.length || !loaded.length) {
    return { mark: markName, waitingTop: null, loadedTop: null, jump: null,
      note: waiting.length ? "loaded 阶段未出现" : "waiting 阶段未出现" };
  }
  let stableWaiting = waiting[waiting.length - 1];
  for (let i = waiting.length - 1; i >= 0; i -= 1) {
    const candidate = waiting[i].top;
    const repeats = waiting.filter((v) => v.top === candidate).length;
    if (repeats >= 3 || waiting.length < 4) { stableWaiting = waiting[i]; break; }
  }
  const distinctWaiting = [...new Set(waiting.map((v) => v.top))];
  const drift = distinctWaiting.length
    ? Math.round((Math.max(...distinctWaiting) - Math.min(...distinctWaiting)) * 10) / 10
    : 0;
  return {
    mark: markName,
    waitingTop: stableWaiting.top,
    loadedTop: loaded[loaded.length - 1].top,
    jump: Math.round((loaded[loaded.length - 1].top - stableWaiting.top) * 10) / 10,
    // 内容未到齐期间同一元素的位置漂移总量（0 = 原位衔接，无中途换版）。
    waitingDrift: drift,
    waitingVersions: distinctWaiting.length,
    waitingTops: distinctWaiting,
  };
}

// 延迟经 delay-proxy 注入（服务端取数与浏览器同源代理都经过它），
// 这里只负责把场景规则写入代理读取的配置文件。
function writeDelayConfig(scenario, configPath) {
  const config = {};
  for (const rule of scenario.delay ?? []) {
    config[rule.match] = rule.ms;
  }
  for (const match of scenario.blockApi ?? []) {
    config[match] = "abort";
  }
  writeFileSync(configPath, JSON.stringify(config, null, 1));
}

function blockAssets(page, scenario) {
  for (const match of scenario.blockAssets ?? []) {
    void page.route(match, (route) => route.abort("failed"));
  }
}

async function captureShots(page, scenario, outDir) {
  const shots = {};
  const delays = (scenario.delay ?? []).map((r) => r.ms);
  const minDelay = delays.length ? Math.min(...delays) : 600;
  const maxDelay = delays.length ? Math.max(...delays) : 600;
  const times = scenario.shotTimes ?? {};
  // 在同一次导航上取样，避免把不同响应顺序的截图拼成一次过渡。
  const schedule = (scenario.shots ?? []).map(visit => ({
    visit, at: times[visit] ?? (visit === "early" ? 140
      : visit === "waiting" ? Math.max(200, Math.round(minDelay * 0.55))
      : maxDelay + 900),
  })).sort((a, b) => a.at - b.at);
  const start = performance.now();
  for (const { visit, at } of schedule) {
    await page.waitForTimeout(Math.max(0, at - (performance.now() - start)));
    const file = join(outDir, `${visit}.png`);
    await page.screenshot({ path: file });
    shots[visit] = file;
  }
  return shots;
}

async function main() {
  const { values } = parseArgs({
    options: {
      "base-url": { type: "string", default: "http://127.0.0.1:13314" },
      scenario: { type: "string", required: true },
      "out-dir": { type: "string", default: "/tmp/loading714/run" },
      "delay-config": { type: "string", default: "/tmp/loading714/delay-config.json" },
      throttle: { type: "string", default: "none" }, // none | slow3g
    },
  });
  const scenario = SCENARIOS[values.scenario];
  if (!scenario) {
    console.error(`Unknown scenario: ${values.scenario}. Known: ${Object.keys(SCENARIOS).join(", ")}`);
    process.exitCode = 1;
    return;
  }
  for (const name of [scenario.loadedMark, ...(scenario.requiredMarks ?? []),
    ...(scenario.jumpMarks ?? []), ...Object.values(scenario.jumpAfter ?? {})]) {
    if (!scenario.marks[name]) throw Error(`场景未定义标记 ${name}`);
  }
  scenario.baseUrl = values["base-url"];
  const viewport = VIEWPORTS[scenario.viewport] ?? VIEWPORTS["1440"];
  const outDir = resolve(values["out-dir"], values.scenario);
  mkdirSync(outDir, { recursive: true });

  const browser = await chromium.launch();
  try {
    const context = await browser.newContext({
      viewport,
      deviceScaleFactor: 2,
      reducedMotion: scenario.reducedMotion ? "reduce" : "no-preference",
      locale: "zh-CN",
    });
    const page = await context.newPage();

    if (values.throttle === "slow3g") {
      const cdp = await context.newCDPSession(page);
      await cdp.send("Network.enable");
      await cdp.send("Network.emulateNetworkConditions", {
        offline: false,
        latency: 180,
        downloadThroughput: (1.6 * 1024 * 1024) / 8,
        uploadThroughput: (750 * 1024) / 8,
      });
    }

    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    writeDelayConfig(scenario, values["delay-config"]);
    blockAssets(page, scenario);

    await page.addInitScript(installSampler, scenario.marks);
    await page.goto(new URL(scenario.path, values["base-url"]).href, { waitUntil: "commit" });
    const [shots] = await Promise.all([
      captureShots(page, scenario, outDir),
      page.waitForTimeout(scenario.settleMs ?? 4500),
    ]);
    const trace = await page.evaluate(() => {
      window.__layoutTraceStopped = true;
      return window.__layoutTrace;
    });

    // 完成时刻：loadedMark 元素（只在数据到达后渲染）首次出现的帧。
    const firstSeen = Object.fromEntries(Object.keys(scenario.marks).map((name) =>
      [name, trace.frames.find((frame) => frame.marks[name])?.t ?? null]));
    const loadedAt = firstSeen[scenario.loadedMark] ?? null;
    for (const name of [scenario.loadedMark, ...(scenario.requiredMarks ?? [])]) {
      if (!trace.frames.at(-1)?.marks[name]) errors.push(`缺少可见完成标记 ${name}`);
    }
    if (scenario.expectedStages) {
      for (const [name, expected] of Object.entries(scenario.expectedStages)) {
        if ((firstSeen[name] != null) !== expected) errors.push(`等待阶段异常 ${name}`);
      }
    }
    if (scenario.order) {
      const [first, second] = scenario.order;
      if (!(firstSeen[first] < firstSeen[second])) errors.push(`返回顺序不符 ${first} → ${second}`);
    }
    const jumps = (scenario.jumpMarks ?? []).map((name) =>
      summarizeJump(trace.frames, name, firstSeen[scenario.jumpAfter?.[name] ?? scenario.loadedMark]));


    const report = {
      scenario: values.scenario,
      baseUrl: values["base-url"],
      viewport,
      throttle: values.throttle,
      path: scenario.path,
      loadedAt,
      firstSeen,
      errors,
      jumps,
      marksFinal: trace.frames[trace.frames.length - 1]?.marks ?? {},
      frameCount: trace.frames.length,
      docHeightFinal: trace.frames[trace.frames.length - 1]?.docHeight ?? null,
      horizontalOverflow: await page.evaluate(() =>
        document.documentElement.scrollWidth > document.documentElement.clientWidth).catch(() => null),
      shots,
      trace,
    };
    if (report.horizontalOverflow !== false) errors.push("横向溢出或页面不可用");
    if (errors.length) {
      console.error(errors);
      process.exitCode = 1;
    }
    writeFileSync(join(outDir, "report.json"), JSON.stringify(report, null, 1));
    console.log(JSON.stringify({ scenario: values.scenario, jumps, overflow: report.horizontalOverflow, shots: Object.keys(shots) }, null, 1));
  } finally {
    writeDelayConfig({}, values["delay-config"]);
    await browser.close();
  }
}

main().catch((error) => {
  console.error("scenario-runner stopped:", error.stack ?? error.message);
  process.exitCode = 1;
});
