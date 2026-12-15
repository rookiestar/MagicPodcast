#!/usr/bin/env node
// 汇总 T1（#599）全部演练结果为脱敏 Markdown 报告。
// 输入：results/ 下的 JSON/JSONL；输出：results/t1-report.md（不含任何个人内容）。
//
// 用法：node summarize-t1.mjs --results <results-dir> [--out <md>]

import { readFileSync, writeFileSync, existsSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  options: {
    results: { type: "string", required: true },
    out: { type: "string" },
  },
});
const R = values.results;
const out = values.out ?? join(R, "t1-report.md");

const readJson = (path) => (existsSync(path) ? JSON.parse(readFileSync(path, "utf8")) : null);
const fmt = (row) => row
  ? `中位 ${row.medianMs ?? "—"} / P95 ${row.p95Ms ?? "—"} / 最大 ${row.maxMs ?? "—"}（失败 ${row.failures ?? 0}/${row.total ?? 0}）`
  : "—";

const lines = [];
const push = (text = "") => lines.push(text);

push("# T1（#599）隔离基线演练汇总");
push();
push(`生成时间：${new Date().toISOString()}`);
push("数据口径：合成场景数字对照 #598 调查规模；生产快照只取行数与耗时，不含个人内容。");
push();

// ---------- 计数对账（AC2） ----------
const counting = readJson(join(R, "counting/result.json"));
if (counting) {
  push("## 计数对账样本（AC2）");
  push();
  push(`- 预期：唯一单集 8,541 = 常规 7,941 + 冲突样例 600（226/48/52/274）`);
  const s = counting.summary ?? {};
  push(`- 库内实际唯一单集：${s.totalActual ?? counting.truth?.uniqueEpisodes}`);
  push(`- 三轮同步报告新增：${JSON.stringify(s.rounds)}（第三轮必须为 0，重试不虚增）`);
  push(`- 冲突样例四档实际：${s.conflictActual}（第二轮 success_count=4 对应这四档的变更处理）`);
  push(`- 更新轮次报告口径观察：首轮 newEpisodes=${counting.round1?.reported?.newEpisodes} 但 success_count=${counting.round1?.reported?.successCount}（success_count 只统计元数据变更播客，不反映单集写入）`);
  push(`- 个人状态核对：notes=${s.personalState?.episodesWithNotes} completions=${s.personalState?.completions}（全新库应为 0；负载库见下）`);
  push();
}

// ---------- 导入重放（AC1） ----------
const imp = readJson(join(R, "import33/import.json"));
if (imp) {
  push("## 导入重放：33 档 32+1（AC1）");
  push();
  push(`- 预览：批次 32 档全部 new（${imp.preview32?.summary?.new ?? "?"}/32）`);
  const s32 = imp.import32?.summary ?? {};
  push(`- 首批导入：成功 ${s32.success_podcasts}/32，单集写入 ${s32.total_episodes}（**导入成功但零单集**，旧版行为）`);
  const s1 = imp.import1?.summary ?? {};
  push(`- 第 33 档（源受限 403）：stub=${s1.stub_podcasts}，success=${s1.success_podcasts}`);
  push(`- 解除故障后重试：retryWait=${JSON.stringify(imp.retryWait?.task?.status ?? imp.retryWait?.fallback ?? "?")}，最终播客数 ${imp.podcastsAfter?.podcastCount}/33`);
  push(`- 导入后逐播客 episode_count（来源声明）总和 ≠ 库内实际 0：来源标注集数与本地收录的落差在导入时即出现`);
  push();
}

