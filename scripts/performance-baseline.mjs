#!/usr/bin/env node

import { createRequire } from "node:module";
import { performance } from "node:perf_hooks";
import { setTimeout as delay } from "node:timers/promises";
import { parseArgs } from "node:util";
import { discoverTargets, estimateAssetBytes, extractStaticAssets } from "./performance-audit.mjs";

const VIEWPORT = { width: 1440, height: 900 };
const SEARCH_TERM = "AI";
const SEARCH_PATH = "/api/v1/search";
const SEARCH_QUERY = `${SEARCH_PATH}?q=${SEARCH_TERM}&type=all&page=1&page_size=20&episode_page=1&episode_page_size=20&include_totals=false`;
const RECENT = "/api/v1/discovery/candidates?limit=5&view=summary";
const OVERLAP_MS = 120;
const RESOURCE_WINDOW_MS = 1500;

const targets = [
  {
    path: "/",
    endpoints: {
      reportBody: ".workflow-report-body p, .workflow-report-body li",
      recentTitle: ".discovery-candidate-card a",
    },
    // The daily report can place the first recent item below the initial viewport.
    requiredEndpoints: ["reportBody"],
    apis: /^\/api\/v1\/discovery\/(reports|candidates)(\/|$)/,
  },
  {
    path: "/podcasts",
    endpoints: { podcastTitle: "h3.line-clamp-1" },
    apis: /^\/api\/v1\/podcasts$/,
  },
  {
    path: "/collections",
    endpoints: { collectionTitle: ".collection-card-title > span" },
    apis: /^\/api\/v1\/collections$/,
  },
  {
    path: "/inbox/history",
    endpoints: { completedEpisodeTitle: 'h3 a[href^="/episodes/"]' },
    apis: /^\/api\/v1\/consumption\/completions$/,
  },
  {
    path: "/search",
    endpoints: { searchResultTitle: ".search-result-title" },
    apis: /^\/api\/v1\/search$/,
    input: 'input[aria-label="搜索节目和单集"]',
  },
];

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

async function probe(baseUrl, path, timeoutMs, acceptResult = (payload) => payload.success === true) {
  const started = performance.now();
  try {
    const response = await fetch(new URL(path, baseUrl), { signal: AbortSignal.timeout(timeoutMs) });
    const payload = await response.json();
    return { ok: response.ok && acceptResult(payload), status: response.status, ms: round(performance.now() - started) };
  } catch {
    return { ok: false, status: 0, ms: round(performance.now() - started) };
  }
}

async function measureLoads(baseUrl, runs, timeoutMs) {
  const samples = [];
  const recent = () => probe(baseUrl, RECENT, timeoutMs, (payload) =>
    payload.success === true && Array.isArray(payload.data) && payload.data.length === 5);
  for (let run = 0; run < runs; run += 1) {
    const idle = await recent();
    let finished = false;
    const started = performance.now();
    const search = probe(baseUrl, SEARCH_QUERY, timeoutMs).finally(() => { finished = true; });
    await delay(OVERLAP_MS);
    const overlap = !finished;
    const offsetMs = round(performance.now() - started);
    const [duringSearch, slowSearch] = await Promise.all([recent(), search]);
    samples.push({ idle, duringSearch, slowSearch, overlap, offsetMs });
  }
  return {
    recentPath: "/api/v1/discovery/candidates",
    searchPath: SEARCH_PATH,
    idle: summarize(samples.map((row) => row.idle)),
    duringSearch: summarize(samples.map(({ overlap, duringSearch, slowSearch }) => ({
      ...duringSearch,
      ok: overlap && duringSearch.ok && slowSearch.ok,
    }))),
    samples,
  };
}

