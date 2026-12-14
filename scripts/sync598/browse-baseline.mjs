#!/usr/bin/env node
// sync598 浏览基线探针：#598 规定的五个可见终点，冷开/回访各 ≥20 次。
//
// 终点与计时定义沿用 scripts/performance-baseline.mjs（2026-12-11 基线）：
//   1. 首页 · 报告正文        path "/"      selector .workflow-report-body
//   2. 首页 · 最近更新首条    path "/"      selector .discovery-candidate-card a
//   3. Inbox · 首条           path "/inbox"
//   4. 我的播客 · 首个标题    path "/podcasts"
//   5. 节目详情 · 首个单集    path "/podcasts/:id"
// 计时从导航开始（content observer 采样文字矩形与视口相交），输出
// 中位数 / P95 / 最大值 / 失败数（失败保留在分母），并记录同期文档与 API 耗时。
//
// 用法：
//   node scripts/sync598/browse-baseline.mjs --base-url http://127.0.0.1:13190 \
//     --label idle --runs 20 --out /path/to/idle.json [--timeout-ms 12000] \
//     [--podcast-path /podcasts/123] [--probe-api /api/v1/discovery/candidates?limit=5&view=summary]
//
// 浏览器执行文件优先取 PERSONA_CHROMIUM 环境变量，其次 playwright 默认解析。

import { createRequire } from "node:module";
import { performance } from "node:perf_hooks";
import { setTimeout as delay } from "node:timers/promises";
import { writeFileSync, mkdirSync } from "node:fs";
import { dirname } from "node:path";
import { parseArgs } from "node:util";

const VIEWPORT = { width: 1440, height: 900 };
const RESOURCE_WINDOW_MS = 1500;

function round(value) {
  return Math.round(value * 10) / 10;
}

function summarize(rows) {
  const values = rows.filter((row) => row.ok).map((row) => row.ms).sort((a, b) => a - b);
  const middle = (values.length - 1) / 2;
  return {
    total: rows.length,
    failures: rows.length - values.length,
    medianMs: values.length ? round((values[Math.floor(middle)] + values[Math.ceil(middle)]) / 2) : null,
    p95Ms: values.length ? round(values[Math.ceil(values.length * 0.95) - 1]) : null,
    maxMs: values.at(-1) ?? null,
  };
}

// Runs in Chromium：以文字节点的矩形判断“真正进入视口且可见”。
// 计时零点取 navigation start（与文档 TTFB 同基准）。
function installContentObserver({ endpoints, timeoutMs }) {
  performance.setResourceTimingBufferSize(2000);
  const marks = Object.fromEntries(Object.keys(endpoints).map((key) => [key, null]));
  window.auditContent = marks;
  function sample(now) {
    {
      for (const [name, selector] of Object.entries(endpoints)) {
        if (marks[name] !== null) continue;
        for (const element of document.querySelectorAll(selector)) {
          const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
          let node;
          while ((node = walker.nextNode())) {
            const parent = node.parentElement;
            if (!node.textContent.trim() ||
                !parent.checkVisibility({ opacityProperty: true, visibilityProperty: true, contentVisibilityAuto: true })) continue;
            const range = document.createRange();
            range.selectNodeContents(node);
            const visible = [...range.getClientRects()].some((rect) =>
              rect.width > 0 && rect.height > 0 && rect.top < innerHeight &&
              rect.bottom > 0 && rect.left < innerWidth && rect.right > 0);
            if (visible) {
              marks[name] = Math.round((now - start0()) * 10) / 10;
              break;
            }
          }
          if (marks[name] !== null) break;
        }
      }
    }
    if (now < timeoutMs * 2 && Object.values(marks).some((mark) => mark === null)) {
      requestAnimationFrame(sample);
    }
  }
  function start0() {
    const nav = performance.getEntriesByType("navigation")[0];
    return nav ? nav.startTime : 0;
  }
  requestAnimationFrame(sample);
}

function readBrowserTimings() {
  const record = (entry) => ({
    url: entry.name,
    status: entry.responseStatus,
    ttfbMs: entry.responseStart,
    totalMs: entry.responseEnd,
  });
  const document = performance.getEntriesByType("navigation")[0];
  return {
    marks: window.auditContent ?? {},
    document: document ? record(document) : null,
    api: performance.getEntriesByType("resource")
      .filter((entry) => entry.name.includes("/api/"))
      .map((entry) => ({ path: new URL(entry.name).pathname + new URL(entry.name).search, ...record(entry) })),
  };
}

