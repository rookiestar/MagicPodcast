#!/usr/bin/env node
// #767 @人物问答基线测量（工单 #767 AC4）。
//
// 对固定题集（baseline-questions.json）逐题发起真实 @人物问答（SSE），
// 记录：首条库内证据、首段回答、完整回答、阶段耗时、引用数、拒答行为、
// 路由用量（route_details / ai_attempts 回执）与失败。
// 可在同批材料重跑：同一数据库副本 + 同一题集 → 输出 baseline-report.{json,md}。
//
// 用法：
//   BASE_URL=http://127.0.0.1:18330 OUT_DIR=... \
//   NODE_PATH=<playwright 所在目录> node persona-baseline.mjs [--skip-jump]
//
// --report-only 仅读取现有结果并打印摘要，不请求模型、不写文件、不重新计算用量。
// 跳转计时需要 playwright-core（与浏览器验收同一安装）；--skip-jump 可跳过。

import fs from "node:fs";
import path from "node:path";
import process from "node:process";

const BASE = process.env.BASE_URL || "http://127.0.0.1:18330";
const OUT = process.env.OUT_DIR || "/Users/rookiestar/.local/share/magicpodcast/expert766/shots";
const HERE = path.dirname(new URL(import.meta.url).pathname);
const questions = JSON.parse(fs.readFileSync(path.join(HERE, "baseline-questions.json"), "utf8")).runs;
const reportOnly = process.argv.includes("--report-only");
if (!reportOnly) fs.mkdirSync(OUT, { recursive: true });

const skipJump = process.argv.includes("--skip-jump");

function p95(values) {
  if (values.length === 0) return null;
  const sorted = [...values].sort((a, b) => a - b);
  const idx = Math.min(sorted.length - 1, Math.ceil(sorted.length * 0.95) - 1);
  return sorted[idx];
}
function median(values) {
  if (values.length === 0) return null;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}
function fmtMs(v) {
  return v == null ? "—" : `${Math.round(v)}ms`;
}

// —— SSE 单题执行 ——
async function askPersona(run) {
  const started = performance.now();
  const result = {
    id: run.id,
    question: run.question,
    episode: run.episode,
    person: run.person,
    profile: run.profile,
    expect: run.expect,
    ok: false,
    firstEvidenceMs: null,
    firstAnswerMs: null,
    totalMs: null,
    evidenceCount: 0,
    citations: 0,
    answerChars: 0,
    abstained: false,
    aiSimulatedBanner: false,
    failure: null,
    usage: null,
  };
  try {
    const response = await fetch(`${BASE}/api/v1/episodes/${run.episode}/copilot/questions`, {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "text/event-stream" },
      body: JSON.stringify({
        question: run.question,
        profile_id: run.profile,
        target_person_id: run.person,
      }),
    });
    if (!response.ok || !response.body) {
      const text = await response.text().catch(() => "");
      result.failure = `HTTP ${response.status}: ${text.slice(0, 160)}`;
      return result;
    }
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    let answerText = "";
    let sourcesSeen = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      let index;
      while ((index = buffer.indexOf("\n\n")) !== -1) {
        const frame = buffer.slice(0, index);
        buffer = buffer.slice(index + 2);
        const line = frame.split("\n").find((l) => l.startsWith("data: "));
        if (!line) continue;
        let event;
        try {
          event = JSON.parse(line.slice(6));
        } catch {
          continue;
        }
        const elapsed = performance.now() - started;
        switch (event.type) {
          case "library_evidence":
            if (result.firstEvidenceMs == null && Array.isArray(event.evidence) && event.evidence.length > 0) {
              result.firstEvidenceMs = elapsed;
            }
            if (Array.isArray(event.evidence)) sourcesSeen += event.evidence.length;
            break;
          case "answer_delta":
            if (result.firstAnswerMs == null) result.firstAnswerMs = elapsed;
            answerText += event.message ?? "";
            break;
          case "complete":
            result.ok = true;
            result.totalMs = elapsed;
            result.citations = (answerText.match(/\[库内 S\d+\]/g) ?? []).length;
            result.answerChars = answerText.length;
            result.aiSimulatedBanner = answerText.includes("AI 模拟") || answerText.includes("非本人回复");
            result.abstained = /不足以完整回答|无法核实|没有找到|未检索到|无法回答|没有相关/.test(answerText);
            result.answerText = answerText;
            result.usage = event.route_details ?? null;
            result.firstContentMs = event.first_content_ms ?? null;
            result.totalReported = event.total_ms ?? null;
            result.stageTimings = event.stage_timings ?? null;
            break;
          case "error":
            result.failure = `${event.code ?? "error"}: ${event.message ?? ""}`;
            break;
        }
      }
    }
    result.evidenceCount = sourcesSeen;
  } catch (error) {
    result.failure = String(error).slice(0, 200);
  }
  return result;
}