// Runs in Chromium. Use the bounds of a text node, since a full-width card or
// paragraph can intersect the viewport while all of its actual text is outside.
function installContentObserver({ endpoints, input, timeoutMs }) {
  performance.setResourceTimingBufferSize(2000);
  const marks = Object.fromEntries(Object.keys(endpoints).map((key) => [key, null]));
  window.auditContent = marks;
  let start = input ? null : 0;
  if (input) {
    document.addEventListener("input", (event) => {
      if (start === null && event.target.matches(input)) start = performance.now();
    }, true);
  }
  function sample(now) {
    if (start !== null) {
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
              marks[name] = Math.round((now - start) * 10) / 10;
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
  requestAnimationFrame(sample);
}

function readBrowserTimings() {
  const record = (entry) => ({
    url: entry.name,
    status: entry.responseStatus,
    ttfbMs: entry.responseStart,
    totalMs: entry.responseEnd,
    encodedBodySize: entry.encodedBodySize,
    transferSize: entry.transferSize,
    initiatorType: entry.initiatorType,
    deliveryType: entry.deliveryType,
  });
  const document = performance.getEntriesByType("navigation")[0];
  return {
    marks: window.auditContent ?? {},
    document: document ? record(document) : null,
    resources: performance.getEntriesByType("resource").map(record),
  };
}

function resourceTotals(resources) {
  return {
    count: resources.length,
    encodedBodyBytes: resources.reduce((sum, row) => sum + row.encodedBodySize, 0),
    transferBytes: resources.reduce((sum, row) => sum + row.transferSize, 0),
    cacheHits: resources.filter((row) => row.deliveryType === "cache").length,
  };
}

function assetKey(url) {
  const parsed = new URL(url);
  return parsed.pathname + parsed.search;
}

async function visit(context, baseUrl, target, timeoutMs, cacheAudit) {
  const page = await context.newPage();
  const requiredEndpoints = target.requiredEndpoints ?? Object.keys(target.endpoints);
  const failures = new Set();
  const checks = [];
  let resourceFailures = 0;
  const baseOrigin = new URL(baseUrl).origin;
  const critical = (request) => {
    const url = new URL(request.url());
    return url.origin === baseOrigin &&
      (target.apis?.test(url.pathname) || ["document", "script", "stylesheet"].includes(request.resourceType()));
  };
  page.on("response", (response) => {
    if (response.status() >= 400) {
      resourceFailures += 1;
      if (critical(response.request())) failures.add("http_error");
    } else if (target.apis?.test(new URL(response.url()).pathname)) {
      checks.push(response.json().then(
        (body) => { if (body.success !== true) failures.add("api_error"); },
        () => { failures.add("api_error"); },
      ));
    }
  });
  page.on("requestfailed", (request) => {
    if (request.failure()?.errorText === "net::ERR_ABORTED") return;
    resourceFailures += 1;
    if (critical(request)) failures.add("network_error");
  });

  try {
    await page.addInitScript(installContentObserver, { endpoints: target.endpoints, input: target.input, timeoutMs });
    let response;
    try {
      response = await page.goto(new URL(target.path, baseUrl).href, { waitUntil: "domcontentloaded", timeout: timeoutMs });
      if (!response?.ok()) failures.add("document_error");
      if (target.input && response?.ok()) {
        await page.locator(target.input).fill(SEARCH_TERM, { timeout: timeoutMs });
      }
      if (requiredEndpoints.length && response?.ok()) {
        await page.waitForFunction((names) => names.every((name) => window.auditContent?.[name] != null),
          requiredEndpoints, { timeout: timeoutMs });
      }
    } catch {
      failures.add("operation_timeout_or_error");
    }

    const elapsed = await page.evaluate(() => performance.now()).catch(() => RESOURCE_WINDOW_MS);
    await delay(Math.max(0, RESOURCE_WINDOW_MS - elapsed));
    const timing = await page.evaluate(readBrowserTimings).catch(() => ({ marks: {}, resources: [], document: null }));
    const documentUrl = response?.url() ?? new URL(target.path, baseUrl).href;
    const html = await response?.text().catch(() => "");
    const declared = new Set(html ? extractStaticAssets(html, documentUrl) : []);
    const origin = new URL(documentUrl).origin;
    const sameOrigin = timing.resources.filter((row) => new URL(row.url).origin === origin);
    const staticResources = sameOrigin.filter((row) => declared.has(assetKey(row.url)));
    const runtime = sameOrigin.filter((row) => !declared.has(assetKey(row.url)));
    const observed = new Set(staticResources.map((row) => assetKey(row.url)));
    const endpoints = Object.fromEntries(Object.keys(target.endpoints).map((name) => {
      const ms = timing.marks[name] ?? null;
      return [name, { ms, ok: ms !== null }];
    }));
    if (requiredEndpoints.some((name) => !endpoints[name].ok)) failures.add("no_visible_content");
    if (!declared.size) failures.add("no_static_assets");
    if (!timing.document) failures.add("no_document_timing");
    await Promise.race([Promise.all(checks), delay(500)]);

    const sample = {
      ok: failures.size === 0,
      failures: [...failures],
      endpoints,
      document: {
        status: response?.status() ?? 0,
        ttfbMs: timing.document ? round(timing.document.ttfbMs) : null,
        totalMs: timing.document ? round(timing.document.totalMs) : null,
        ...resourceTotals(timing.document ? [timing.document] : []),
      },
      declaredStaticCount: declared.size,
      observedStaticCount: observed.size,
      static: resourceTotals(staticResources),
      runtime: resourceTotals(runtime),
      crossOrigin: resourceTotals(timing.resources.filter((row) => new URL(row.url).origin !== origin)),
      resourceFailures,
    };

    if (cacheAudit) {
      const http = await estimateAssetBytes(documentUrl, [...declared], { timeoutMs }, cacheAudit);
      const comparable = new Map(staticResources.filter((row) =>
        row.status >= 200 && row.status < 300 && row.transferSize > 0).map((row) => [assetKey(row.url), row.encodedBodySize]));
      const available = http.details.filter((row) => row.status >= 200 && row.status < 300 && comparable.has(row.path));
      sample.comparison = {
        httpCount: declared.size,
        httpEncodedBytes: http.totalBytes,
        httpFailures: http.details.filter((row) => row.status < 200 || row.status >= 300).length,
        browserCount: observed.size,
        comparableCount: available.length,
        notRequestedCount: declared.size - observed.size,
        comparableHttpBytes: available.reduce((sum, row) => sum + row.bytes, 0),
        comparableBrowserBytes: available.reduce((sum, row) => sum + comparable.get(row.path), 0),
        differentSizeCount: available.filter((row) => row.bytes !== comparable.get(row.path)).length,
      };
    }
    return sample;
  } finally {
    await page.close();
  }
}

function summarizeVisits(target, samples) {
  return {
    path: target.pathTemplate ?? target.path,
    requiredEndpoints: target.requiredEndpoints ?? Object.keys(target.endpoints),
    total: samples.length,
    failures: samples.filter((row) => !row.ok).length,
    document: summarize(samples.map((row) => ({ ok: row.ok, ms: row.document.totalMs }))),
    endpoints: Object.fromEntries(Object.keys(target.endpoints).map((name) => [
      name, summarize(samples.map((row) => ({ ...row.endpoints[name], ok: row.ok && row.endpoints[name].ok }))),
    ])),
    samples,
  };
}

async function readData(baseUrl, path, timeoutMs) {
  const response = await fetch(new URL(path, baseUrl), { signal: AbortSignal.timeout(timeoutMs) });
  if (!response.ok) throw new Error("Business probe HTTP failure");
  const payload = await response.json();
  if (payload.success !== true) throw new Error("Business probe returned a failure");
  return payload.data;
}

async function readBusinessEvidence(baseUrl, timeoutMs, referenceCollection, previous) {
  const collectionsPath = "/api/v1/collections";
  const collections = await readData(baseUrl, collectionsPath, timeoutMs);
  const collectionId = referenceCollection ?? collections.reduce((largest, item) =>
    item.item_count > (largest?.item_count ?? 0) ? item : largest, null)?.id;
  if (!Number.isSafeInteger(collectionId) || collectionId < 1) throw new Error("No populated collection found");

  const probes = [
    [collectionsPath, collectionsPath, (data) => [data]],
    [`${collectionsPath}/${collectionId}`, `${collectionsPath}/:id`, (data) => [data.items]],
    [RECENT, "/api/v1/discovery/candidates", (data) => [data]],
    ["/api/v1/discovery/reports?view=initial", "/api/v1/discovery/reports",
      (data) => [data.today?.length ? data.today : data.latest]],
    ["/api/v1/podcasts?view=summary&page=1&page_size=15", "/api/v1/podcasts", (data) => [data]],
    ["/api/v1/consumption/completions", "/api/v1/consumption/completions", (data) => [data.items]],
    [SEARCH_QUERY, SEARCH_PATH, (data) => [data.podcasts, data.episodes]],
  ];
  const signatures = new Map();
  const report = [];
  for (const [url, path, select] of probes) {
    const started = performance.now();
    const data = url === collectionsPath ? collections : await readData(baseUrl, url, timeoutMs);
    const elapsed = url === collectionsPath ? null : round(performance.now() - started);
    const groups = select(data);
    if (!groups.every(Array.isArray) || !groups.some((group) => group.length)) {
      throw new Error("No expected content in business probe");
    }
    // Keep comparison identities in memory. The report publishes only timing,
    // counts and the equality result.
    const ids = groups.map((group) => group.map((row) => row.id ?? row.episode_id ?? row.ID));
    if (ids.some((group) => group.some((id) => id == null))) throw new Error("Missing business item identity");
    signatures.set(path, JSON.stringify(ids));
    report.push({ path, counts: groups.map((group) => group.length), ms: elapsed,
      ...(previous && { sameItems: previous.get(path) === signatures.get(path) }) });
  }
  return { collectionId, signatures, report };
}

async function releaseIdentity(baseUrl, timeoutMs) {
  const response = await fetch(new URL("/ready", baseUrl), { signal: AbortSignal.timeout(timeoutMs) });
  if (!response.ok) throw new Error("Readiness probe failed");
  const body = await response.json();
  return { release: body.release_id ?? null, build: body.frontend_build_id ?? null, profile: body.data_profile ?? null };
}

async function main() {
  const { values } = parseArgs({ options: {
    "base-url": { type: "string", default: "http://localhost:3000" },
    "runs": { type: "string", default: "20" },
    "timeout-ms": { type: "string", default: "12000" },
    "help": { type: "boolean" },
  } });
  if (values.help) {
    console.log("Usage: node scripts/performance-baseline.mjs [--base-url URL] [--runs 20] [--timeout-ms 12000]");
    return;
  }
  const baseUrl = values["base-url"];
  const runs = Number(values.runs);
  const timeoutMs = Number(values["timeout-ms"]);
  if (![runs, timeoutMs].every((value) => Number.isSafeInteger(value) && value > 0)) {
    throw new Error("--runs and --timeout-ms must be positive integers");
  }
  const { chromium } = createRequire(import.meta.url)("playwright");
  const identity = await releaseIdentity(baseUrl, timeoutMs);
  const businessStart = await readBusinessEvidence(baseUrl, timeoutMs);
  const browser = await chromium.launch();
  const startedAt = new Date().toISOString();
  const comparisons = [];
  const routes = [];
  try {
    const { pages } = await discoverTargets({ apiUrl: baseUrl, timeoutMs });
    const cacheAudit = new Map();
    for (const target of pages) {
      const context = await browser.newContext({ viewport: VIEWPORT });
      try {
        comparisons.push({ path: target.pathTemplate ?? target.path,
          ...await visit(context, baseUrl, { ...target, endpoints: {} }, timeoutMs, cacheAudit) });
      } finally {
        await context.close();
      }
    }
    const detail = {
      path: `/collections/${businessStart.collectionId}`,
      pathTemplate: "/collections/:id",
      endpoints: { collectionEpisodeTitle: ".collection-item-title button span" },
      apis: /^\/api\/v1\/collections\/\d+$/,
    };
    for (const target of [...targets, detail]) {
      const cold = [];
      const warm = [];
      for (let run = 0; run < runs; run += 1) {
        const context = await browser.newContext({ viewport: VIEWPORT });
        try {
          cold.push(await visit(context, baseUrl, target, timeoutMs));
          warm.push(await visit(context, baseUrl, target, timeoutMs));
        } finally {
          await context.close();
        }
      }
      routes.push({ cold: summarizeVisits(target, cold), warm: summarizeVisits(target, warm) });
      console.error(`Sampled ${target.pathTemplate ?? target.path}: ${runs} cold, ${runs} warm`);
    }
    const load = await measureLoads(baseUrl, runs, timeoutMs);
    const businessEnd = await readBusinessEvidence(baseUrl, timeoutMs, businessStart.collectionId, businessStart.signatures);
    const sameBusinessItems = businessEnd.report.every((row) => row.sameItems);
    const endingIdentity = await releaseIdentity(baseUrl, timeoutMs);
    const sameRelease = JSON.stringify(identity) === JSON.stringify(endingIdentity);
    const report = {
      startedAt, finishedAt: new Date().toISOString(), identity, endingIdentity, sameRelease,
      browser: browser.version(), viewport: VIEWPORT, runs, timeoutMs, resourceWindowMs: RESOURCE_WINDOW_MS,
      comparisons, routes, load,
      business: { before: businessStart.report, after: businessEnd.report, sameBusinessItems },
    };
    console.log(JSON.stringify(report, null, 2));
    if (!sameRelease || !sameBusinessItems || comparisons.length !== 7 ||
        comparisons.some((row) => !row.ok || !row.comparison.comparableCount || row.comparison.httpFailures) ||
        routes.some(({ cold, warm }) => cold.failures || warm.failures) ||
        load.idle.failures || load.duringSearch.failures) process.exitCode = 1;
  } finally {
    await browser.close();
  }
}

main().catch((error) => {
  console.error(`Baseline stopped: ${error.code ?? error.name}`);
  console.error(error.stack);
  process.exitCode = 1;
});
