#!/usr/bin/env node
// 基线 54 份成果的只读登记（#666 验收标准第三项）。
//
// 对冻结快照库（VACUUM INTO 拷贝，绝不直连生产库）+ 成果根目录做只读清点：
// 每份当前成果记录：可用输入（manifest/逐字稿/纪要/时间轴哈希与文件在位）、
// 音频资产状态、缺失项清单。不补跑、不覆盖、不修改任何文件。
//
// 用法：node inventory-artifacts.mjs --snapshot <快照库> --artifact-root <根> --audio-root <根> --out <结果.json>
import { createHash } from "node:crypto";
import { spawnSync } from "node:child_process";
import { readFileSync, writeFileSync, existsSync, statSync, readdirSync } from "node:fs";
import path from "node:path";

function parseArgs(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i++) if (argv[i]?.startsWith("--")) out[argv[i].slice(2)] = argv[i + 1];
  return out;
}
const args = parseArgs(process.argv.slice(2));
const snapshot = path.resolve(args.snapshot);
const artifactRoot = path.resolve(args["artifact-root"]);
const audioRoot = path.resolve(args["audio-root"]);
const outPath = path.resolve(args.out);
for (const [k, v] of Object.entries({ snapshot, artifactRoot, audioRoot })) {
  if (!existsSync(v)) { console.error(`inventory: ${k} 不存在：${v}`); process.exit(1); }
}
function sha256(p) {
  const h = createHash("sha256");
  h.update(readFileSync(p));
  return h.digest("hex");
}
function dbRows(statement) {
  const r = spawnSync("sqlite3", [`file:${snapshot}?mode=ro`, `-json`, statement],
    { encoding: "utf8", maxBuffer: 512 * 1024 * 1024 });
  if (r.status !== 0) {
    throw new Error(`sqlite3 失败(status=${r.status}): ${r.stderr || r.error || "无输出"}`);
  }
  return JSON.parse(r.stdout || "[]");
}

const sets = dbRows(`SELECT id, run_id, episode_id, pipeline_version, root_path, manifest_path,
    manifest_sha256, transcript_sha256, notes_sha256, minutes_summary_sha256,
    transcript_timeline_sha256, audio_sha256, is_current, created_at
  FROM episode_artifact_sets ORDER BY episode_id, created_at`);
const assets = dbRows(`SELECT episode_id, status, relative_path, sha256, size_bytes, duration_seconds,
    media_type, extension, error_code FROM episode_audio_assets`);
const assetByEpisode = new Map(assets.map((a) => [a.episode_id, a]));
const episodes = dbRows(`SELECT id, title, medium_url, duration FROM episodes`);
const episodeById = new Map(episodes.map((e) => [e.id, e]));

const inventory = [];
let missingCount = 0;
for (const set of sets) {
  const missing = [];
  const info = [];
  const rel = (p) => (p.startsWith(artifactRoot) ? path.relative(artifactRoot, p) : p);

  const rootExists = set.root_path && existsSync(set.root_path);
  if (!rootExists) missing.push("成果目录缺失");
  const manifestPath = set.manifest_path && !path.isAbsolute(set.manifest_path)
    ? path.join(set.root_path ?? "", set.manifest_path)
    : set.manifest_path;
  const manifestExists = manifestPath && existsSync(manifestPath);
  if (!manifestExists) missing.push("manifest 文件缺失");
  let manifestMatches = null;
  if (manifestExists) {
    manifestMatches = sha256(manifestPath) === set.manifest_sha256;
    if (!manifestMatches) missing.push("manifest_sha256 不一致");
  }

  // 逐字稿/纪要/时间轴哈希是否有对应文件可核（manifest.files 为 {path, sha256} 数组）。
  let transcriptFile = null;
  if (manifestExists && rootExists) {
    try {
      const manifest = JSON.parse(readFileSync(manifestPath, "utf8"));
      const entries = Array.isArray(manifest.files)
        ? manifest.files.map((f) => [f.path, f])
        : Object.entries(manifest.files ?? {});
      const find = (hash) => entries.find(([, v]) => v?.sha256 === hash || v === hash);
      for (const [label, hash] of [
        ["transcript", set.transcript_sha256],
        ["minutes_summary", set.minutes_summary_sha256],
        ["transcript_timeline", set.transcript_timeline_sha256],
        ["notes", set.notes_sha256],
      ]) {
        if (!hash) { info.push(`${label} 未产出（哈希为空）`); continue; }
        const hit = find(hash);
        if (!hit) { missing.push(`${label} 哈希在 manifest 中无对应文件`); continue; }
        const p = path.join(set.root_path, hit[0]);
        if (!existsSync(p)) { missing.push(`${label} 文件缺失：${hit[0]}`); continue; }
        if (sha256(p) !== hash) { missing.push(`${label} 文件哈希不一致`); continue; }
        if (label === "transcript") transcriptFile = rel(p);
      }
    } catch (e) {
      missing.push(`manifest 解析失败：${String(e.message).slice(0, 80)}`);
    }
  }

  const asset = assetByEpisode.get(set.episode_id);
  let audioFile = null;
  if (!asset) missing.push("无音频资产行");
  else {
    if (asset.status !== "ready") missing.push(`音频资产状态 ${asset.status}`);
    const ap = asset.relative_path ? path.join(audioRoot, asset.relative_path) : null;
    if (!ap || !existsSync(ap)) missing.push("托管音频文件缺失");
    else {
      audioFile = asset.relative_path;
      if (asset.sha256 && sha256(ap) !== asset.sha256) missing.push("托管音频哈希不一致");
      // 成果绑定的音频摘要指向托管音频，不指向 manifest 内文件。
      if (set.audio_sha256 && set.audio_sha256 !== asset.sha256) {
        missing.push("成果 audio_sha256 与托管音频 sha256 不一致");
      }
    }
  }

  const episode = episodeById.get(set.episode_id);
  if (!episode) missing.push("episode 行缺失");
  else if (!episode.medium_url) missing.push("episode 无 medium_url（原始输入不可复得）");

  if (missing.length > 0) missingCount += 1;
  inventory.push({
    setId: set.id,
    episodeId: set.episode_id,
    episodeTitle: episode?.title ?? null,
    pipelineVersion: set.pipeline_version,
    isCurrent: !!set.is_current,
    createdAt: set.created_at,
    artifactDir: rel(set.root_path),
    transcriptFile,
    audioFile,
    audioAsset: asset ? { status: asset.status, extension: asset.extension,
      durationSeconds: asset.duration_seconds, mediaType: asset.media_type } : null,
    declaredDuration: episode?.duration ?? null,
    inputsAvailable: missing.length === 0,
    missing,
    info,
  });
}

const summary = {
  generatedAt: new Date().toISOString(),
  snapshot,
  totalSets: sets.length,
  currentSets: sets.filter((s) => s.is_current).length,
  setsWithAvailableInputs: inventory.filter((i) => i.inputsAvailable).length,
  setsWithMissing: missingCount,
  missingBreakdown: inventory.flatMap((i) => i.missing.map((m) => ({ setId: i.setId, missing: m }))),
  inventory,
};
writeFileSync(outPath, JSON.stringify(summary, null, 2));
console.log(`登记完成：${sets.length} 份成果（current=${summary.currentSets}），` +
  `输入齐全 ${summary.setsWithAvailableInputs}，有缺失 ${missingCount}`);
console.log(`结果：${outPath}`);
