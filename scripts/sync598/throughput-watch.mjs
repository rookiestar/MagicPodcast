#!/usr/bin/env node
// sync598 吞吐与同期负载观察器：同步/导入期间周期采样。
//   - DB：episodes 行数（只读连接，WAL 允许并发读）
//   - RSS：请求日志增速（源抓取进度）
//   - API：业务读接口耗时（同期接口数据）
// 输出 JSONL，每行一个采样点。
//
// 用法：
//   node scripts/sync598/throughput-watch.mjs --db <fixture.sqlite> \
//     --api-url http://127.0.0.1:18190 --rss-log <rss-requests.jsonl> \
//     --interval-ms 2000 --duration-s 600 --out samples.jsonl

import { createRequire } from "node:module";
import { performance } from "node:perf_hooks";
import { statSync } from "node:fs";
import { parseArgs } from "node:util";

const require = createRequire(import.meta.url);
const { execFileSync } = require("node:child_process");

function countEpisodes(dbPath) {
  const out = execFileSync("sqlite3", [`file:${dbPath}?mode=ro`,
    "SELECT (SELECT count(*) FROM episodes), (SELECT count(*) FROM podcasts), (SELECT count(*) FROM podcast_history_sync_tasks);"],
    { encoding: "utf8", timeout: 5000 });
  const [episodes, podcasts, historyTasks] = out.trim().split("|").map((v) => Number(v));
  return { episodes, podcasts, historyTasks };
}

function countLines(path) {
  try {
    const stat = statSync(path);
    return { size: stat.size, mtime: stat.mtimeMs };
  } catch {
    return { size: 0, mtime: 0 };
  }
}

async function probeApi(apiUrl, path, timeoutMs) {
  const started = performance.now();
  try {
    const response = await fetch(new URL(path, apiUrl), { signal: AbortSignal.timeout(timeoutMs) });
    const payload = await response.json().catch(() => null);
    return {
      ok: response.ok && payload?.success === true,
      status: response.status,
      ms: Math.round(performance.now() - started),
    };
  } catch {
    return { ok: false, status: 0, ms: Math.round(performance.now() - started) };
  }
}

const { values } = parseArgs({
  options: {
    db: { type: "string", required: true },
    "api-url": { type: "string", default: "http://127.0.0.1:18190" },
    "rss-log": { type: "string" },
    "interval-ms": { type: "string", default: "2000" },
    "duration-s": { type: "string", default: "600" },
    "probe-path": { type: "string", default: "/api/v1/discovery/candidates?limit=5&view=summary" },
    out: { type: "string", required: true },
  },
});

const intervalMs = Number(values["interval-ms"]);
const durationMs = Number(values["duration-s"]) * 1000;
const startedAt = new Date().toISOString();
const { appendFileSync } = await import("node:fs");

const watchStart = performance.now();
const deadline = watchStart + durationMs;
let n = 0;
while (performance.now() < deadline) {
  const tickStarted = performance.now();
  let db = null;
  try { db = countEpisodes(values.db); } catch (error) { db = { error: String(error.message ?? error) }; }
  const rss = values["rss-log"] ? countLines(values["rss-log"]) : null;
  const api = await probeApi(values["api-url"], values["probe-path"], 8000);
  const sample = {
    n, t: new Date().toISOString(),
    elapsedMs: Math.round(tickStarted - watchStart),
    db, rss, api,
  };
  appendFileSync(values.out, `${JSON.stringify(sample)}\n`);
  n += 1;
  const remaining = intervalMs - (performance.now() - tickStarted);
  if (remaining > 0) await new Promise((resolve) => setTimeout(resolve, remaining));
}

console.error(`throughput-watch: ${n} samples over ${Math.round(durationMs / 1000)}s -> ${values.out}`);