async function visit(browser, baseUrl, target, timeoutMs) {
  const context = target.warmContext ?? (await browser.newContext({ viewport: VIEWPORT }));
  const page = await context.newPage();
  const failures = new Set();
  const apiTimings = [];
  let backgroundErrors = 0;
  const baseOrigin = new URL(baseUrl).origin;
  const apiRegex = /^\/api\//;
  // 只有页面主 API（target.apis）或文档本身出错才算失败；
  // 其他背景 4xx（如空闲时的同步任务轮询 404）只计数，不判失败。
  const critical = (url, resourceType) =>
    url.origin === baseOrigin &&
    (target.apis?.test(url.pathname) || resourceType === "document");
  page.on("response", (response) => {
    const url = new URL(response.url());
    if (url.origin === baseOrigin && apiRegex.test(url.pathname)) {
      apiTimings.push({ path: url.pathname, status: response.status() });
    }
    if (response.status() >= 400 && url.origin === baseOrigin) {
      if (critical(url, response.request().resourceType())) failures.add("http_error");
      else backgroundErrors += 1;
    }
  });
  page.on("requestfailed", (request) => {
    if (request.failure()?.errorText === "net::ERR_ABORTED") return;
    const url = new URL(request.url());
    if (url.origin === baseOrigin) {
      if (critical(url, request.resourceType())) failures.add("network_error");
      else backgroundErrors += 1;
    }
  });

  const requiredEndpoints = target.requiredEndpoints ?? Object.keys(target.endpoints);
  try {
    await page.addInitScript(installContentObserver, { endpoints: target.endpoints, timeoutMs });
    let response;
    try {
      response = await page.goto(new URL(target.path, baseUrl).href,
        { waitUntil: "domcontentloaded", timeout: timeoutMs });
      if (!response?.ok()) failures.add("document_error");
      if (requiredEndpoints.length && response?.ok()) {
        await page.waitForFunction(
          (names) => names.every((name) => window.auditContent?.[name] != null),
          requiredEndpoints, { timeout: timeoutMs });
      }
    } catch {
      failures.add("operation_timeout_or_error");
    }
    const elapsed = await page.evaluate(() => performance.now()).catch(() => RESOURCE_WINDOW_MS);
    await delay(Math.max(0, RESOURCE_WINDOW_MS - elapsed));
    const timing = await page.evaluate(readBrowserTimings).catch(() => ({ marks: {}, api: [], document: null }));
    const endpoints = Object.fromEntries(Object.keys(target.endpoints).map((name) => {
      const ms = timing.marks[name] ?? null;
      return [name, { ms, ok: ms !== null }];
    }));
    if (requiredEndpoints.some((name) => !endpoints[name].ok)) failures.add("no_visible_content");
    if (!timing.document) failures.add("no_document_timing");
    return {
      ok: failures.size === 0,
      failures: [...failures],
      backgroundErrors,
      endpoints,
      document: timing.document,
      api: timing.api,
      apiResponses: apiTimings,
    };
  } finally {
    await page.close();
    if (!target.warmContext) await context.close();
  }
}

function summarizeVisits(target, samples) {
  return {
    path: target.path,
    endpoints: Object.fromEntries(Object.keys(target.endpoints).map((name) => [
      name, summarize(samples.map((row) => ({
        ok: row.ok && row.endpoints[name].ok,
        ms: row.endpoints[name].ms ?? -1,
      }))),
    ])),
    document: summarize(samples.map((row) => ({ ok: row.ok, ms: row.document?.totalMs ?? -1 }))),
  };
}

async function pickDetailPath(baseUrl, timeoutMs, override) {
  if (override) return override;
  // 不假设服务端支持特定排序参数：取前 100 档，本地挑单集数最大的一档。
  const response = await fetch(new URL("/api/v1/podcasts?page=1&page_size=100&view=summary", baseUrl),
    { signal: AbortSignal.timeout(timeoutMs) });
  const payload = await response.json();
  const rows = payload?.data?.podcasts ?? payload?.data ?? [];
  const list = Array.isArray(rows) ? rows : [];
  const largest = list.reduce((best, row) =>
    (row.episode_count ?? 0) > (best?.episode_count ?? 0) ? row : best, null);
  if (!largest?.id) throw new Error("no podcast available for detail probe");
  return `/podcasts/${largest.id}`;
}

