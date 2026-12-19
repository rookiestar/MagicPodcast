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

const require = createRequire(import.meta.url);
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
// mark = { selectors: [...], text?: bool, anchor?: "top"|"bottom" }
function installSampler(marks) {
  const markList = Object.entries(marks).map(([name, mark]) => ({
    name,
    kind: mark.text ? "text" : "rect",
    anchor: mark.anchor ?? "top",
    selectors: mark.selectors ?? [mark.selector],
  }));
  window.__layoutTrace = { marks: markList.map((m) => m.name), frames: [] };
  let pending = false;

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
        r.width > 0 && r.height > 0 && r.bottom > 0 && r.top < innerHeight);
      if (rect) {
        return {
          top: Math.round((rect.top + scrollY) * 10) / 10,
          text: node.textContent.trim().slice(0, 24),
        };
      }
    }
    return null;
  }

  function sample(now) {
    pending = false;
    try {
    sampleBody(now);
    } catch {
      // 单帧采样异常不应中断整条轨迹，下一帧继续。
    }
    if (frames.length < 6000 && !window.__layoutTraceStopped && !pending) {
      pending = true;
      requestAnimationFrame(sample);
    }
  }

  function sampleBody(now) {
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
        if (!selector) continue;
        let element = null;
        try {
          element = document.querySelector(selector);
        } catch {
          element = null;
        }
        if (!element) continue;
        if (mark.kind === "text") {
          const textValue = readTextMark(element);
          if (textValue) { value = textValue; break; }
          continue;
        }
        if (!element.checkVisibility?.({ opacityProperty: true, visibilityProperty: true, contentVisibilityAuto: true })) continue;
        const rect = element.getBoundingClientRect();
        if (rect.width === 0 && rect.height === 0) continue;
        value = {
          top: Math.round((rect.top + scrollY) * 10) / 10,
          left: Math.round(rect.left * 10) / 10,
          height: Math.round(rect.height * 10) / 10,
          width: Math.round(rect.width * 10) / 10,
        };
        break;
      }
      frame.marks[mark.name] = value;
    }
    const frames = window.__layoutTrace.frames;
    const last = frames[frames.length - 1];
    if (!last ||
        JSON.stringify(frame.marks) !== JSON.stringify(last.marks) ||
        last.scrollY !== frame.scrollY || last.vh !== frame.vh) {
      frames.push(frame);
    }
    const lastPushed = frames[frames.length - 1];
    const heartbeatDue = !lastPushed || frame.t - lastPushed.t >= 200;
    if (heartbeatDue ||
        JSON.stringify(frame.marks) !== JSON.stringify(last?.marks) ||
        last?.scrollY !== frame.scrollY || last?.vh !== frame.vh) {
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

async function captureShots(browser, scenario, viewport, outDir) {
  const shots = {};
  const delays = (scenario.delay ?? []).map((r) => r.ms);
  const minDelay = delays.length ? Math.min(...delays) : 600;
  const maxDelay = delays.length ? Math.max(...delays) : 600;
  const times = scenario.shotTimes ?? {};
  for (const visit of scenario.shots ?? []) {
    const shotContext = await browser.newContext({
      viewport,
      deviceScaleFactor: 2,
      reducedMotion: scenario.reducedMotion ? "reduce" : "no-preference",
      locale: "zh-CN",
    });
    const shotPage = await shotContext.newPage();
    blockAssets(shotPage, scenario);
    const at = times[visit] ?? (visit === "early" ? 140
      : visit === "waiting" ? Math.max(200, Math.round(minDelay * 0.55))
      : maxDelay + 900);
    await shotPage.goto(new URL(scenario.path, scenario.baseUrl).href, { waitUntil: "commit" });
    await shotPage.waitForTimeout(at);
    const file = join(outDir, `${visit}.png`);
    await shotPage.screenshot({ path: file });
    shots[visit] = file;
    await shotPage.close();
    await shotContext.close();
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
  scenario.baseUrl = values["base-url"];
  const viewport = VIEWPORTS[scenario.viewport] ?? VIEWPORTS["1440"];
  const outDir = resolve(values["out-dir"], values.scenario);
  mkdirSync(outDir, { recursive: true });

  const browser = await chromium.launch();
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

  writeDelayConfig(scenario, values["delay-config"]);
  blockAssets(page, scenario);

  await page.addInitScript(installSampler, scenario.marks);
  await page.goto(new URL(scenario.path, values["base-url"]).href, { waitUntil: "commit" });
  await page.waitForTimeout(scenario.settleMs ?? 4500);
  const trace = await page.evaluate(() => {
    window.__layoutTraceStopped = true;
    return window.__layoutTrace;
  });

  // 完成时刻：loadedMark 元素（只在数据到达后渲染）首次出现的帧。
  let loadedAt = null;
  if (scenario.loadedMark) {
    const firstFrame = trace.frames.find((frame) => frame.marks[scenario.loadedMark]);
    loadedAt = firstFrame?.t ?? null;
  }
  const jumpMarks = scenario.jumpMarks ?? [];
  const jumps = jumpMarks.map((name) =>
    summarizeJump(trace.frames, name, loadedAt ?? trace.frames[trace.frames.length - 1]?.t ?? 0));

  const shots = await captureShots(browser, scenario, viewport, outDir);

  const report = {
    scenario: values.scenario,
    baseUrl: values["base-url"],
    viewport,
    throttle: values.throttle,
    path: scenario.path,
    loadedAt,
    jumps,
    marksFinal: trace.frames[trace.frames.length - 1]?.marks ?? {},
    frameCount: trace.frames.length,
    docHeightFinal: trace.frames[trace.frames.length - 1]?.docHeight ?? null,
    horizontalOverflow: await page.evaluate(() =>
      document.documentElement.scrollWidth > document.documentElement.clientWidth).catch(() => null),
    shots,
    trace,
  };
  writeFileSync(join(outDir, "report.json"), JSON.stringify(report, null, 1));
  console.log(JSON.stringify({ scenario: values.scenario, jumps, overflow: report.horizontalOverflow, shots: Object.keys(shots) }, null, 1));
  await browser.close();
}

main().catch((error) => {
  console.error("scenario-runner stopped:", error.stack ?? error.message);
  process.exitCode = 1;
});