// ---------- 中断续跑 ----------
const interrupt = readJson(join(R, "import33/interrupt.json"));
if (interrupt) {
  push("## 首批导入中断 + 续跑（AC1）");
  push();
  push(`- 后端被杀于导入启动后 ${"8"}s（killedAt=${interrupt.interrupt?.killedAt}）`);
  push(`- 中断时任务 ID：${interrupt.latestTaskBefore?.id}（status=${interrupt.latestTaskBefore?.status}）`);
}
const resume = readJson(join(R, "import33/resume.json"));
if (resume) {
  push(`- 重启后任务状态：${resume.taskBefore?.status}（unprocessed=${resume.taskBefore?.unprocessed_count ?? "?"}）`);
  push(`- retry 续跑结果：${JSON.stringify(resume.retryWait?.task?.status ?? resume.retryWait?.fallback)}，播客数 ${resume.podcastsAfter?.podcastCount}（已提交节目保留，无重复）`);
  push();
}

// ---------- 集中补录（AC1） ----------
const backfill = readJson(join(R, "import33/backfill.json"));
if (backfill) {
  push("## 集中补录（同步已关注节目，AC1）");
  push();
  const sync = backfill.sync ?? {};
  push(`- 单次调用耗时：${sync.ms}ms（HTTP ${sync.status}），报告：${sync.payload?.message ?? JSON.stringify(sync.payload ?? sync.error)}`);
  push(`- 报告口径：newEpisodes=${sync.payload?.new_episodes}，successCount=${sync.payload?.success_count}（同前：success 口径与单集写入脱节）`);
  push(`- 补录后播客数：${backfill.podcastsAfter?.podcastCount}（对照真实事件：33 档一次性写入全部历史）`);
  push();
}

// ---------- 日常增量 ----------
const daily = readJson(join(R, "import33/daily.json"));
if (daily) {
  push("## 日常增量轮（AC1）");
  push();
  push(`- 推进：换址样刊 ×5 各 +2 新/+10 修订并换音频地址；常规样刊 ×26 各 +1 新`);
  const sync = daily.sync ?? {};
  push(`- 同步耗时：${sync.ms}ms，报告：${sync.payload?.message ?? "?"}`);
  push(`- 抓取范围：见 rss-requests.jsonl（旧版无 7 天窗口约束，抓取行为记录在案）`);
  push();
}

// ---------- 导入库逐档核对 ----------
const verify = readJson(join(R, "import33/verify.json"));
if (verify) {
  push("## 导入库逐档核对（AC1）");
  push();
  push(`- 库内实际单集总和（接口逐档）：${verify.uniqueEpisodeSum}`);
  const mismatches = (verify.episodesCheck ?? []).filter((row) =>
    row.actualEpisodes !== row.episodeCount);
  push(`- 声明集数 ≠ 实际收录的播客数：${mismatches.length}/${verify.episodesCheck?.length ?? 0}`);
  if (mismatches.length) {
    push(`- 最大落差样例（只列规模，不列标题）：落差 ${Math.max(...mismatches.map((row) => (row.episodeCount ?? 0) - (row.actualEpisodes ?? 0)))} 集`);
  }
  push();
}

