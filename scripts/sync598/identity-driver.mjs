#!/usr/bin/env node
// sync598 T2 身份复用驱动器：从真实同步入口验证
// 「无期数 + guid 与音频地址同时变化」时复用原单集。
//
// 步骤：
//   1. 导入场景播客（仅元数据）
//   2. 第一轮同步：全量入库，记录每集 ID
//   3. 给其中一集写笔记（个人状态锚点）
//   4. 推进受控源：reguid（标识变更）+ 换音频地址
//   5. 第二轮同步
//   6. 核对：唯一性（行数不变）、ID 全部复用、音频地址已更新、笔记仍在原 ID
//
// 输出 JSON 报告（--out），BEFORE（未修复）与 AFTER（修复后）各跑一次。

import { readFileSync, writeFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { performance } from "node:perf_hooks";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  options: {
    "back-url": { type: "string", default: "http://127.0.0.1:18190" },
    rss: { type: "string", default: "http://127.0.0.1:18730" },
    scenario: { type: "string", required: true },
    "work-dir": { type: "string", required: true },
    out: { type: "string", required: true },
    label: { type: "string", required: true },
  },
});

mkdirSync(values["work-dir"], { recursive: true });
const scenario = JSON.parse(readFileSync(values.scenario, "utf8"));
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(path, options = {}, timeoutMs = 590_000) {
  const started = performance.now();
  const response = await fetch(new URL(path, values["back-url"]), {
    ...options, signal: AbortSignal.timeout(timeoutMs),
  });
  const text = await response.text();
  let payload;
  try { payload = JSON.parse(text); } catch { payload = { raw: text.slice(0, 300) }; }
  return { status: response.status, ms: Math.round(performance.now() - started), payload };
}

async function importAll() {
  const esc = (t) => t.replaceAll("&", "&amp;").replaceAll('"', "&quot;");
  const outlines = scenario.podcasts.map((p) =>
    `  <outline text="${esc(p.title)}"><outline type="rss" text="${esc(p.title)}" xmlUrl="${values.rss}/feed/${p.slug}.xml"/></outline>`);
  const opml = `<?xml version="1.0"?><opml version="2.0"><head><title>sync598 identity</title></head><body>\n${outlines.join("\n")}\n</body></opml>`;
  const opmlPath = join(values["work-dir"], "identity.opml");
  writeFileSync(opmlPath, opml);
  const form = new FormData();
  form.append("opml_file", new Blob([readFileSync(opmlPath)], { type: "text/xml" }), "identity.opml");
  for (let attempt = 1; attempt <= 3; attempt += 1) {
    const result = await api("/api/v1/sync/import-sse", {
      method: "POST", headers: { "X-MagicPodcast-Confirmation": "IMPORT OPML" }, body: form,
    }, 300_000);
    if (result.status !== 429) return { status: result.status, ms: result.ms };
    await sleep(40_000);
  }
  return { status: 429 };
}

async function syncRound(label) {
  for (let attempt = 1; attempt <= 3; attempt += 1) {
    const result = await api("/api/v1/sync/subscriptions", {
      method: "POST", headers: { "X-MagicPodcast-Confirmation": "SYNC SUBSCRIPTIONS" },
    });
    if (result.status !== 429) {
      return { label, status: result.status, ms: result.ms, payload: result.payload };
    }
    await sleep(40_000);
  }
  return { label, status: 429 };
}

async function rssAdmin(path, body) {
  const response = await fetch(new URL(path, values.rss), {
    method: "POST", body: JSON.stringify(body), signal: AbortSignal.timeout(10_000),
  });
  return response.json();
}

async function podcastEpisodes(podcastTitle) {
  const list = await api(`/api/v1/podcasts?page=1&page_size=50&view=summary`, {}, 60_000);
  const rows = list.payload?.data?.podcasts ?? list.payload?.data ?? [];
  const podcast = (Array.isArray(rows) ? rows : []).find((row) => row.title === podcastTitle);
  if (!podcast) return null;
  const episodes = await api(`/api/v1/podcasts/${podcast.id}/episodes?page=1&page_size=100&view=summary`, {}, 60_000);
  const data = episodes.payload?.data ?? [];
  const items = Array.isArray(data) ? data : (data.items ?? []);
  return { podcastId: podcast.id, total: episodes.payload?.pagination?.total ?? items.length,
    episodes: items.map((row) => ({ id: row.id, guid: row.guid, title: row.title,
      mediumUrl: row.medium_url, published: row.published_date, notes: row.notes ?? null })) };
}

