#!/usr/bin/env node
// 转写健壮性专项（#666-#677）单集播种器。
//
// 向隔离库直接写入受控播客与单集（含 triage 队列状态），medium_url 指向
// audio-server.mjs 的场景地址。只在隔离库上运行；脚本会拒绝生产库路径。
//
// 用法：node seed-episodes.mjs --db <隔离库路径> --scenario <场景 JSON>
// 场景 JSON：[{ name, url, declaredDuration, enclosureType, queue, title? }]
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";

function parseArgs(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i += 2) {
    const key = argv[i];
    if (!key?.startsWith("--")) throw new Error(`未知参数：${key}`);
    out[key.slice(2)] = argv[i + 1];
  }
  return out;
}

const args = parseArgs(process.argv.slice(2));
const db = path.resolve(args.db);
const scenarioPath = path.resolve(args.scenario);
if (!db.startsWith(path.join(process.env.HOME ?? "", ".local/share/magicpodcast/transcription-666"))) {
  console.error("seed-episodes: 拒绝非隔离目录的库路径：" + db);
  process.exit(1);
}
const scenarios = JSON.parse(readFileSync(scenarioPath, "utf8"));

const now = new Date();
const stamp = (offsetMinutes = 0) =>
  new Date(now.getTime() + offsetMinutes * 60000)
    .toISOString()
    .replace("T", " ")
    .replace("Z", "+00:00");

function sql(value) {
  if (value === null || value === undefined) return "NULL";
  if (typeof value === "number") return String(value);
  return `'${String(value).replace(/'/g, "''")}'`;
}

function run(dbPath, statements) {
  const script = `BEGIN;\n${statements.join(";\n")};\nCOMMIT;\n`;
  execFileSync("sqlite3", [dbPath], { input: script, stdio: ["pipe", "pipe", "inherit"] });
}

// 受控播客：固定 id=990001，场景单集从 990100 起编号，便于测试断言。
const podcastId = 990001;
const stamp0 = stamp();
const statements = [
  `INSERT OR REPLACE INTO podcasts (id, created_at, updated_at, title, feed_url, description, author,
     episode_count, is_subscribed, is_dead, priority)
   VALUES (${podcastId}, ${sql(stamp0)}, ${sql(stamp0)}, ${sql("转写健壮性夹具源")},
     ${sql("http://127.0.0.1:18740/feed.xml")}, ${sql("隔离验证用受控播客，不对应任何真实节目")},
     ${sql("transcription666")}, ${scenarios.length}, 1, 0, 5)`,
];

const created = [];
let offset = 0;
for (const [index, s] of scenarios.entries()) {
  const episodeId = 990100 + index;
  offset += 1;
  const title = s.title ?? `夹具 ${index + 1} · ${s.name}`;
  statements.push(
    `INSERT OR REPLACE INTO episodes (id, created_at, updated_at, podcast_id, title, medium_url,
       published_date, duration, guid, enclosure_type, enclosure_length, video_availability)
     VALUES (${episodeId}, ${sql(stamp(-offset * 60))}, ${sql(stamp(-offset * 60))}, ${podcastId},
       ${sql(title)}, ${sql(s.url)}, ${sql(stamp(-offset * 60))}, ${s.declaredDuration ?? 0},
       ${sql(`transcription666-${s.name}`)}, ${sql(s.enclosureType ?? "")}, ${s.enclosureLength ?? 0},
       'unknown')`,
  );
  const queue = s.queue ?? "focus";
  statements.push(
    `INSERT OR REPLACE INTO episode_triage_decisions (id, created_at, updated_at, episode_id,
       state, decided_at, queue_state, queue_updated_at, queue_position)
     VALUES (${900000 + index}, ${sql(stamp(-offset * 60))}, ${sql(stamp(-offset * 60))}, ${episodeId},
       ${sql(queue === "done" ? "done" : "shortlisted")}, ${sql(stamp(-offset * 60))},
       ${sql(queue)}, ${sql(stamp(-offset * 60))}, ${index})`,
  );
  created.push({ episodeId, name: s.name, queue });
}

statements.push(`UPDATE podcasts SET episode_count = ${scenarios.length} WHERE id = ${podcastId}`);
run(db, statements);
console.log(JSON.stringify({ podcastId, episodes: created }, null, 2));
