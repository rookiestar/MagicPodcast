#!/usr/bin/env node
// 转写健壮性专项（#666-#677）基线驱动器。
//
// 对 scenario JSON 中的每个样本：隔离库播种 → 单独发起加工 → 等待终态 →
// 汇集证据（运行状态/事件、音频资产、成果切换、下载计数、飞书操作计数）
// → 与 expectOld 对照。结果写入 <home>/results/。只操作隔离环境。
//
// 用法：node run-baseline.mjs --worktree <wt> --home <home> --scenarios <json>
//        [--filter <名称子串>] [--api http://127.0.0.1:18200]
import { execFileSync, spawnSync } from "node:child_process";
import { readFileSync, writeFileSync, mkdirSync, rmSync, existsSync, appendFileSync, statSync, openSync, readSync, closeSync, unlinkSync, chmodSync, readdirSync } from "node:fs";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import crypto from "node:crypto";

function parseArgs(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i++) {
    if (argv[i]?.startsWith("--")) out[argv[i].slice(2)] = argv[i + 1];
  }
  return out;
}
const args = parseArgs(process.argv.slice(2));
const worktree = path.resolve(args.worktree);
const home = path.resolve(args.home);
const api = args.api ?? "http://127.0.0.1:18200";
const AUDIO_BASE = args.audio ?? "http://127.0.0.1:18740";
const db = path.resolve(args.db ?? path.join(home, "dbs", "baseline.sqlite"));
const scenariosPath = path.resolve(args.scenarios);
const resultsDir = path.join(home, "results");
mkdirSync(resultsDir, { recursive: true });

const allScenarios = JSON.parse(readFileSync(scenariosPath, "utf8"));
const scenarios = args.filter
  ? allScenarios.filter((s) => s.name.includes(args.filter))
  : allScenarios;
if (scenarios.length === 0) { console.error("没有匹配的场景"); process.exit(1); }

const transcriptsDir = path.join(worktree, "scripts", "transcription666", "testdata", "transcripts");
const fixturesDir = path.join(home, "fixtures");
const stubHome = path.join(home, "lark-stub-home");
const stackSh = path.join(worktree, "scripts", "transcription666", "stack666.sh");

