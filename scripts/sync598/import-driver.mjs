#!/usr/bin/env node
// sync598 导入/同步驱动器：复现 #598 记录的旧版现象（仅隔离环境）。
//
// 阶段（--phase）：
//   import    32+1 分批导入：前 32 档成功、第 33 档因源受限失败，
//             重试后补齐；验证导入后零单集（旧行为证据）。
//   interrupt 首批导入中断：导入启动后 N 秒杀掉后端进程，记录任务状态。
//             （后端重启由编排脚本负责，随后用 resume 阶段续跑。）
//   resume    中断后续跑：对任务执行 retry，验证已提交节目保留、未处理项补齐。
//   backfill  集中补录：POST /api/v1/sync/subscriptions，一次性写入全部历史；
//             记录耗时与计数（对照「点击同步后集中写入数千集」现象）。
//   daily     日常增量：推进受控源（小量新增+修订），再次同步；记录抓取与写入。
//   verify    汇总核对：库内唯一单集数、每档单集数、游标与 RSS 请求日志摘要。
//
// 所有写操作只发生在隔离栈（--back-url 指向隔离后端），并要求确认头。

import { readFileSync, writeFileSync, mkdirSync, existsSync } from "node:fs";
import { join } from "node:path";
import { performance } from "node:perf_hooks";
import { parseArgs } from "node:util";

const CONFIRM_IMPORT = "IMPORT OPML";
const CONFIRM_RETRY = "RETRY IMPORT";
const CONFIRM_SYNC = "SYNC SUBSCRIPTIONS";

const { values } = parseArgs({
  options: {
    "back-url": { type: "string", default: "http://127.0.0.1:18190" },
    rss: { type: "string", default: "http://127.0.0.1:18730" },
    scenario: { type: "string", required: true },
    "work-dir": { type: "string", required: true },
    phase: { type: "string", required: true },
    out: { type: "string", required: true },
    "task-id": { type: "string" },
    "interrupt-after-s": { type: "string", default: "8" },
    "backend-pidfile": { type: "string" },
    "slugs-file": { type: "string" },
    "advance": { type: "string" },
  },
});

const backUrl = values["back-url"];
const rssUrl = values.rss;
const workDir = values["work-dir"];
mkdirSync(workDir, { recursive: true });

const scenario = JSON.parse(readFileSync(values.scenario, "utf8"));
const slugs = scenario.podcasts.map((p) => p.slug);

async function api(path, options = {}, timeoutMs = 120_000) {
  const started = performance.now();
  const response = await fetch(new URL(path, backUrl), {
    ...options,
    signal: AbortSignal.timeout(timeoutMs),
  });
  const text = await response.text();
  let payload = null;
  try { payload = JSON.parse(text); } catch { payload = { raw: text.slice(0, 500) }; }
  return { status: response.status, ms: Math.round(performance.now() - started), payload };
}

function multipart(opmlPath) {
  const form = new FormData();
  const bytes = readFileSync(opmlPath);
  form.append("opml_file", new Blob([bytes], { type: "text/xml" }), "import.opml");
  return form;
}

async function preview(opmlPath) {
  const result = await api("/api/v1/sync/import/preview", {
    method: "POST", body: multipart(opmlPath),
  }, 180_000);
  return { status: result.status, ms: result.ms,
    summary: result.payload?.preview ? {
      total: result.payload.preview.total,
      new: result.payload.preview.new_count,
      existing: result.payload.preview.existing_count,
      invalid: result.payload.preview.invalid_count,
    } : result.payload };
}

async function importSse(opmlPath, label) {
  const started = performance.now();
  const response = await fetch(new URL("/api/v1/sync/import-sse", backUrl), {
    method: "POST",
    headers: { "X-MagicPodcast-Confirmation": CONFIRM_IMPORT },
    body: multipart(opmlPath),
    signal: AbortSignal.timeout(590_000),
  });
  const events = [];
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  const parseChunk = (chunk) => {
    buffer += chunk;
    let idx;
    while ((idx = buffer.indexOf("\n\n")) !== -1) {
      const block = buffer.slice(0, idx);
      buffer = buffer.slice(idx + 2);
      const dataLine = block.split("\n").find((line) => line.startsWith("data:"));
      if (dataLine) {
        try { events.push(JSON.parse(dataLine.slice(5).trim())); } catch { /* 忽略非 JSON 行 */ }
      }
    }
  };
  const consume = async () => {
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        parseChunk(decoder.decode(value, { stream: true }));
      }
    } catch { /* 流被中断（中断演练属预期） */ }
  };
  await consume();
  const summary = events.find((event) => event.type === "summary") ?? null;
  const taskId = events.find((event) => event.type === "task")?.task_id ?? null;
  const done = events.find((event) => event.type === "done" || event.type === "complete") ?? null;
  return {
    label,
    status: response.status,
    ms: Math.round(performance.now() - started),
    taskId,
    summary,
    lastEvents: events.slice(-6),
    eventCount: events.length,
    done,
  };
}

