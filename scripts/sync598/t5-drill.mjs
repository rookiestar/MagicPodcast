#!/usr/bin/env node
// sync598 T5 端到端演练（#603）：持久批量任务的恢复、取消、重试、
// 双入口复用、1,201 集跨批自动完成与断线查询。
//
// 前置：隔离栈已启动（空库 + import33 场景），后端为新二进制。
// 阶段由编排脚本按序调用，本脚本支持：
//   start      启动批量任务并记录 task_id（供后续阶段引用）
//   resume     重启后查询同一任务并等待完成（跳过已完成档）
//   cancel     取消运行中任务并落定
//   retry      重试未完成项并等待完成
//   verify     汇总库内单集数与任务终态
// 每个阶段输出 JSON（--out）。

import { readFileSync, writeFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { performance } from "node:perf_hooks";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  options: {
    "back-url": { type: "string", default: "http://127.0.0.1:18190" },
    phase: { type: "string", required: true },
    "task-file": { type: "string", required: true },
    "work-dir": { type: "string", required: true },
    out: { type: "string", required: true },
    "cancel-after-s": { type: "string", default: "2" },
  },
});
mkdirSync(values["work-dir"], { recursive: true });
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

const CONF = { "X-MagicPodcast-Confirmation": "SYNC SUBSCRIPTIONS" };

async function startTask(entry) {
  // 同步组限流 2 次/分钟：429 时按 retry_after 退避。
  for (let attempt = 1; attempt <= 3; attempt += 1) {
    const result = await api("/api/v1/sync/subscriptions", { method: "POST", headers: CONF }, 60_000);
    const body = result.payload ?? {};
    if (result.status !== 429) {
      return { status: result.status, ms: result.ms, task_id: body.task_id, reused: body.reused,
        total: body.total_podcasts, statusField: body.status, message: body.message, attempts: attempt };
    }
    const waitMs = (body?.error?.details?.retry_after_seconds ?? 35) * 1000 + 1500;
    console.error(`startTask: 429, waiting ${waitMs}ms`);
    await sleep(waitMs);
  }
  return { status: 429 };
}

async function waitForTerminal(taskId, timeoutMs = 240_000) {
  const started = performance.now();
  for (;;) {
    const result = await api(`/api/v1/sync/batch/${taskId}`, {}, 30_000);
    const task = result.payload?.data?.task;
    if (task && task.finished_at) return task;
    if (performance.now() - started > timeoutMs) return task;
    await sleep(1000);
  }
}

async function dbEpisodes(dbPath) {
  const { execFileSync } = await import("node:child_process");
  const out = execFileSync("sqlite3", [`file:${dbPath}?mode=ro`,
    "SELECT count(*) FROM episodes;"], { encoding: "utf8", timeout: 30_000 });
  return Number(out.trim());
}

async function main() {
  const dbPath = process.env.SYNC598_DB;
  if (!dbPath) throw new Error("SYNC598_DB required");
  const record = { phase: values.phase, startedAt: new Date().toISOString() };

  switch (values.phase) {
    case "start": {
      record.start = await startTask();
      if (!record.start.task_id) throw new Error(`启动失败: ${JSON.stringify(record.start)}`);
      // 双入口复用：立即再启动一次，应返回同一任务。
      record.secondStart = await startTask();
      record.reuseVerified = record.secondStart.reused === true &&
        record.secondStart.task_id === record.start.task_id;
      writeFileSync(values["task-file"], JSON.stringify({ taskId: record.start.task_id }));
      break;
    }
    case "cancel": {
      const { taskId } = JSON.parse(readFileSync(values["task-file"], "utf8"));
      await sleep(Number(values["cancel-after-s"]) * 1000);
      for (let attempt = 1; attempt <= 3; attempt += 1) {
        record.cancel = await api(`/api/v1/sync/batch/${taskId}/cancel`, {
          method: "POST",
          headers: { "X-MagicPodcast-Confirmation": "CANCEL SYNC", "Content-Type": "application/json" },
          body: JSON.stringify({ confirmation_text: "CANCEL SYNC" }),
        }, 30_000);
        if (record.cancel.status !== 429) break;
        const waitMs = (record.cancel.payload?.error?.details?.retry_after_seconds ?? 35) * 1000 + 1500;
        console.error(`cancel: 429, waiting ${waitMs}ms`);
        await sleep(waitMs);
      }
      const task = await waitForTerminal(taskId, 60_000);
      record.taskAfterCancel = { status: task?.status, business: task?.business_status,
        success: task?.success_podcasts, pending: task?.pending_podcasts,
        created: task?.created_episodes, finished: Boolean(task?.finished_at) };
      record.committedRetained = (task?.created_episodes ?? 0) > 0 || (task?.success_podcasts ?? 0) > 0;
      break;
    }
    case "resume": {
      // 服务重启后：查询同一任务（断线查询），等待其被新实例接管并完成。
      const { taskId } = JSON.parse(readFileSync(values["task-file"], "utf8"));
      const latest = await api("/api/v1/sync/batch/latest", {}, 30_000);
      record.queryAfterRestart = { status: latest.status,
        taskId: latest.payload?.data?.task?.id, taskStatus: latest.payload?.data?.task?.status,
        sameTask: latest.payload?.data?.task?.id === taskId };
      const task = await waitForTerminal(taskId, 300_000);
      record.taskAfterResume = { status: task?.status, success: task?.success_podcasts,
        pending: task?.pending_podcasts, created: task?.created_episodes,
        progressTail: (task?.podcast_progress ?? []).slice(-3) };
      break;
    }
    case "retry": {
      const { taskId } = JSON.parse(readFileSync(values["task-file"], "utf8"));
      for (let attempt = 1; attempt <= 3; attempt += 1) {
        record.retry = await api(`/api/v1/sync/batch/${taskId}/retry`, {
          method: "POST",
          headers: { "X-MagicPodcast-Confirmation": "RETRY SYNC", "Content-Type": "application/json" },
          body: JSON.stringify({ confirmation_text: "RETRY SYNC" }),
        }, 30_000);
        if (record.retry.status !== 429) break;
        const waitMs = (record.retry.payload?.error?.details?.retry_after_seconds ?? 35) * 1000 + 1500;
        console.error(`retry: 429, waiting ${waitMs}ms`);
        await sleep(waitMs);
      }
      const task = await waitForTerminal(taskId, 300_000);
      record.taskAfterRetry = { status: task?.status, success: task?.success_podcasts,
        pending: task?.pending_podcasts, created: task?.created_episodes, updated: task?.updated_episodes };
      break;
    }
    case "verify": {
      const { taskId } = JSON.parse(readFileSync(values["task-file"], "utf8"));
      const task = (await api(`/api/v1/sync/batch/${taskId}`, {}, 30_000)).payload?.data?.task;
      record.finalTask = { status: task?.status, success: task?.success_podcasts,
        pending: task?.pending_podcasts, created: task?.created_episodes };
      record.dbEpisodes = await dbEpisodes(dbPath);
      break;
    }
    default:
      throw new Error(`unknown phase ${values.phase}`);
  }

  writeFileSync(values.out, JSON.stringify(record, null, 2));
  console.error(`t5-drill[${values.phase}]: ${JSON.stringify(record).slice(0, 300)}`);
}

main().catch((error) => {
  console.error(`t5-drill stopped: ${error.message ?? error}`);
  process.exitCode = 1;
});