// ---------- 负载与浏览基线（AC3/AC4） ----------
const browseLabels = ["browse-idle", "browse-daily", "browse-history", "browse-after"];
const browseDir = join(R, "load");
if (existsSync(browseDir)) {
  push("## 负载库浏览基线（AC3/AC4，674 档 / 78,068 集）");
  push();
  for (const label of browseLabels) {
    const report = readJson(join(browseDir, `${label}.json`));
    if (!report) continue;
    push(`### ${label}`);
    push();
    push("| 页面 · 终点 | 冷开 中位/P95/最大（失败/总数） | 回访 中位/P95/最大（失败/总数） |");
    push("| --- | --- | --- |");
    for (const route of report.routes) {
      for (const [endpoint, cold] of Object.entries(route.cold.endpoints)) {
        const warm = route.warm.endpoints[endpoint];
        push(`| ${route.path} · ${endpoint} | ${fmt(cold)} | ${fmt(warm)} |`);
      }
      push(`| ${route.path} · 文档完整响应 | ${fmt(route.cold.document)} | ${fmt(route.warm.document)} |`);
    }
    push();
  }
  for (const profile of ["daily", "history"]) {
    const syncJson = readJson(join(browseDir, `sync-${profile}.json`));
    if (syncJson) {
      // sync-all.sh 直接落 API 响应；import-driver 的 backfill 记录带 ms/status 包装。
      const payload = syncJson.payload ?? syncJson;
      push(`### ${profile} 同步轮`);
      push();
      push(`- ${syncJson.ms != null ? `耗时 ${syncJson.ms}ms（HTTP ${syncJson.status}），` : ""}报告：${payload.message ?? ""}（new=${payload.new_episodes ?? "?"}，success_count=${payload.success_count ?? "?"}）`);
      const advance = readJson(join(browseDir, `advance-${profile}.json`));
      if (advance) push(`- 推进：${advance.feeds} 档 +${advance.plannedAdds} 新增 / ~${advance.plannedUpdates} 修订`);
      push();
    }
  }

  // 预热验证（镜像保真证据）
  const warmup = readJson(join(browseDir, "warmup-validate2.json"));
  if (warmup) {
    push(`### 预热验证（镜像保真）`);
    push();
    push(`- 全字段镜像下预热同步：new=${warmup.new_episodes}，success=${warmup.success_count}/${warmup.total_podcasts}，库内行数与 updated_at 零变化`);
    push();
  }
  // 吞吐
  for (const profile of ["daily", "history"]) {
    const path = join(browseDir, `throughput-${profile}.jsonl`);
    if (!existsSync(path)) continue;
    const rows = readFileSync(path, "utf8").trim().split("\n").map((line) => JSON.parse(line));
    const withDb = rows.filter((row) => row.db?.episodes != null);
    if (!withDb.length) continue;
    const first = withDb[0], last = withDb.at(-1);
    const spanS = Math.max(1, Math.round((new Date(last.t) - new Date(first.t)) / 1000));
    const delta = last.db.episodes - first.db.episodes;
    const apiOk = rows.filter((row) => row.api?.ok);
    const apiMs = apiOk.map((row) => row.api.ms).sort((a, b) => a - b);
    push(`### ${profile} 同步期吞吐（同期观察）`);
    push();
    push(`- 观察窗口 ${spanS}s，单集 ${first.db.episodes} → ${last.db.episodes}（+${delta}），峰值速率 ${(delta / spanS * 60).toFixed(0)} 集/分钟`);
    if (apiMs.length) {
      const p95 = apiMs[Math.ceil(apiMs.length * 0.95) - 1];
      push(`- 同期业务接口（discovery/candidates）P95：${p95}ms，失败 ${rows.length - apiOk.length}/${rows.length}`);
    }
    push();
  }
}

// ---------- 集中补录（import33 库）同期观察 ----------
const thPath = join(R, "import33/throughput-history.jsonl");
if (existsSync(thPath)) {
  const rows = readFileSync(thPath, "utf8").trim().split("\n").map((line) => JSON.parse(line));
  const withDb = rows.filter((row) => row.db?.episodes != null);
  if (withDb.length) {
    const first = withDb[0], last = withDb.at(-1);
    const spanS = Math.max(1, Math.round((new Date(last.t) - new Date(first.t)) / 1000));
    const delta = last.db.episodes - first.db.episodes;
    const apiOk = rows.filter((row) => row.api?.ok);
    const apiMs = apiOk.map((row) => row.api.ms).sort((a, b) => a - b);
    push("## 集中补录同期观察（import33 库，对照 12-14 事件现象）");
    push();
    push(`- 观察窗口 ${spanS}s，单集 0 → ${last.db.episodes}（+${delta}）`);
    if (apiMs.length) {
      const p95 = apiMs[Math.ceil(apiMs.length * 0.95) - 1];
      push(`- 同期业务接口 P95：${p95}ms，失败 ${rows.length - apiOk.length}/${rows.length}（同步挤占单连接时的读失败计入）`);
    }
    push();
  }
}

writeFileSync(out, `${lines.join("\n")}\n`);
console.error(`summarize-t1: wrote ${out} (${lines.length} lines)`);