async function getTask(taskId) {
  const result = await api(`/api/v1/sync/import/tasks/${taskId}`, {}, 30_000);
  const payload = result.payload ?? {};
  const task = payload.task ?? payload.data?.task ?? payload.data ?? payload;
  return { status: result.status, task };
}

async function retryTask(taskId) {
  // sync 路由组限流 2 次/分钟：429 时按 retry_after 退避，最多重发 3 次。
  for (let attempt = 1; attempt <= 3; attempt += 1) {
    const result = await api(`/api/v1/sync/import/tasks/${taskId}/retry`, {
      method: "POST",
      headers: { "X-MagicPodcast-Confirmation": CONFIRM_RETRY },
    }, 60_000);
    const body = result.payload?.data ?? result.payload;
    const childId = body?.task_id ?? body?.id ?? body?.task?.id ?? null;
    if (result.status !== 429) return { status: result.status, body, childId, attempts: attempt };
    const waitMs = (body?.error?.details?.retry_after_seconds ?? 35) * 1000 + 1500;
    console.error(`retryTask: 429 rate limited, waiting ${waitMs}ms (attempt ${attempt})`);
    await new Promise((resolve) => setTimeout(resolve, waitMs));
  }
  return { status: 429, body: null, childId: null, attempts: 3 };
}

async function waitForTask(taskId, { timeoutMs = 590_000 } = {}) {
  const started = performance.now();
  for (;;) {
    const { task } = await getTask(taskId);
    const status = task?.status;
    if (["completed", "failed", "interrupted"].includes(status)) {
      return { ms: Math.round(performance.now() - started), task };
    }
    if (performance.now() - started > timeoutMs) return { ms: Math.round(performance.now() - started), task, timeout: true };
    await new Promise((resolve) => setTimeout(resolve, 2000));
  }
}

// 重试接口在后台执行；若响应未携带子任务 ID，用 latest 轮询找 parent_task_id 匹配的任务。
async function waitForRetry(targetId, { timeoutMs = 590_000 } = {}) {
  const started = performance.now();
  let childId = null;
  while (performance.now() - started < 120_000) {
    const latest = await api("/api/v1/sync/import/tasks/latest", {}, 30_000);
    const task = latest.payload?.data ?? latest.payload;
    if (task && task.parent_task_id === targetId && task.id !== targetId) {
      childId = task.id;
      break;
    }
    if (task && task.id === targetId && task.status !== "running") break;
    await new Promise((resolve) => setTimeout(resolve, 2000));
  }
  if (childId) return { ...(await waitForTask(childId, { timeoutMs })), childId };
  return { fallback: true, task: (await getTask(targetId)).task };
}

async function syncAll(label) {
  const started = performance.now();
  for (let attempt = 1; attempt <= 3; attempt += 1) {
    let result;
    try {
      result = await api("/api/v1/sync/subscriptions", {
        method: "POST",
        headers: { "X-MagicPodcast-Confirmation": CONFIRM_SYNC },
      }, 590_000);
    } catch (error) {
      return { label, error: String(error.message ?? error),
        ms: Math.round(performance.now() - started) };
    }
    if (result.status !== 429) {
      return { label, status: result.status, ms: result.ms, payload: result.payload };
    }
    const waitMs = (result.payload?.error?.details?.retry_after_seconds ?? 35) * 1000 + 1500;
    console.error(`syncAll: 429 rate limited, waiting ${waitMs}ms (attempt ${attempt})`);
    await new Promise((resolve) => setTimeout(resolve, waitMs));
  }
  return { label, status: 429, ms: Math.round(performance.now() - started), payload: null };
}