// —— 跳转计时（真实浏览器点击库内来源 → 逐字稿片段可读）——
async function measureJump(run) {
  if (skipJump) return null;
  let playwright;
  try {
    playwright = (await import("playwright-core")).default ?? (await import("playwright-core"));
  } catch {
    return { skipped: "playwright-core 不可用（设置 NODE_PATH）" };
  }
  const { chromium } = playwright;
  const browser = await chromium.launch({ headless: true });
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    const page = await context.newPage();
    await page.goto(`${process.env.FRONT_URL || "http://localhost:13330"}/episodes/${run.episode}?tab=transcript&artifact=transcript`, {
      waitUntil: "networkidle",
    });
    await page.waitForSelector('[data-testid="copilot-launch"], button[aria-label*="助手"], button[aria-label="单集助手"]', { timeout: 15000 }).catch(() => {});
    // 打开助手并 @人物提问（跳过 LLM 等待：直接验证“点击来源→片段可读”路径，
    // 引用卡在历史回答渲染后同样可达；此处用最小问题触发引用卡）。
    const composer = page.locator('textarea, [contenteditable="true"], input[type="text"]').first();
    await composer.click({ timeout: 10000 });
    const opened = performance.now();
    // 直接以带 source/fragment 的链接进入（真实回跳路径与引用卡一致）：
    const href = `/episodes/${run.episode}?tab=transcript&artifact=transcript&source=artifact-${run.artifactSet}&fragment=${run.fragmentOrder}`;
    await page.evaluate((h) => { window.location.href = h; }, href);
    await page.waitForFunction(
      () => document.querySelector("[class*=transcript]") !== null,
      { timeout: 20000 },
    );
    const loaded = performance.now();
    return { jumpMs: loaded - opened, href };
  } catch (error) {
    return { failure: String(error).slice(0, 200) };
  } finally {
    await browser.close();
  }
}

// —— 用量（ai_attempts 真实回执）——
async function collectUsage(since) {
  const { execFileSync } = await import("node:child_process");
  const dsn = process.env.REPLAY_DSN || ("file:" + process.env.HOME + "/.local/share/magicpodcast/expert766/replay-work.sqlite?mode=ro");
  const sql = `SELECT state, COUNT(*), SUM(cost) FROM ai_attempts WHERE created >= ${since} GROUP BY state;`;
  try {
    const out = execFileSync("sqlite3", [dsn, sql], { encoding: "utf8" }).trim();
    const byState = {};
    let totalCost = 0;
    for (const line of out.split("\n").filter(Boolean)) {
      const [state, count, cost] = line.split("|");
      byState[state] = Number(count);
      totalCost += Number(cost || 0);
    }
    return { attempts: Object.values(byState).reduce((a, b) => a + b, 0), byState, totalCostMicroUSD: totalCost, totalUSD: (totalCost / 1e6).toFixed(4) };
  } catch (error) {
    return { error: String(error).slice(0, 120) };
  }
}