async function main() {
  const { values } = parseArgs({
    options: {
      "base-url": { type: "string", default: "http://127.0.0.1:13190" },
      "label": { type: "string", required: true },
      "runs": { type: "string", default: "20" },
      "timeout-ms": { type: "string", default: "12000" },
      "podcast-path": { type: "string" },
      "targets": { type: "string" },
      "out": { type: "string", required: true },
    },
  });
  const baseUrl = values["base-url"];
  const runs = Number(values.runs);
  const timeoutMs = Number(values["timeout-ms"]);
  if (!Number.isSafeInteger(runs) || runs < 1) throw new Error("--runs must be a positive integer");

  const require = createRequire(import.meta.url);
  const { chromium } = require("playwright-core");
  const executablePath = process.env.PERSONA_CHROMIUM || undefined;
  const browser = await chromium.launch(executablePath ? { executablePath } : {});
  const startedAt = new Date().toISOString();

  const podcastPath = await pickDetailPath(baseUrl, timeoutMs, values["podcast-path"]);

  const allTargets = [
    { name: "home", path: "/", endpoints: {
      reportBody: ".workflow-report-body p, .workflow-report-body li",
      recentTitle: ".discovery-candidate-card a",
    }, requiredEndpoints: ["reportBody"],
      apis: /^\/api\/v1\/discovery\/(reports|candidates)/ },
    { name: "inbox", path: "/inbox", endpoints: {
      // Inbox 队列条目标题是 CSS module（哈希前缀不稳定），按语义后缀匹配。
      inboxItem: "[class*='episodeTitle']",
    }, requiredEndpoints: ["inboxItem"],
      apis: /^\/api\/v1\/consumption\// },
    { name: "podcasts", path: "/podcasts", endpoints: {
      podcastTitle: "h3.line-clamp-1",
    }, requiredEndpoints: ["podcastTitle"],
      apis: /^\/api\/v1\/podcasts$/ },
    { name: "podcast-detail", path: podcastPath, endpoints: {
      detailEpisode: "a.podcast-episode-title",
    }, requiredEndpoints: ["detailEpisode"],
      apis: /^\/api\/v1\/podcasts\/\d+/ },
  ];
  const wanted = values.targets ? new Set(values.targets.split(",").map((s) => s.trim())) : null;
  const targets = allTargets.filter((target) => !wanted || wanted.has(target.name));

  const routes = [];
  try {
    for (const target of targets) {
      const cold = [];
      let warmContext = null;
      const warm = [];
      for (let run = 0; run < runs; run += 1) {
        cold.push(await visit(browser, baseUrl, target, timeoutMs));
      }
      warmContext = await browser.newContext({ viewport: VIEWPORT });
      for (let run = 0; run < runs; run += 1) {
        warm.push(await visit(browser, baseUrl, { ...target, warmContext }, timeoutMs));
      }
      await warmContext.close();
      routes.push({ cold: summarizeVisits(target, cold), warm: summarizeVisits(target, warm),
        samples: { cold, warm } });
      console.error(`browse-baseline: ${target.name} done (${runs} cold, ${runs} warm)`);
    }
  } finally {
    await browser.close();
  }

  const report = {
    label: values.label,
    startedAt,
    finishedAt: new Date().toISOString(),
    baseUrl,
    runs,
    timeoutMs,
    viewport: VIEWPORT,
    browser: executablePath ?? "playwright-resolved",
    routes: routes.map(({ cold, warm, samples }) => ({ cold, warm })),
    raw: routes.map(({ samples }) => samples),
  };
  mkdirSync(dirname(values.out), { recursive: true });
  writeFileSync(values.out, JSON.stringify(report, null, 2));
  console.error(`browse-baseline: wrote ${values.out}`);
}

main().catch((error) => {
  console.error(`browse-baseline stopped: ${error.message ?? error}`);
  process.exitCode = 1;
});