async function dbCounts(dbPath) {
  // 通过后端业务接口读库内事实，避免驱动器直接依赖 sqlite3。
  const podcasts = await api("/api/v1/podcasts?page=1&page_size=200&view=summary", {}, 60_000);
  const rows = podcasts.payload?.data?.podcasts ?? podcasts.payload?.data?.items ?? podcasts.payload?.data ?? [];
  const list = Array.isArray(rows) ? rows : [];
  return {
    podcastCount: list.length,
    podcasts: list.map((row) => ({
      id: row.id, title: row.title, episodeCount: row.episode_count ?? row.episodes ?? null,
    })),
  };
}

async function rssState() {
  const response = await fetch(new URL("/admin/state", rssUrl), { signal: AbortSignal.timeout(10_000) });
  return response.json();
}

async function rssFault(slug, fault) {
  const response = await fetch(new URL("/admin/fault", rssUrl), {
    method: "POST", body: JSON.stringify({ slug, fault }),
    signal: AbortSignal.timeout(10_000),
  });
  return response.json();
}

async function rssAdvance(slug, advance) {
  const response = await fetch(new URL("/admin/advance", rssUrl), {
    method: "POST", body: JSON.stringify({ slug, ...advance }),
    signal: AbortSignal.timeout(10_000),
  });
  return response.json();
}

function makeOpml(slugList, name) {
  // 直接调用同目录 make-opml.mjs 的逻辑，避免驱动器依赖 shell。
  const esc = (text) => text.replaceAll("&", "&amp;").replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;").replaceAll('"', "&quot;");
  const bySlug = new Map(scenario.podcasts.map((p) => [p.slug, p]));
  const outlines = slugList.map((slug, index) => {
    const spec = bySlug.get(slug);
    return `  <outline text="${esc(spec.title ?? slug)}" title="${esc(spec.title ?? slug)}">
    <outline type="rss" text="${esc(spec.title ?? slug)}" xmlUrl="${rssUrl}/feed/${slug}.xml" htmlUrl="${rssUrl}/page/${slug}" sync598-index="${index}"/>
  </outline>`;
  });
  const opml = `<?xml version="1.0" encoding="UTF-8"?>
<opml version="2.0">
  <head><title>sync598 ${name}</title></head>
  <body>
${outlines.join("\n")}
  </body>
</opml>
`;
  const path = join(workDir, `${name}.opml`);
  writeFileSync(path, opml);
  return path;
}

const episodesViaApi = async (podcastId) => {
  const result = await api(`/api/v1/podcasts/${podcastId}/episodes?page=1&page_size=1&view=summary`, {}, 30_000);
  const payload = result.payload ?? {};
  return payload?.pagination?.total ?? payload?.data?.pagination?.total
    ?? payload?.data?.total ?? null;
};