function sh(cmd, opts = {}) {
  return execFileSync("bash", ["-c", cmd], { encoding: "utf8", ...opts });
}
function sql(dbPath, statement, attempt = 0) {
  // .timeout 必须是独立参数：与 SQL 拼在一个参数里会被当成 dot-command 的
  // 参数整体吞掉，INSERT 静默不执行（exit 0 但无行）。
  const r = spawnSync("sqlite3", [dbPath, ".timeout 10000", statement],
    { encoding: "utf8", maxBuffer: 512 * 1024 * 1024 });
  if (r.status !== 0 && attempt < 5) {
    // 后端持锁时写入可能 SQLITE_BUSY：退避重试。
    return sql(dbPath, statement, attempt + 1);
  }
  if (r.status !== 0) {
    throw new Error(`sqlite3 写入失败(status=${r.status}): ${r.stderr || r.error || "无输出"}`);
  }
  return r;
}
function sqlJson(dbPath, statement) {
  return spawnSync("sqlite3", [dbPath, "-json", statement], { encoding: "utf8", maxBuffer: 512 * 1024 * 1024 });
}
function sqlValue(v) {
  if (v === null || v === undefined) return "NULL";
  if (typeof v === "number") return String(v);
  return `'${String(v).replace(/'/g, "''")}'`;
}
async function apiCall(method, urlPath, body) {
  let res;
  try {
    res = await fetch(`${api}/api/v1${urlPath}`, {
      method,
      headers: { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch (err) {
    // 重启窗口内的连接失败：返回可识别的占位，轮询循环会继续等待。
    return { status: 0, ok: false, json: null, text: `network-error: ${err.message}` };
  }
  const text = await res.text();
  let json = null;
  try { json = JSON.parse(text); } catch { /* 保留原文 */ }
  const unwrapped = json && typeof json === "object" && "data" in json ? json.data : json;
  return { status: res.status, ok: res.ok, json: unwrapped, text };
}
async function poll(fn, { timeoutMs = 180000, intervalMs = 500, label = "" } = {}) {
  const deadline = Date.now() + timeoutMs;
  let last = null;
  while (Date.now() < deadline) {
    last = await fn();
    if (last?.done) return last;
    await sleep(intervalMs);
  }
  throw new Error(`poll 超时：${label}`);
}
const TERMINAL = new Set(["completed", "failed", "cancelled"]);
function runIsTerminal(run) { return TERMINAL.has(run?.status); }

// ---- 计数器复位与读取 -------------------------------------------------

async function resetCounters() {
  await fetch(`${AUDIO_BASE}/admin/reset`, { method: "POST" }).catch(() => {});
  for (const f of ["lark-stub.jsonl"]) {
    const p = path.join(home, "logs", f);
    try { rmSync(p, { force: true }); } catch {}
  }
  for (const f of ["state.json"]) {
    try { rmSync(path.join(stubHome, f), { force: true }); } catch {}
  }
}
function readJsonl(p) {
  if (!existsSync(p)) return [];
  return readFileSync(p, "utf8").split("\n").filter(Boolean)
    .map((line) => { try { return JSON.parse(line); } catch { return { raw: line }; } });
}
function classifyLark(entry) {
  const argv = entry.argv ?? [];
  const joined = argv.join(" ");
  const table = [
    ["auth", "auth"],
    ["drive +upload", "driveUpload"],
    ["drive files", "driveList"],
    ["drive +download", "driveDownload"],
    ["minutes +upload", "minutesCreate"],
    ["minutes +detail", "minutesDetail"],
    ["minutes minutes get", "minutesGet"],
    ["note +detail", "noteDetail"],
    ["docs +fetch", "docsFetch"],
    ["whiteboard", "whiteboard"],
    ["image", "imagePreview"],
  ];
  for (const [needle, op] of table) {
    if (joined.includes(needle)) return { op, isWrite: ["driveUpload", "minutesCreate", "driveDownload"].includes(op) };
  }
  return { op: `unknown:${joined.slice(0, 40)}`, isWrite: false };
}
function larkCounts() {
  const entries = readJsonl(path.join(home, "logs", "lark-stub.jsonl"));
  const counts = {};
  const writes = [];
  for (const e of entries) {
    const { op, isWrite } = classifyLark(e);
    counts[op] = (counts[op] ?? 0) + 1;
    if (isWrite) writes.push(e);
  }
  return { entries, counts, writes };
}
async function audioStats() {
  try {
    const res = await fetch(`${AUDIO_BASE}/admin/stats`);
    const s = await res.json();
    return {
      requests: s.requests ?? 0,
      served: s.served ?? 0,
      redirects: s.redirects ?? 0,
    };
  } catch { return { requests: 0, served: 0, redirects: 0 }; }
}
function stubState() {
  const p = path.join(stubHome, "state.json");
  if (!existsSync(p)) return { uploads: [], minutes: [] };
  try {
    const s = JSON.parse(readFileSync(p, "utf8"));
    return {
      uploads: s.uploads ?? s.driveFiles ?? s.files ?? [],
      minutes: s.minutes ?? [],
    };
  } catch { return { uploads: [], minutes: [] }; }
}
function dbRows(dbPath, statement) {
  const r = sqlJson(dbPath, statement);
  if (r.status !== 0) return [];
  try { return JSON.parse(r.stdout || "[]"); } catch { return []; }
}
function episodeEvidence(episodeId) {
  const runs = dbRows(db, `SELECT id, status, current_step, error_code, error_retryable, trigger_source,
      attempt_count, previous_run_id, processing_key, audio_digest, started_at, finished_at
    FROM episode_processing_runs WHERE episode_id = ${episodeId} ORDER BY id`);
  const assets = dbRows(db, `SELECT id, status, relative_path, sha256, size_bytes, duration_seconds,
      media_type, extension, error_code, source_digest
    FROM episode_audio_assets WHERE episode_id = ${episodeId} ORDER BY id`);
  const artifacts = dbRows(db, `SELECT id, run_id, pipeline_version, transcript_sha256, is_current, created_at
    FROM episode_artifact_sets WHERE episode_id = ${episodeId} ORDER BY id`);
  return { runs, assets, artifacts };
}

// ---- 播种与准备 -------------------------------------------------------

function seedAll() {
  const entries = scenarios.map((s, i) => ({
    name: s.name, url: s.url, declaredDuration: s.declaredDuration ?? 0,
    enclosureType: s.enclosureType ?? "", queue: s.queue ?? "focus",
  }));
  const tmp = path.join(home, "seed.json");
  writeFileSync(tmp, JSON.stringify(entries));
  const out = sh(`node "${path.join(worktree, "scripts", "transcription666", "seed-episodes.mjs")}" --db "${db}" --scenario "${tmp}"`);
  const seeded = JSON.parse(out);
  const byName = new Map();
  for (const e of seeded.episodes) byName.set(e.name, e.episodeId);
  return byName;
}

function prepareHook(hook, episodeId, scenario) {
  if (hook === "badcache") {
    // 预置「校验一致但无法解码」的坏缓存：内容=随机字节，登记的 sha256 与之一致。
    const src = path.join(worktree, "scripts", "transcription666", "testdata", "audio", "random-bytes.mp3");
    const dir = path.join(home, "audio", "episodes", String(episodeId));
    mkdirSync(dir, { recursive: true });
    const rel = `episodes/${episodeId}/asset-${episodeId}-badcache0badcache0.mp3`;
    const dest = path.join(home, "audio", rel);
    const content = readFileSync(src);
    writeFileSync(dest, content);
    chmodSync(dest, 0o600);
    const sha = spawnSync("shasum", ["-a", "256", dest], { encoding: "utf8" }).stdout.split(" ")[0];
    const sourceDigest = spawnSync("shasum", ["-a", "256"], {
      input: (scenario.url.replace(/#.*$/, "")).trim(), encoding: "utf8",
    }).stdout.split(" ")[0];
    const now = new Date().toISOString().replace("T", " ").replace("Z", "+00:00");
    sql(db, `INSERT OR REPLACE INTO episode_audio_assets (episode_id, source_digest, status, relative_path,
        sha256, size_bytes, duration_seconds, media_type, extension, error_code, claim_token,
        queued_at, created_at, updated_at)
      VALUES (${episodeId}, ${sqlValue(sourceDigest)}, 'ready', ${sqlValue(rel)}, ${sqlValue(sha)},
        ${content.length}, 30, 'audio/mpeg', 'mp3', '', '', ${sqlValue(now)}, ${sqlValue(now)}, ${sqlValue(now)})`);
    return { seededSha: sha, sizeBytes: content.length };
  }
  if (hook === "readyaudio") {
    // 定时入口：预先就位的托管音频（fixture 直接拷入并登记）。
    const fixtureName = new URL(scenario.url).pathname.split("/").pop().replace(/^noext-/, "");
    let src = path.join(fixturesDir, fixtureName);
    if (!existsSync(src)) src = path.join(worktree, "scripts", "transcription666", "testdata", "audio", fixtureName);
    const ext = path.extname(fixtureName).slice(1) || "mp3";
    const mediaType = ext === "m4a" ? "audio/mp4" : "audio/mpeg";
    const dir = path.join(home, "audio", "episodes", String(episodeId));
    mkdirSync(dir, { recursive: true });
    const rel = `episodes/${episodeId}/asset-${episodeId}-readyaudio0readyaudi0.${ext}`;
    const dest = path.join(home, "audio", rel);
    const content = readFileSync(src);
    writeFileSync(dest, content);
    chmodSync(dest, 0o600);
    const sha = spawnSync("shasum", ["-a", "256", dest], { encoding: "utf8" }).stdout.split(" ")[0];
    const sourceDigest = spawnSync("shasum", ["-a", "256"], {
      input: (scenario.url.replace(/#.*$/, "")).trim(), encoding: "utf8",
    }).stdout.split(" ")[0];
    const now = new Date().toISOString().replace("T", " ").replace("Z", "+00:00");
    sql(db, `INSERT OR REPLACE INTO episode_audio_assets (episode_id, source_digest, status, relative_path,
        sha256, size_bytes, duration_seconds, media_type, extension, error_code, claim_token,
        queued_at, created_at, updated_at)
      VALUES (${episodeId}, ${sqlValue(sourceDigest)}, 'ready', ${sqlValue(rel)}, ${sqlValue(sha)},
        ${content.length}, ${scenario.declaredDuration ?? 0}, ${sqlValue(mediaType)}, ${sqlValue(ext)}, '', '',
        ${sqlValue(now)}, ${sqlValue(now)}, ${sqlValue(now)})`);
    return { readyAsset: rel };
  }
  return null;
}

function setStubTranscript(scenario) {
  const name = scenario.transcript ?? "r6-standard.txt";
  const src = path.join(transcriptsDir, name);
  const dest = path.join(stubHome, "transcript.txt");
  if (existsSync(src)) {
    writeFileSync(dest, readFileSync(src));
  } else {
    rmSync(dest, { force: true });
  }
  const scenarioFile = path.join(stubHome, "scenario.json");
  if (scenario.stubScenario) {
    const spec = { ...scenario.stubScenario };
    if (typeof spec.transcriptFile === "string" && spec.transcriptFile.startsWith("testdata:")) {
      spec.transcriptFile = path.join(transcriptsDir, spec.transcriptFile.slice("testdata:".length));
    }
    if (spec.transcriptFile === undefined) spec.transcriptFile = dest;
    writeFileSync(scenarioFile, JSON.stringify(spec));
  } else {
    rmSync(scenarioFile, { force: true });
  }
}

// ---- 动作实现 ---------------------------------------------------------

async function startRun(episodeId, force = false) {
  const res = await apiCall("POST", `/episodes/${episodeId}/processing-runs`, { force });
  if (!res.ok) {
    // 入队即拒（如无后缀/未支持格式）是合法结果，不算驱动错误。
    const err = new Error(`start 失败 HTTP ${res.status}: ${res.text.slice(0, 300)}`);
    err.enqueueRejected = true;
    err.enqueueStatus = res.status;
    err.enqueueCode = res.json?.error?.code ?? res.json?.code ?? null;
    throw err;
  }
  return res.json;
}
async function getRun(runId) {
  const res = await apiCall("GET", `/processing-runs/${runId}`);
  if (res.status === 0) return { run: { status: "polling-network-error" } };
  if (!res.ok) throw new Error(`get run HTTP ${res.status}`);
  return res.json;
}
async function waitTerminal(runId, label, timeoutMs = 180000) {
  return poll(async () => {
    const detail = await getRun(runId);
    if (runIsTerminal(detail.run)) return { done: true, detail };
    return { done: false };
  }, { timeoutMs, label: `run ${runId} ${label}` });
}
async function cancelRun(runId) {
  const res = await apiCall("POST", `/processing-runs/${runId}/cancel`, {});
  return { status: res.status, ok: res.ok, json: res.json };
}
async function retryRun(runId, body = {}) {
  const res = await apiCall("POST", `/processing-runs/${runId}/retry`, body);
  return { status: res.status, ok: res.ok, json: res.json, text: res.text };
}
function restartBackend() {
  sh(`"${stackSh}" restart-backend "${home}"`, { stdio: "pipe" });
}

// backdateCheckpointCoreReady 把指定运行转写步骤检查点的 CoreReadyAt 回拨
// N 分钟（重算 state_hash，保持完整性校验一致）。用于加速建模「固定 30
// 分钟等待窗口」的超时行为——窗口本身仍按真实时钟走完剩余部分。
function backdateCheckpointCoreReady(runId, minutesAgo) {
  const rows = dbRows(db, `SELECT id, state_json FROM processing_checkpoints
    WHERE run_id = ${runId} AND step = 'transcription' ORDER BY id DESC LIMIT 1`);
  if (!rows[0]) throw new Error("未找到转写检查点");
  const state = JSON.parse(rows[0].state_json);
  // Go 侧 json tag 为 snake_case；用错误的大小写会被 DisallowUnknownFields 拒绝。
  const backdated = new Date(Date.now() - minutesAgo * 60000)
    .toISOString();
  state.core_ready_at = backdated;
  state.enrichment_deadline_at = new Date(Date.now() + (30 - minutesAgo) * 60000)
    .toISOString();
  const encoded = JSON.stringify(state);
  const hash = crypto.createHash("sha256").update(encoded).digest("hex");
  const escaped = encoded.replace(/'/g, "''");
  sql(db, `UPDATE processing_checkpoints SET state_json = '${escaped}',
      state_hash = '${hash}' WHERE id = ${rows[0].id}`);
  return { id: rows[0].id };
}

async function runScenario(sc, episodeId) {
  const evidence = { scenario: sc.name, action: sc.action, episodeId, phases: [] };
  try {
    return await runScenarioInner(sc, episodeId, evidence);
  } catch (err) {
    evidence.driverError = String(err.message ?? err);
    return evidence;
  }
}

async function runScenarioInner(sc, episodeId, evidence) {
  const phase = async (name, fn) => {
    const t0 = Date.now();
    try {
      const out = await fn();
      evidence.phases.push({ name, ok: true, ms: Date.now() - t0, ...out });
    } catch (err) {
      evidence.phases.push({ name, ok: false, ms: Date.now() - t0, error: String(err.message ?? err) });
      throw err;
    }
  };

  const collect = async (extra = {}) => {
    const stats = await audioStats();
    const transfers = readJsonl(path.join(home, "logs", "audio-server.jsonl"))
      .filter((e) => ["served", "truncated", "destroyed"].includes(e.outcome)).length;
    let tempFiles = null;
    const episodeAudioDir = path.join(home, "audio", "episodes", String(episodeId));
    if (existsSync(episodeAudioDir)) {
      tempFiles = readdirSync(episodeAudioDir).filter((f) => f.startsWith(".asset-")).length;
    }
    let transcriptSpeakers = null;
    const evidence = episodeEvidence(episodeId);
    const currentArtifact = evidence.artifacts.find((a) => a.is_current);
    if (currentArtifact) {
      try {
        const res = await apiCall("GET", `/artifact-sets/${currentArtifact.id}/transcript`);
        const payload = res.json ?? {};
        const segments = payload.segments ?? payload.timeline?.segments ?? [];
        transcriptSpeakers = segments.map((seg) => seg.speaker);
      } catch { transcriptSpeakers = null; }
    }
    return {
      ...evidence,
      ...stats,
      transfers,
      downloads: transfers,
      tempFiles,
      transcriptSpeakers,
      lark: larkCounts().counts,
      larkWrites: larkCounts().writes.length,
      stubState: stubState(),
      ...extra,
    };
  };

  switch (sc.action) {
    case "start": {
      try {
        await phase("start", async () => {
          const r = await startRun(episodeId, sc.force === true);
          return { runId: r.run?.id ?? r.id ?? r.run_id ?? null, raw: r };
        });
      } catch (err) {
        if (!err.enqueueRejected) throw err;
        evidence.enqueueRejected = { status: err.enqueueStatus, code: err.enqueueCode };
        evidence.final = await collect({ runs: [], assets: [], artifacts: [] });
        break;
      }
      const startPhase = evidence.phases.at(-1);
      const runId = startPhase.runId;
      await phase("terminal", async () => {
        const { detail } = await waitTerminal(runId, sc.name,
          sc.longRunning ? 900000 : 180000);
        return { status: detail.run.status, errorCode: detail.run.error_code };
      });
      evidence.final = await collect();
      break;
    }
    case "start-then-retry": {
      let runId;
      await phase("start", async () => {
        const r = await startRun(episodeId);
        runId = r.run?.id ?? r.id ?? r.run_id;
        return { runId };
      });
      await phase("first-terminal", async () => {
        const { detail } = await waitTerminal(runId, "first");
        evidence.first = { status: detail.run.status, errorCode: detail.run.error_code };
        return evidence.first;
      });
      await phase("retry", async () => {
        const r = await retryRun(runId);
        if (!r.ok) throw new Error(`retry 失败 HTTP ${r.status}: ${r.text.slice(0, 200)}`);
        return { newRunId: r.json?.run?.id ?? r.json?.id };
      });
      const newRunId = evidence.phases.at(-1).newRunId;
      await phase("retry-terminal", async () => {
        const { detail } = await waitTerminal(newRunId, "retry");
        return { status: detail.run.status, errorCode: detail.run.error_code };
      });
      evidence.final = await collect({ newRunId });
      break;
    }
    case "cancel-when-waiting": {
      let runId;
      await phase("start", async () => {
        const r = await startRun(episodeId);
        runId = r.run?.id ?? r.id ?? r.run_id;
        return { runId };
      });
      await phase("wait-for-waiting", async () => {
        await poll(async () => {
          const detail = await getRun(runId);
          if (detail.run.status === "waiting_external" ||
              detail.run.current_step === "minutes_enrichment") return { done: true, detail };
          if (runIsTerminal(detail.run)) return { done: true, detail };
          return { done: false };
        }, { timeoutMs: 60000, label: "waiting_external" });
        return {};
      });
      const beforeCancelWrites = larkCounts().writes.length;
      const cancelTs = Date.now();
      await phase("cancel", async () => {
        const r = await cancelRun(runId);
        if (!r.ok) throw new Error(`cancel HTTP ${r.status}`);
        return { cancelStatus: r.status };
      });
      await phase("terminal", async () => {
        const { detail } = await waitTerminal(runId, "cancel");
        return { status: detail.run.status };
      });
      const after = larkCounts().writes.filter((w) => new Date(w.ts).getTime() > cancelTs);
      evidence.final = await collect({ writesBeforeCancel: beforeCancelWrites, writesAfterCancel: after.length });
      break;
    }
    case "cancel-when-downloading": {
      let runId;
      await phase("start", async () => {
        const r = await startRun(episodeId);
        runId = r.run?.id ?? r.id ?? r.run_id;
        return { runId };
      });
      // 慢速下载（4KB/s × 236KB ≈ 58s 窗口）。运行在音频就绪前保持 queued，
      // 因此以「音频资产进入 downloading」为取消时机的信号。
      await phase("wait-for-active", async () => {
        await poll(async () => {
          const assets = dbRows(db, `SELECT status FROM episode_audio_assets
            WHERE episode_id = ${episodeId} ORDER BY id DESC LIMIT 1`);
          if (assets[0]?.status === "downloading") return { done: true };
          const detail = await getRun(runId);
          if (runIsTerminal(detail.run)) return { done: true, detail };
          return { done: false };
        }, { timeoutMs: 45000, label: "asset downloading" });
        return {};
      });
      const cancelTs = Date.now();
      await phase("cancel", async () => { await cancelRun(runId); return {}; });
      await phase("terminal", async () => {
        const { detail } = await waitTerminal(runId, "cancel-download", 120000);
        return { status: detail.run.status };
      });
      evidence.final = await collect({ writesAfterCancel:
        larkCounts().writes.filter((w) => new Date(w.ts).getTime() > cancelTs).length });
      break;
    }
    case "cancel-while-writing":
    case "restart-when-transcribing": {
      let runId;
      await phase("start", async () => {
        const r = await startRun(episodeId);
        runId = r.run?.id ?? r.id ?? r.run_id;
        return { runId };
      });
      await phase("wait-for-write-attempt", async () => {
        await poll(async () => {
          const lark = larkCounts();
          if (lark.counts.driveUpload > 0) return { done: true };
          const detail = await getRun(runId);
          if (runIsTerminal(detail.run)) return { done: true };
          return { done: false };
        // 全量套件下前置场景可能拖慢下载（如慢速流残留），窗口放宽到 180s；
        // 运行终态会提前退出，不影响快速路径。
        }, { timeoutMs: 180000, label: "drive+upload visible" });
        return {};
      });
      if (sc.action === "cancel-while-writing") {
        await phase("cancel", async () => {
          const r = await cancelRun(runId);
          return { cancelStatus: r.status, cancelOk: r.ok };
        });
        await phase("terminal", async () => {
          const { detail } = await waitTerminal(runId, "cancel-writing", 120000);
          return { status: detail.run.status };
        });
        evidence.final = await collect({ stubStateAfter: stubState() });
      } else {
        await phase("restart", async () => { restartBackend(); return {}; });
        await phase("terminal-after-restart", async () => {
          const { detail } = await waitTerminal(runId, "restart", 300000);
          return { status: detail.run.status, errorCode: detail.run.error_code };
        });
        evidence.final = await collect();
      }
      break;
    }
    case "scheduled": {
      if (sc.prepare) {
        await phase("prepare", async () => prepareHook(sc.prepare, episodeId, sc));
      }
      await phase("arm-cron", async () => {
        const fire = new Date(Date.now() + 90000);
        // config 的 schedule.timezone 为 Asia/Shanghai：按该时区计算触发秒/分/时。
        const parts = new Intl.DateTimeFormat("en-GB", {
          timeZone: "Asia/Shanghai", hour12: false, hourCycle: "h23",
          second: "2-digit", minute: "2-digit", hour: "2-digit",
        }).formatToParts(fire);
        const get = (t) => parts.find((p) => p.type === t)?.value ?? "0";
        const cron = `${get("second")} ${get("minute")} ${get("hour")} * * *`;
        const configPath = path.join(home, "config.yaml");
        let status = null;
        for (let attempt = 0; attempt < 3; attempt++) {
          let config = readFileSync(configPath, "utf8")
            .replace(/cron: ".*"/, `cron: "${cron}"`);
          // 钉住本场景单集：全量套件下其他 Focus 单集会先被调度选中。
          // 幂等：先清掉既有 episode_id 行再插入，重试不产生重复键（重复键会让
          // YAML 解析 FATAL、后端起不来，后续场景全部 network-error）。
          config = config
            .replace(/\n    episode_id: \d+/g, "")
            .replace(
              /(processing:[\s\S]*?schedule:[\s\S]*?batch_size: \d+)/,
              `$1\n    episode_id: ${episodeId}`,
            );
          writeFileSync(configPath, config);
          restartBackend();
          // 重启后核对 armed 状态；不一致（如重启失败仍连旧进程）则重试。
          const res = await apiCall("GET", "/processing-schedule");
          status = res.json ?? {};
          if (status?.cron === cron && status?.next_run_at) break;
          await sleep(2000);
        }
        if (status?.cron !== cron) {
          throw new Error(`armed status mismatch: ${JSON.stringify(status)}`);
        }
        return { cron, nextRunAt: status.next_run_at };
      });
      await phase("wait-scheduled-run", async () => {
        const { detail } = await poll(async () => {
          const res = await apiCall("GET", `/episodes/${episodeId}/processing-runs`);
          const runs = res.json?.runs ?? res.json ?? [];
          const scheduled = (Array.isArray(runs) ? runs : []).find((r) => r.trigger_source === "scheduled");
          if (scheduled) {
            if (runIsTerminal(scheduled)) return { done: true, detail: { run: scheduled } };
          }
          return { done: false };
        }, { timeoutMs: 200000, label: "scheduled run" });
        return { status: detail.run.status, errorCode: detail.run.error_code };
      });
      evidence.final = await collect();
      // 取消钉住（下次 restart 恢复全量候选行为）；清所有 episode_id 行。
      const configPathCleanup = path.join(home, "config.yaml");
      const cleaned = readFileSync(configPathCleanup, "utf8")
        .replace(/\n    episode_id: \d+/g, "");
      writeFileSync(configPathCleanup, cleaned);
      break;
    }
    case "url-change": {
      let firstRunId;
      await phase("first-run", async () => {
        const r = await startRun(episodeId);
        firstRunId = r.run?.id ?? r.id ?? r.run_id;
        const { detail } = await waitTerminal(firstRunId, "first");
        return { status: detail.run.status };
      });
      evidence.mid = await collect();
      await phase("mutate-url", async () => {
        sql(db, `UPDATE episodes SET medium_url = ${sqlValue(sc.urlAfter)},
            duration = ${sc.declaredDurationAfter ?? sc.declaredDuration} WHERE id = ${episodeId}`);
        const row = dbRows(db, `SELECT medium_url, duration FROM episodes WHERE id = ${episodeId}`);
        if (!row[0]?.medium_url?.includes("via=")) throw new Error("换址未生效");
        return { url: row[0].medium_url };
      });
      await resetCounters();
      await phase("second-run", async () => {
        const r = await startRun(episodeId);
        const secondRunId = r.run?.id ?? r.id ?? r.run_id;
        const { detail } = await waitTerminal(secondRunId, "second");
        return { status: detail.run.status, secondRunId };
      });
      evidence.final = await collect();
      break;
    }
    case "badcache": {
      await phase("prepare", async () => prepareHook("badcache", episodeId, sc));
      let runId;
      await phase("start", async () => {
        const r = await startRun(episodeId);
        runId = r.run?.id ?? r.id ?? r.run_id;
        const { detail } = await waitTerminal(runId, "first");
        evidence.first = { status: detail.run.status, errorCode: detail.run.error_code };
        return evidence.first;
      });
      await phase("retry", async () => {
        const r = await retryRun(runId);
        if (!r.ok) {
          // 重试被拒（如 PROCESSING_RETRY_UNSAFE）本身是证据，不算驱动错误。
          return { retryBlocked: r.status, retryCode: r.json?.error?.code ?? null };
        }
        const newRunId = r.json?.run?.id ?? r.json?.id;
        const { detail } = await waitTerminal(newRunId, "retry");
        return { status: detail.run.status, errorCode: detail.run.error_code, newRunId };
      });
      evidence.final = await collect();
      break;
    }
    case "good-then-bad-template": {
      // #675：先成功一次（成果 v1）→ 换未知模板排版再发起（force）→
      // 失败保留 v1（is_current 不变、内容可读）→ 首次失败不展示草稿。
      let firstRunId;
      await phase("first-run-good", async () => {
        const r = await startRun(episodeId);
        firstRunId = r.run?.id ?? r.id ?? r.run_id;
        const { detail } = await waitTerminal(firstRunId, "good");
        if (detail.run.status !== "completed") {
          throw new Error(`首次运行未完成：${detail.run.status}/${detail.run.error_code}`);
        }
        return { status: detail.run.status };
      });
      evidence.mid = await collect();
      const goodArtifactId = evidence.mid?.artifacts?.find((a) => a.is_current)?.id ?? null;
      await phase("switch-to-bad-template", async () => {
        // 覆盖 stub 场景：无法解析的非空目标区块 → minutes_section_unparsed。
        writeFileSync(path.join(stubHome, "scenario.json"), JSON.stringify({
          transcriptFile: path.join(stubHome, "transcript.txt"),
          noteDocument: "<h1>总结</h1><p>总结内容。</p><h1>关键决策</h1>裸文本没有可解析结构<h1>金句时刻</h1>自由引句<h1>相关链接</h1>",
        }));
        return {};
      });
      await resetCounters();
      let secondRunId;
      await phase("second-run-bad", async () => {
        const r = await startRun(episodeId, true);
        secondRunId = r.run?.id ?? r.id ?? r.run_id;
        const { detail } = await waitTerminal(secondRunId, "bad template");
        return { status: detail.run.status, errorCode: detail.run.error_code };
      });
      evidence.final = await collect({ goodArtifactId, secondRunId });
      break;
    }
    case "enrichment-timeout": {
      // ADR 0009 验收（#675）：核心就绪 → 等待窗口 → 第 29 分钟重启 →
      // 截止时间不延长 → 超时失败。窗口剩余部分按真实时钟走完（加速建模：
      // 起点回拨 29 分钟，剩余 ~1 分钟真实等待）。
      let runId;
      await phase("start", async () => {
        const r = await startRun(episodeId);
        runId = r.run?.id ?? r.id ?? r.run_id;
        return { runId };
      });
      await phase("wait-for-waiting", async () => {
        await poll(async () => {
          const detail = await getRun(runId);
          if (detail.run.status === "waiting_external") return { done: true, detail };
          if (runIsTerminal(detail.run)) return { done: true, detail };
          return { done: false };
        }, { timeoutMs: 90000, label: "waiting_external" });
        return {};
      });
      await phase("backdate-29min", async () => {
        const out = backdateCheckpointCoreReady(runId, 29);
        return out;
      });
      await phase("restart-no-extend", async () => {
        restartBackend();
        // 重启后核对：检查点校验一致、截止时间未被重置（由后续超时行为证明）。
        const detail = await getRun(runId);
        return { status: detail.run.status };
      });
      await phase("wait-timeout", async () => {
        const { detail } = await waitTerminal(runId, "enrichment timeout", 300000);
        return { status: detail.run.status, errorCode: detail.run.error_code };
      });
      evidence.final = await collect();
      break;
    }
    case "resync-after-parse-failure":
    case "resync-after-failure": {
      let runId;
      await phase("start", async () => {
        const r = await startRun(episodeId);
        runId = r.run?.id ?? r.id ?? r.run_id;
        const { detail } = await waitTerminal(runId, "first");
        evidence.first = { status: detail.run.status, errorCode: detail.run.error_code };
        return evidence.first;
      });
      await phase("clear-failure", async () => {
        rmSync(path.join(stubHome, "scenario.json"), { force: true });
        return {};
      });
      await phase("resync", async () => {
        const r = await retryRun(runId);
        if (!r.ok) throw new Error(`resync(retry) HTTP ${r.status}: ${r.text.slice(0, 300)}`);
        return { newRunId: r.json?.run?.id ?? r.json?.id };
      });
      const newRunId = evidence.phases.at(-1).newRunId;
      await phase("resync-behavior", async () => {
        // 以重同步起点为基线计增量：首跑的写操作不计入本轮判定。
        const baseline = larkCounts().counts;
        const { detail } = await poll(async () => {
          const d = await getRun(newRunId);
          const now = larkCounts().counts;
          const newUploads = (now.driveUpload ?? 0) - (baseline.driveUpload ?? 0);
          const newMinutes = (now.minutesCreate ?? 0) - (baseline.minutesCreate ?? 0);
          if (newUploads > 0 || newMinutes > 0) {
            return { done: true, detail: d, redFlag: "resync 出现了新的上传/新建" };
          }
          if (runIsTerminal(d.run) || d.run.status === "waiting_external") {
            return { done: true, detail: d };
          }
          return { done: false };
        }, { timeoutMs: 60000, label: "resync behavior" });
        return { status: detail.run.status, errorCode: detail.run.error_code,
                 redFlag: detail.redFlag ?? null };
      });
      // 给重读留出推进时间（进入 waiting_external 即证明已重读），再收尾取消。
      await phase("resync-settle", async () => {
        await poll(async () => {
          const d = await getRun(newRunId);
          if (runIsTerminal(d.run) || d.run.status === "waiting_external" ||
              d.run.current_step === "transcription") return { done: true, detail: d };
          return { done: false };
        }, { timeoutMs: 45000, label: "resync settle" });
        return {};
      });
      await phase("cleanup-cancel", async () => { await cancelRun(newRunId); return {}; });
      evidence.final = await collect();
      break;
    }
    default:
      throw new Error(`未知动作：${sc.action}`);
  }
  return evidence;
}

// ---- 对照 expectOld ---------------------------------------------------

function compareExpect(sc, ev) {
  // 阶段票（stage1-*.json）用 expectNew 描述修复后预期；基线样本用 expectOld。
  const exp = sc.expectNew ?? sc.expectOld ?? {};
  const actual = {};
  // resync 场景的核心断言是「首次失败 + 重同步零新增写入」：
  // 终态/错误码对照 first run，而非被清理取消的 resync run。
  const useFirst = sc.action === "resync-after-failure" ||
    sc.action === "resync-after-parse-failure";
  const lastRun = ev.final?.runs?.at(-1) ?? {};
  const refRuns = useFirst ? [] : ev.final?.runs;
  actual.terminal = refRuns?.length ? lastRun.status : (ev.first?.status ?? null);
  actual.errorCode = refRuns?.length ? lastRun.error_code : (ev.first?.errorCode ?? null);
  actual.downloads = ev.final?.downloads ?? 0;
  actual.feishuUploads = (ev.final?.lark?.driveUpload ?? 0);
  actual.minutesCreated = (ev.final?.lark?.minutesCreate ?? 0);
  actual.artifactSwitches = ev.final?.artifacts?.length ?? 0;
  actual.trigger = lastRun.trigger_source ?? null;
  const checks = [];
  const check = (name, expected, pass, actualValue) =>
    checks.push({ name, expected, actual: actualValue, pass: !!pass });
  if (exp.enqueueRejected !== undefined) {
    const rej = ev.enqueueRejected ?? null;
    check("enqueueRejected", exp.enqueueRejected, !!rej === exp.enqueueRejected, rej?.code ?? null);
  }

  if (exp.terminal !== undefined && typeof exp.terminal === "string" && !exp.terminal.includes("-or-")) {
    check("terminal", exp.terminal, actual.terminal === exp.terminal, actual.terminal);
  } else if (exp.terminalAfterRestart !== undefined) {
    check("terminalAfterRestart", exp.terminalAfterRestart,
      ev.final?.runs?.length > 0, actual.terminal);
  }
  if (exp.errorCode !== undefined && ev.enqueueRejected) {
    const code = (ev.enqueueRejected.code ?? "").toLowerCase();
    check("enqueueErrorCode", exp.errorCode, code === exp.errorCode.toLowerCase(), ev.enqueueRejected.code);
  } else if (exp.errorCode !== undefined) {
    check("errorCode", exp.errorCode, actual.errorCode === exp.errorCode, actual.errorCode);
  }
  if (exp.downloads !== undefined) check("downloads", exp.downloads, actual.downloads === exp.downloads, actual.downloads);
  if (exp.downloadsAtLeast !== undefined) check("downloadsAtLeast", exp.downloadsAtLeast, actual.downloads >= exp.downloadsAtLeast, actual.downloads);
  if (exp.downloadsTotal !== undefined) {
    const total = actual.downloads + (ev.mid?.downloads ?? 0);
    check("downloadsTotal", exp.downloadsTotal, total === exp.downloadsTotal, total);
  }
  if (exp.feishuUploads !== undefined) check("feishuUploads", exp.feishuUploads, actual.feishuUploads === exp.feishuUploads, actual.feishuUploads);
  if (exp.feishuUploadsTotal !== undefined) {
    const total = actual.feishuUploads + (ev.mid?.lark?.driveUpload ?? 0);
    check("feishuUploadsTotal", exp.feishuUploadsTotal, total === exp.feishuUploadsTotal, total);
  }
  if (exp.feishuUploadsAtMost !== undefined) check("feishuUploadsAtMost", exp.feishuUploadsAtMost, actual.feishuUploads <= exp.feishuUploadsAtMost, actual.feishuUploads);
  if (exp.minutesCreated !== undefined) check("minutesCreated", exp.minutesCreated, actual.minutesCreated === exp.minutesCreated, actual.minutesCreated);
  if (exp.minutesCreatedTotal !== undefined) check("minutesCreatedTotal", exp.minutesCreatedTotal, actual.minutesCreated === exp.minutesCreatedTotal, actual.minutesCreated);
  if (exp.artifactSwitches !== undefined) check("artifactSwitches", exp.artifactSwitches, actual.artifactSwitches === exp.artifactSwitches, actual.artifactSwitches);
  if (exp.artifactRowsTotal !== undefined) check("artifactRowsTotal", exp.artifactRowsTotal, actual.artifactSwitches === exp.artifactRowsTotal, actual.artifactSwitches);
  if (exp.artifactSwitchesAtMost !== undefined) check("artifactSwitchesAtMost", exp.artifactSwitchesAtMost, actual.artifactSwitches <= exp.artifactSwitchesAtMost, actual.artifactSwitches);
  if (exp.trigger !== undefined) check("trigger", exp.trigger, actual.trigger === exp.trigger, actual.trigger);
  if (exp.decodedDurationSeconds !== undefined) {
    const dur = ev.final?.assets?.find((a) => a.status === "ready")?.duration_seconds ?? 0;
    check("decodedDurationSeconds", `≈${exp.decodedDurationSeconds}`,
      Math.abs(dur - exp.decodedDurationSeconds) <= 1, dur);
  }
  if (exp.savedExt !== undefined) {
    const ext = ev.final?.assets?.find((a) => a.status === "ready")?.extension ?? "";
    check("savedExt", exp.savedExt, ext === exp.savedExt, ext);
  }
  if (exp.feishuWritesCompleted !== undefined) {
    const st = ev.final?.stubStateAfter ?? ev.final?.stubState ?? {};
    const wrote = (st.uploads?.length ?? 0) + (st.minutes?.length ?? 0);
    check("feishuWritesCompleted", exp.feishuWritesCompleted, wrote === exp.feishuWritesCompleted, wrote);
  }
  if (exp.feishuWritesAfterCancel !== undefined) {
    const after = ev.final?.writesAfterCancel ?? -1;
    check("feishuWritesAfterCancel", exp.feishuWritesAfterCancel, after === exp.feishuWritesAfterCancel, after);
  }
  if (sc.action === "resync-after-failure") {
    const redFlag = ev.phases?.find((p) => p.name === "resync-behavior")?.redFlag ?? null;
    check("resyncNoNewWrites", "无新增上传/新建", redFlag === null, redFlag);
  }
  if (exp.previousArtifactKept !== undefined) {
    const kept = ev.final?.artifacts?.find((a) => a.is_current);
    check("previousArtifactKept", exp.previousArtifactKept,
      !!kept && String(kept.id) === String(ev.goodArtifactId ?? kept.id),
      kept ? kept.id : null);
    if (exp.previousArtifactKept && ev.final?.transcriptSpeakers) {
      check("previousArtifactReadable", "内容可读",
        Array.isArray(ev.final.transcriptSpeakers) && ev.final.transcriptSpeakers.length > 0,
        JSON.stringify(ev.final.transcriptSpeakers ?? []));
    }
  }
  if (exp.firstErrorCode !== undefined) {
    check("firstErrorCode", exp.firstErrorCode, ev.first?.errorCode === exp.firstErrorCode,
      ev.first?.errorCode ?? null);
  }
  if (exp.transcriptSegments !== undefined) {
    const speakers = ev.final?.transcriptSpeakers;
    check("transcriptSegments", JSON.stringify(exp.transcriptSegments),
      JSON.stringify(speakers) === JSON.stringify(exp.transcriptSegments), JSON.stringify(speakers));
  }
  if (exp.tempCleaned !== undefined) {
    check("tempCleaned", "失败后无 .asset-* 临时文件残留",
      (ev.final?.tempFiles ?? 0) === 0, ev.final?.tempFiles ?? null);
  }
  if (exp.retryUploads !== undefined) {
    const uploads = ev.final?.lark?.driveUpload ?? 0;
    check("retryUploads", exp.retryUploads, uploads === exp.retryUploads, uploads);
  }
  if (exp.resyncReadsAtLeast !== undefined) {
    const reads = ev.final?.lark?.minutesDetail ?? 0;
    check("resyncReadsAtLeast", exp.resyncReadsAtLeast, reads >= exp.resyncReadsAtLeast, reads);
  }
  if (exp.retryReadsAtLeast !== undefined) {
    const reads = ev.final?.lark?.minutesDetail ?? 0;
    check("retryReadsAtLeast", exp.retryReadsAtLeast, reads >= exp.retryReadsAtLeast, reads);
  }
  const failed = checks.filter((c) => !c.pass);
  return { checks, match: failed.length === 0 };
}

// ---- 主流程 -----------------------------------------------------------

async function quiesce(label = "quiesce") {
  await poll(async () => {
    const rows = dbRows(db, `SELECT COUNT(*) AS n FROM episode_processing_runs
      WHERE status IN ('queued','running','waiting_external')`);
    if ((rows[0]?.n ?? 0) === 0) return { done: true };
    return { done: false };
  }, { timeoutMs: 240000, intervalMs: 1000, label });
}
console.log(`基线驱动：${scenarios.length} 个场景，库=${db}`);
const byName = seedAll();
const report = [];
for (const sc of scenarios) {
  const episodeId = byName.get(sc.name);
  if (!episodeId) {
    report.push({ scenario: sc.name, error: "播种缺失" });
    continue;
  }
  process.stdout.write(`\n== ${sc.name}（episode ${episodeId}）\n`);
  await quiesce(`${sc.name}: 前置静止`);
  await resetCounters();
  setStubTranscript(sc);
  let ev;
  const t0 = Date.now();
  ev = await runScenario(sc, episodeId);
  ev.expect = compareExpect(sc, ev);
  ev.ms = Date.now() - t0;
  report.push(ev);
  appendFileSync(path.join(resultsDir, "baseline-report.jsonl"), JSON.stringify(ev) + "\n");
  const mark = ev.driverError ? "DRIVER-ERROR" : ev.expect?.match ? "match" : "MISMATCH";
  process.stdout.write(`   ${mark}（${(ev.ms / 1000).toFixed(1)}s）\n`);
}
// 汇总
const summary = {
  generatedAt: new Date().toISOString(),
  version: sh(`cd "${worktree}" && git rev-parse HEAD`).trim(),
  scenarios: report.map((ev) => ({
    name: ev.scenario, episodeId: ev.episodeId, outcome: ev.driverError ? "driver-error"
      : ev.expect?.match ? "match" : "mismatch",
    terminal: ev.final?.runs?.at(-1)?.status ?? ev.first?.status ?? null,
    errorCode: ev.final?.runs?.at(-1)?.error_code ?? ev.first?.errorCode ?? null,
    downloads: ev.final?.downloads ?? 0,
    feishuUploads: ev.final?.lark?.driveUpload ?? 0,
    checks: ev.expect?.checks ?? [],
  })),
};
writeFileSync(path.join(resultsDir, "baseline-summary.json"), JSON.stringify(summary, null, 2));
const matched = summary.scenarios.filter((s) => s.outcome === "match").length;
const mismatched = summary.scenarios.filter((s) => s.outcome === "mismatch").length;
const errored = summary.scenarios.filter((s) => s.outcome === "driver-error").length;
console.log(`\n完成：match=${matched} mismatch=${mismatched} driver-error=${errored}`);
console.log(`报告：${path.join(resultsDir, "baseline-summary.json")}`);
