#!/usr/bin/env node
// T4 对照表生成：旧版（results/load-old，9b4c3f5 基线）vs 新版（results/load，T4 分支）。
// 输出脱敏 Markdown 表格（冷开/回访 P95 + Δ、失败分母、同步轮、吞吐）。
//
// 用法：node compare-load.mjs --results <results-dir> --out <md>

import { readFileSync, writeFileSync, existsSync } from "node:fs";
import { join } from "node:path";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  options: { results: { type: "string", required: true }, out: { type: "string", required: true } },
});
const R = values.results;
const profiles = ["idle", "daily", "history", "after"];

function loadReport(dir, label) {
  const path = join(R, dir, `browse-${label}.json`);
  return existsSync(path) ? JSON.parse(readFileSync(path, "utf8")) : null;
}

function collect(report) {
  const map = {};
  for (const route of report?.routes ?? []) {
    for (const [ep, stats] of Object.entries(route.cold.endpoints)) {
      const key = `${route.cold.path} · ${ep}`;
      map[key] = map[key] ?? {};
      map[key].cold = { p95: stats.p95Ms, fail: stats.failures, total: stats.total };
    }
    for (const [ep, stats] of Object.entries(route.warm.endpoints)) {
      const key = `${route.warm.path} · ${ep}`;
      map[key] = map[key] ?? {};
      map[key].warm = { p95: stats.p95Ms, fail: stats.failures, total: stats.total };
    }
  }
  return map;
}

const lines = [];
const push = (t = "") => lines.push(t);

const oldBy = {}, newBy = {};
for (const label of profiles) {
  oldBy[label] = collect(loadReport("load-old", label));
  newBy[label] = collect(loadReport("load", label));
}

const keys = Object.keys(newBy.idle);
push("## 五可见终点 P95 对照（毫秒；冷开/回访各 20 次，失败/总数）");
push();
for (const mode of ["cold", "warm"]) {
  const modeName = mode === "cold" ? "冷开" : "回访";
  push(`### ${modeName}`);
  push();
  push("| 页面 · 终点 | 档 | 旧版 P95 | 新版 P95 | Δ(新-旧) | 旧版 失败 | 新版 失败 |");
  push("| --- | --- | ---: | ---: | ---: | --- | --- |");
  for (const key of keys) {
    for (const label of profiles) {
      const o = oldBy[label]?.[key]?.[mode];
      const n = newBy[label]?.[key]?.[mode];
      if (!o && !n) continue;
      const delta = o?.p95 != null && n?.p95 != null ? n.p95 - o.p95 : null;
      const mark = label !== "idle" && label !== "after" && delta != null && Math.abs(delta) > 200 ? " ⚠️" : "";
      push(`| ${key} | ${label} | ${o?.p95 ?? "—"} | ${n?.p95 ?? "—"} | ${delta == null ? "—" : (delta > 0 ? "+" : "") + delta}${mark} | ${o ? `${o.fail}/${o.total}` : "—"} | ${n ? `${n.fail}/${n.total}` : "—"} |`);
    }
  }
  push();
}

// 预算判定：负载档 P95 ≤ 同版空闲 P95 + 200ms
push("## 预算判定（负载 P95 ≤ 同版空闲 P95 + 200ms）");
push();
push("| 版本 | 页面 · 终点 | 日常 Δ | 历史 Δ | 结论 |");
push("| --- | --- | ---: | ---: | --- |");
for (const [version, by] of [["旧版", oldBy], ["新版", newBy]]) {
  for (const key of keys) {
    const cells = [];
    let ok = true;
    for (const label of ["daily", "history"]) {
      const idleEntry = by.idle?.[key];
      const curEntry = by[label]?.[key];
      let delta = null;
      if (idleEntry && curEntry && idleEntry.cold?.p95 != null && curEntry.cold?.p95 != null) {
        delta = curEntry.cold.p95 - idleEntry.cold.p95;
      }
      if (delta == null) { cells.push("—"); continue; }
      const pass = delta <= 200;
      ok = ok && pass;
      cells.push(`${delta > 0 ? "+" : ""}${Math.round(delta)}${pass ? "" : " ⚠️"}`);
    }
    push(`| ${version} | ${key} | ${cells.join(" | ")} | ${ok ? "✅" : "❌"} |`);
  }
}
push();

function modeOf(by, label, key) {
  // 冷开用于判定（#598 建议线按可见终点测量，两档都报）
  return by[label]?.[key]?.cold ? "cold" : "warm";
}

// 同步轮与吞吐
for (const [dir, version] of [["load-old", "旧版"], ["load", "新版"]]) {
  const syncDaily = existsSync(join(R, dir, "sync-daily.json")) ? JSON.parse(readFileSync(join(R, dir, "sync-daily.json"), "utf8")) : null;
  const syncHistory = existsSync(join(R, dir, "sync-history.json")) ? JSON.parse(readFileSync(join(R, dir, "sync-history.json"), "utf8")) : null;
  const advDaily = existsSync(join(R, dir, "advance-daily.json")) ? JSON.parse(readFileSync(join(R, dir, "advance-daily.json"), "utf8")) : null;
  const advHistory = existsSync(join(R, dir, "advance-history.json")) ? JSON.parse(readFileSync(join(R, dir, "advance-history.json"), "utf8")) : null;
  if (!syncDaily && !syncHistory) continue;
  push(`### ${version} 同步轮`);
  push();
  for (const [label, sync, adv] of [["daily", syncDaily, advDaily], ["history", syncHistory, advHistory]]) {
    if (!sync) continue;
    const payload = sync.payload ?? sync;
    const parts = [`new=${payload.new_episodes ?? "?"}`, `success=${payload.success_count ?? "?"}/${payload.total_podcasts ?? "?"}`,
      `updated=${payload.updated_episodes ?? 0}`, `business=${payload.business_status ?? "—"}`];
    if (adv) parts.push(`推进 +${adv.plannedAdds} 新 / ~${adv.plannedUpdates} 修订`);
    push(`- ${label}: ${parts.join("，")}`);
  }
  push();
  for (const label of ["daily", "history"]) {
    const path = join(R, dir, `throughput-${label}.jsonl`);
    if (!existsSync(path)) continue;
    const rows = readFileSync(path, "utf8").trim().split("\n").map((l) => JSON.parse(l));
    const db = rows.filter((r) => r.db?.episodes != null);
    if (db.length < 2) continue;
    const first = db[0], last = db.at(-1);
    const spanS = Math.max(1, Math.round((new Date(last.t) - new Date(first.t)) / 1000));
    let peak = 0;
    for (let i = 1; i < db.length; i++) {
      const dt = (new Date(db[i].t) - new Date(db[i - 1].t)) / 1000;
      if (dt >= 4) peak = Math.max(peak, (db[i].db.episodes - db[i - 1].db.episodes) / dt * 60);
    }
    const apiOk = rows.filter((r) => r.api?.ok);
    const apiMs = apiOk.map((r) => r.api.ms).sort((a, b) => a - b);
    const p95 = apiMs.length ? apiMs[Math.ceil(apiMs.length * 0.95) - 1] : null;
    push(`- ${label} 观察窗 ${spanS}s：+${last.db.episodes - first.db.episodes} 集，峰值 ${Math.round(peak)}/分钟，同期接口 P95 ${p95 ?? "—"}ms（失败 ${rows.length - apiOk.length}/${rows.length}）`);
  }
  push();
}

writeFileSync(values.out, `${lines.join("\n")}\n`);
console.error(`compare-load: wrote ${values.out}`);