async function setNote(episodeId, note) {
  // 业务入口写笔记（真实交互路径：PUT /api/v1/episodes/:id/notes）。
  const result = await api(`/api/v1/episodes/${episodeId}/notes`, {
    method: "PUT", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ notes: note }),
  }, 30_000);
  return { status: result.status };
}

async function main() {
  const record = { label: values.label, startedAt: new Date().toISOString() };
  const first = scenario.podcasts[0];

  record.import = await importAll();
  await sleep(36_000);

  record.round1 = await syncRound("initial");
  const before = await podcastEpisodes(first.title);
  record.before = before;
  if (!before || before.episodes.length === 0) throw new Error("first round produced no episodes");

  // 笔记锚点：钉在第一集上。
  const anchor = before.episodes[0];
  record.noteWrite = await setNote(anchor.id, "T2 身份复用验证笔记");
  await sleep(36_000);

  // 喜马拉雅式变化：guid 与音频地址同时更换（标题/链接/日期/时长不变）。
  for (const spec of scenario.podcasts) {
    record.advance = await rssAdmin("/admin/advance",
      { slug: spec.slug, add: 0, update: 0, mutateAudio: true, reguid: true });
  }
  record.round2 = await syncRound("after-identity-change");
  const after = await podcastEpisodes(first.title);
  record.after = after;

  // 核对：以库内只读查询为准（接口列表有 5 分钟进程内缓存，立即读会拿旧值）。
  const dbPath = process.env.SYNC598_DB;
  if (!dbPath) throw new Error("SYNC598_DB env var is required");
  const { execFileSync } = await import("node:child_process");
  const dbQuery = (sql) => execFileSync("sqlite3", [`file:${dbPath}?mode=ro`, sql],
    { encoding: "utf8", timeout: 30_000 }).trim();
  const rows = dbQuery(
    `SELECT e.id || '␟' || e.guid || '␟' || e.medium_url || '␟' || e.notes FROM episodes e JOIN podcasts p ON p.id = e.podcast_id
     WHERE p.title = '${first.title.replaceAll("'", "''")}' ORDER BY e.id;`).split("\n").filter(Boolean)
    .map((line) => { const [id, guid, mediumUrl, notes] = line.split("␟"); return {
      id: Number(id), guid, mediumUrl, notes: notes ?? "" }; });
  const beforeIds = new Set(before.episodes.map((row) => row.id));
  const afterDbIds = new Set(rows.map((row) => row.id));
  record.verdict = {
    uniqueCountBefore: before.total,
    uniqueCountAfter: rows.length,
    apiCountAfterCacheAware: after.total,
    allIdsReused: before.episodes.every((row) => afterDbIds.has(row.id))
      && rows.length === before.episodes.length,
    audioUpdated: rows.some((row) => row.mediumUrl?.includes("audio-b")),
    guidsAdvanced: rows.every((row) => row.guid?.includes("-r1-")),
    noteAnchorStillOnSameId: false,
  };
  const anchorRow = rows.find((row) => row.id === anchor.id);
  if (anchorRow) {
    record.verdict.noteAnchorStillOnSameId = anchorRow.notes === "T2 身份复用验证笔记";
    record.verdict.anchorDetail = { id: anchorRow.id, notes: anchorRow.notes, mediumUrl: anchorRow.mediumUrl };
  }
  record.dbRows = rows.slice(0, 5);
  writeFileSync(values.out, JSON.stringify(record, null, 2));
  console.error(`identity-driver[${values.label}]: count ${record.verdict.uniqueCountBefore} -> ${record.verdict.uniqueCountAfter}, reuse=${record.verdict.allIdsReused}, noteKept=${record.verdict.noteAnchorStillOnSameId}`);
}

main().catch((error) => {
  console.error(`identity-driver stopped: ${error.message ?? error}`);
  process.exitCode = 1;
});
