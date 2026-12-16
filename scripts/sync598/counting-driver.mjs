#!/usr/bin/env node
// sync598 计数对账驱动器（#599 AC2）。
// 对照 #598 的「实际新增 8,541、汇总 7,941、差额 600」：场景里 4 档冲突样刊
// 合计 600 集（226/48/52/274），常规样刊合计 7,941 集。
//
// 步骤：
//   1. 导入全部 116 档（仅元数据）
//   2. 首轮同步 —— 期望新增 8,541
//   3. 推进 4 档冲突样刊（换音频地址 + 修订）—— 模拟「伴随条目冲突」
//   4. 第二轮同步 —— 期望 0 新增、更新计入
//   5. 第三轮同步（重试轮）—— 期望不虚增
//   6. 核对：接口报告计数 vs 库内唯一单集数，逐档列出；游标与个人状态抽查。
//
// 输出 JSON 报告（--out）。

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
    "skip-import": { type: "boolean" },
    "skip-rounds": { type: "boolean" },
  },
});

const backUrl = values["back-url"];
const rssUrl = values.rss;
mkdirSync(values["work-dir"], { recursive: true });
const scenario = JSON.parse(readFileSync(values.scenario, "utf8"));
const CONFLICT_SLUGS = ["conflict-226", "conflict-048", "conflict-052", "conflict-274"];
const CONFLICT_TITLES = ["对账冲突样刊 226", "对账冲突样刊 048", "对账冲突样刊 052", "对账冲突样刊 274"];