async function main() {
  const record = { phase: values.phase, startedAt: new Date().toISOString(), backUrl, rssUrl };
  const taskId = values["task-id"] ? Number(values["task-id"]) : null;

  switch (values.phase) {
    case "import": {
      const first32 = slugs.slice(0, 32);
      const last1 = slugs.slice(32);
      if (slugs.length !== 33) throw new Error(`scenario must have 33 podcasts, got ${slugs.length}`);
      const opml32 = makeOpml(first32, "batch-32");
      const opml1 = makeOpml(last1, "batch-1");

      record.preview32 = await preview(opml32);
      record.preview1 = await preview(opml1);

      // 第 33 档：常驻受限故障 → 首次导入失败，重试恢复（对照真实事件「1 档在重试中新建」）。
      const restricted = last1[0];
      record.faultArmed = await rssFault(restricted, "restricted");

      record.import32 = await importSse(opml32, "batch-32");
      record.import1 = await importSse(opml1, "batch-1-fault");

      const latest = await api("/api/v1/sync/import/tasks/latest", {}, 30_000);
      record.latestTaskAfterFault = latest.payload?.data ?? latest.payload;

      // 重试失败档：先解除受限故障，再触发重试，等待子任务完成。
      const retryTargetId = taskId ?? record.latestTaskAfterFault?.id ?? record.import1?.taskId;
      if (!retryTargetId) throw new Error("cannot resolve import task id for retry");
      record.faultCleared = await rssFault(restricted, null);
      record.retry = await retryTask(retryTargetId);
      record.retryWait = await waitForRetry(retryTargetId);

      record.podcastsAfter = await dbCounts();
      writeFileSync(values.out, JSON.stringify(record, null, 2));
      console.error(`import-driver: import phase done -> ${values.out}`);
      break;
    }

    case "interrupt": {
      const first32 = slugs.slice(0, 32);
      const opml32 = makeOpml(first32, "interrupt-32");
      const pidFile = values["backend-pidfile"];
      if (!pidFile || !existsSync(pidFile)) throw new Error("--backend-pidfile is required for interrupt");
      const pid = Number(readFileSync(pidFile, "utf8").trim());
      const latestBefore = await api("/api/v1/sync/import/tasks/latest", {}, 30_000);

      // 32 档全量导入约 300ms 就能跑完，直接杀会打不中。
      // 给一部分 feed 挂 30s 慢响应故障，把导入拖在写入中途再杀。
      const slowed = [];
      for (const slug of first32.filter((_, i) => i % 4 === 0)) {
        await rssFault(slug, "slow");
        slowed.push(slug);
      }
      record.slowedFeeds = slowed;

      // 启动导入（SSE 在后台消费），N 秒后杀后端。
      const importPromise = importSse(opml32, "interrupted-batch-32");
      await new Promise((resolve) => setTimeout(resolve, Number(values["interrupt-after-s"]) * 1000));
      try { process.kill(pid, "SIGKILL"); } catch (error) {
        record.killError = String(error.message ?? error);
      }
      const killedAt = new Date().toISOString();
      const importResult = await importPromise;
      record.interrupt = { pid, killedAt, importEventCount: importResult.eventCount,
        lastEvents: importResult.lastEvents };
      record.latestTaskBefore = latestBefore.payload?.data ?? latestBefore.payload;
      writeFileSync(values.out, JSON.stringify(record, null, 2));
      console.error(`import-driver: interrupt phase done (backend killed at ${killedAt}) -> ${values.out}`);
      break;
    }

    case "resume": {
      if (!taskId) throw new Error("--task-id is required for resume");
      record.taskBefore = (await getTask(taskId)).task;
      record.retry = await retryTask(taskId);
      record.retryWait = await waitForRetry(taskId);
      record.podcastsAfter = await dbCounts();
      writeFileSync(values.out, JSON.stringify(record, null, 2));
      console.error(`import-driver: resume phase done -> ${values.out}`);
      break;
    }

    case "backfill": {
      record.rssBefore = await rssState();
      record.sync = await syncAll("history-backfill");
      record.rssAfter = await rssState();
      record.podcastsAfter = await dbCounts();
      writeFileSync(values.out, JSON.stringify(record, null, 2));
      console.error(`import-driver: backfill done in ${record.sync?.ms ?? "?"}ms -> ${values.out}`);
      break;
    }

    case "daily": {
      // 推进：换址样刊 +2 新增 +10 修订；常规样刊 +1 新增；断流样刊不动。
      const advances = [];
      for (const spec of scenario.podcasts) {
        if (spec.slug.startsWith("mutator")) {
          advances.push({ slug: spec.slug, add: 2, update: 10, mutateAudio: true });
        } else if (spec.slug.startsWith("reg-")) {
          advances.push({ slug: spec.slug, add: 1, update: 0, mutateAudio: false });
        }
      }
      record.advances = [];
      for (const advance of advances) {
        record.advances.push(await rssAdvance(advance.slug, advance));
      }
      record.rssBefore = await rssState();
      record.sync = await syncAll("daily-round");
      record.podcastsAfter = await dbCounts();
      writeFileSync(values.out, JSON.stringify(record, null, 2));
      console.error(`import-driver: daily round done -> ${values.out}`);
      break;
    }

    case "verify": {
      record.rss = await rssState();
      record.podcastsAfter = await dbCounts();
      const withEpisodes = [];
      for (const podcast of record.podcastsAfter.podcasts) {
        const total = await episodesViaApi(podcast.id);
        withEpisodes.push({ ...podcast, actualEpisodes: total });
      }
      record.episodesCheck = withEpisodes;
      record.uniqueEpisodeSum = withEpisodes.reduce((sum, row) => sum + (row.actualEpisodes ?? 0), 0);
      writeFileSync(values.out, JSON.stringify(record, null, 2));
      console.error(`import-driver: verify done (sum=${record.uniqueEpisodeSum}) -> ${values.out}`);
      break;
    }

    default:
      throw new Error(`unknown phase ${values.phase}`);
  }
}

main().catch((error) => {
  console.error(`import-driver stopped: ${error.message ?? error}`);
  process.exitCode = 1;
});