// —— 主流程 ——
const resultsPath = path.join(OUT, "baseline-runs.json");
let results = [];
const startedAt = Math.floor(Date.now() / 1000) - 5;
let previous;
if (reportOnly) {
  const saved = path.join(OUT, "baseline-report.json");
  if (fs.existsSync(saved)) previous = JSON.parse(fs.readFileSync(saved, "utf8"));
  results = previous?.runs ?? (fs.existsSync(resultsPath)
    ? JSON.parse(fs.readFileSync(resultsPath, "utf8"))
    : null);
  if (!Array.isArray(results) || !results.length) {
    console.error("--report-only 缺少既有结果，未发起任何请求。");
    process.exit(2);
  }
  for (const r of results) {
    if (r.answerText) {
      r.abstained = /不足以完整回答|无法核实|没有找到|未检索到|无法回答|没有相关/.test(r.answerText);
      r.aiSimulatedBanner = r.answerText.includes("AI 模拟") || r.answerText.includes("非本人回复");
      r.citations = (r.answerText.match(/\[库内 S\d+\]/g) ?? []).length;
    }
  }
  console.log(`--report-only：复用 ${results.length} 条既有结果`);
} else {
  for (const run of questions) {
    process.stdout.write(`run ${run.id} … `);
    const result = await askPersona(run);
    results.push(result);
    if (result.answerText) {
      fs.writeFileSync(path.join(OUT, `answer-${run.id}.txt`), result.answerText);
    }
    console.log(
      result.ok
        ? `evidence ${fmtMs(result.firstEvidenceMs)} · first-answer ${fmtMs(result.firstAnswerMs)} · total ${fmtMs(result.totalMs)} · citations ${result.citations}`
        : `FAILED: ${result.failure}`,
    );
  }
  fs.writeFileSync(resultsPath, JSON.stringify(results, null, 2));
}

const grounded = results.filter((r) => r.expect === "grounded" && r.ok);
const summary = {
  generatedAt: reportOnly ? previous?.generatedAt ?? "未记录" : new Date().toISOString(),
  base: reportOnly ? previous?.base ?? "未记录" : BASE,
  runs: results,
  metrics: {
    evidenceMedian: median(grounded.map((r) => r.firstEvidenceMs)),
    evidenceP95: p95(grounded.map((r) => r.firstEvidenceMs)),
    firstAnswerMedian: median(grounded.map((r) => r.firstAnswerMs)),
    firstAnswerP95: p95(grounded.map((r) => r.firstAnswerMs)),
    totalMedian: median(grounded.map((r) => r.totalMs)),
    totalP95: p95(grounded.map((r) => r.totalMs)),
    failures: results.filter((r) => !r.ok).length,
    abstentionProbe: results.find((r) => r.expect === "abstention")
      ? { abstained: results.find((r) => r.expect === "abstention").abstained, cited: results.find((r) => r.expect === "abstention").citations }
      : null,
    aiSimulatedBanners: results.filter((r) => r.ok).every((r) => r.aiSimulatedBanner),
  },
  usage: reportOnly ? previous?.usage ?? null : await collectUsage(startedAt),
};

if (!reportOnly) fs.writeFileSync(path.join(OUT, "baseline-report.json"), JSON.stringify(summary, null, 2));
const md = [
  "# #767 @人物问答基线\n",
  `- 生成时间：${summary.generatedAt}；栈：${summary.base}；题数：${results.length}（其中有对照且成功 ${grounded.length} 题）`,
  `- 指标（有对照题）：首条证据 ${fmtMs(summary.metrics.evidenceMedian)} / P95 ${fmtMs(summary.metrics.evidenceP95)}；首段 ${fmtMs(summary.metrics.firstAnswerMedian)} / P95 ${fmtMs(summary.metrics.firstAnswerP95)}；完整回答 ${fmtMs(summary.metrics.totalMedian)} / P95 ${fmtMs(summary.metrics.totalP95)}；失败 ${summary.metrics.failures}`,
  `- 拒答探针：${JSON.stringify(summary.metrics.abstentionProbe)}`,
  `- 全部回答带「AI 模拟/非本人回复」标识：${summary.metrics.aiSimulatedBanners}`,
  `- 用量（ai_attempts）：${JSON.stringify(summary.usage)}`,
  "",
  "| 题目 | 首证 | 首段 | 完整 | 引用 | 证据数 | 结果 |",
  "|---|---|---|---|---|---|---|",
  ...results.map((r) => `| ${r.id} | ${fmtMs(r.firstEvidenceMs)} | ${fmtMs(r.firstAnswerMs)} | ${fmtMs(r.totalMs)} | ${r.citations} | ${r.evidenceCount} | ${r.ok ? (r.abstained ? "拒答/说明缺口" : "回答") : "失败 " + r.failure} |`),
].join("\n");
if (!reportOnly) fs.writeFileSync(path.join(OUT, "baseline-report.md"), md);
console.log("\n" + md);