async function api(path, options = {}, timeoutMs = 590_000) {
  const started = performance.now();
  const response = await fetch(new URL(path, backUrl), {
    ...options, signal: AbortSignal.timeout(timeoutMs),
  });
  const text = await response.text();
  let payload;
  try { payload = JSON.parse(text); } catch { payload = { raw: text.slice(0, 300) }; }
  return { status: response.status, ms: Math.round(performance.now() - started), payload };
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
// sync 路由组限流：2 次/分钟。每轮之间等足窗口。
const paceSyncGroup = () => sleep(36_000);

async function importAll() {
  const esc = (text) => text.replaceAll("&", "&amp;").replaceAll('"', "&quot;");
  const outlines = scenario.podcasts.map((spec, index) =>
    `  <outline text="${esc(spec.title)}"><outline type="rss" text="${esc(spec.title)}" xmlUrl="${rssUrl}/feed/${spec.slug}.xml" sync598-index="${index}"/></outline>`);
  const opml = `<?xml version="1.0" encoding="UTF-8"?><opml version="2.0"><head><title>sync598 counting</title></head><body>\n${outlines.join("\n")}\n</body></opml>\n`;
  const opmlPath = join(values["work-dir"], "counting.opml");
  writeFileSync(opmlPath, opml);
  const form = new FormData();
  form.append("opml_file", new Blob([readFileSync(opmlPath)], { type: "text/xml" }), "counting.opml");
  const result = await api("/api/v1/sync/import-sse", {
    method: "POST", headers: { "X-MagicPodcast-Confirmation": "IMPORT OPML" }, body: form,
  }, 590_000);
  return { status: result.status, ms: result.ms };
}

async function syncRound(label) {
  const result = await api("/api/v1/sync/subscriptions", {
    method: "POST", headers: { "X-MagicPodcast-Confirmation": "SYNC SUBSCRIPTIONS" },
  });
  const payload = result.payload ?? {};
  return {
    label, status: result.status, ms: result.ms,
    reported: {
      totalPodcasts: payload.total_podcasts ?? null,
      successCount: payload.success_count ?? null,
      failedCount: payload.failed_count ?? null,
      newEpisodes: payload.new_episodes ?? null,
      errors: payload.errors ?? null,
      message: payload.message ?? null,
    },
  };
}

async function advanceConflictFeeds() {
  const advances = [];
  for (const slug of CONFLICT_SLUGS) {
    const response = await fetch(new URL("/admin/advance", rssUrl), {
      method: "POST",
      body: JSON.stringify({ slug, add: 0, update: 0, mutateAudio: true }),
      signal: AbortSignal.timeout(10_000),
    });
    advances.push(await response.json());
  }
  return advances;
}

async function podcastRows() {
  const rows = [];
  let page = 1;
  for (;;) {
    const result = await api(`/api/v1/podcasts?page=${page}&page_size=100&view=summary`, {}, 60_000);
    const data = result.payload?.data;
    const list = data?.podcasts ?? data?.items ?? data ?? [];
    if (!Array.isArray(list) || list.length === 0) break;
    rows.push(...list);
    if (list.length < 100) break;
    page += 1;
  }
  return rows.map((row) => ({
    id: row.id, title: row.title, claimed: row.episode_count ?? null,
    cursor: row.last_episode_sync_at ?? null,
  }));
}

async function episodeTruth(dbPath) {
  // 库内事实用只读 sqlite3 查询（WAL 允许并发读）；每条查询单行输出。
  const { execFileSync } = await import("node:child_process");
  const query = (sql) => Number(execFileSync("sqlite3", [`file:${dbPath}?mode=ro`, sql],
    { encoding: "utf8", timeout: 120_000 }).trim().split("\n")[0]);
  const perPodcastRaw = execFileSync("sqlite3", [`file:${dbPath}?mode=ro`,
    "SELECT group_concat(podcast_id || ':' || c, ',') FROM (SELECT podcast_id, count(*) AS c FROM episodes GROUP BY podcast_id);"],
    { encoding: "utf8", timeout: 120_000 }).trim();
  return {
    uniqueEpisodes: query("SELECT count(*) FROM episodes;"),
    perPodcast: perPodcastRaw.split(",").filter(Boolean).map((pair) => {
      const [id, count] = pair.split(":");
      return { podcastId: Number(id), episodes: Number(count) };
    }),
    episodesWithNotes: query("SELECT count(*) FROM episodes WHERE notes IS NOT NULL AND notes != '';"),
    completions: query("SELECT count(*) FROM episode_completions;"),
  };
}

async function main() {
  const dbPath = process.env.SYNC598_DB;
  if (!dbPath) throw new Error("SYNC598_DB env var is required (fixture db path)");
  const record = {
    startedAt: new Date().toISOString(),
    scenario: values.scenario,
    expectation: {
      totalUnique: 8541,
      normalPool: 7941,
      conflictPool: 600,
      conflictSizes: [226, 48, 52, 274],
      note: "对照 #598 调查数字（8,541 = 7,941 + 600），全部为合成数据",
    },
  };

  if (!values["skip-import"]) {
    record.import = await importAll();
    await paceSyncGroup();
  }

  if (!values["skip-rounds"]) {
    record.round1 = await syncRound("first-full");
    await paceSyncGroup();
    record.advance = await advanceConflictFeeds();
    record.round2 = await syncRound("after-conflicts");
    await paceSyncGroup();
    record.round3 = await syncRound("retry-no-inflate");
  }

  record.podcasts = await podcastRows();
  record.truth = await episodeTruth(dbPath);

  // 对账：接口口径（声称的 episode_count 元数据）与库内实际单集数逐档比对。
  const truthById = new Map(record.truth.perPodcast.map((row) => [row.podcastId, row.episodes]));
  const reconciliation = record.podcasts.map((podcast) => ({
    id: podcast.id,
    title: podcast.title,
    claimed: podcast.claimed,
    actual: truthById.get(podcast.id) ?? 0,
    delta: (truthById.get(podcast.id) ?? 0) - (podcast.claimed ?? 0),
    cursor: podcast.cursor,
  }));
  record.reconciliation = reconciliation;
  record.summary = {
    totalClaimed: record.podcasts.reduce((sum, row) => sum + (row.claimed ?? 0), 0),
    totalActual: record.truth.uniqueEpisodes,
    conflictActual: reconciliation
      .filter((row) => CONFLICT_TITLES.includes(row.title))
      .reduce((sum, row) => sum + row.actual, 0),
    conflictRows: reconciliation.filter((row) => CONFLICT_TITLES.includes(row.title)),
    rounds: {
      round1New: record.round1?.reported.newEpisodes ?? null,
      round2New: record.round2?.reported.newEpisodes ?? null,
      round3New: record.round3?.reported.newEpisodes ?? null,
    },
    personalState: {
      episodesWithNotes: record.truth.episodesWithNotes,
      completions: record.truth.completions,
    },
  };
  writeFileSync(values.out, JSON.stringify(record, null, 2));
  console.error(`counting-driver: done -> ${values.out}`);
  console.error(`counting-driver: actual=${record.summary.totalActual} claimed=${record.summary.totalClaimed}`);
}

main().catch((error) => {
  console.error(`counting-driver stopped: ${error.message ?? error}`);
  process.exitCode = 1;
});
