#!/usr/bin/env node
// sync598 可控 RSS 源。
//
// 为 #598/#599 验证流程提供一个完全受控、确定性的 RSS 源服务器：
// - 从场景 JSON 生成播客 feed（集数、乱序、音频地址变体、故障注入）；
// - 通过 /admin 推进 epoch（追加新集、修订旧集、更换音频地址），
//   让“日常增量”“历史补录”变成可重复的负载脚本；
// - 每个请求写一条 JSONL 审计日志（条件 GET、字节数、耗时）。
//
// 只监听 127.0.0.1，仅服务本机验证；不复制真实节目内容，标题/正文均为合成文本。
//
// 用法：
//   node scripts/sync598/rss-server.mjs --scenario <scenario.json> --state <dir> --port 18730
//
// 管理接口（同样只绑回环）：
//   GET  /admin/state                -> 当前 epoch 状态
//   POST /admin/advance              -> 推进 epoch，body: {"slug": "...", "add": 3,
//                                        "update": 10, "mutateAudio": true}
//   POST /admin/fault                -> 预设故障，body: {"slug": "...",
//                                        "fault": "mid-stream-drop"|"http500"|"empty"|"slow"|"restricted"|null}

import { createServer } from "node:http";
import { readFileSync, writeFileSync, existsSync, mkdirSync } from "node:fs";
import { join, dirname } from "node:path";
import { parseArgs } from "node:util";

const RSS_PORT_DEFAULT = 18730;

// 镜像模式：lib-<podcastId> feed 的既有条目直接取自真实库导出（prepare-fixture
// 的 episodes.json），逐字段保真（guid/标题/发布时间/描述/内容/链接/音频/时长/图片），
// 让首轮同步按 guid 命中既有行、零写入；advance 仍可追加合成新集或换音频地址。
const MIRROR_KEY_FIELDS = ["g", "t", "d", "a", "l", "e", "n", "c", "k", "i", "u"];

// ---------- 确定性伪随机（可重放） ----------

function mulberry32(seed) {
  let a = seed >>> 0;
  return function next() {
    a |= 0;
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

function hashString(text) {
  let h = 2166136261 >>> 0;
  for (let i = 0; i < text.length; i += 1) {
    h ^= text.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

// ---------- 场景加载 ----------

function loadScenario(path) {
  const raw = JSON.parse(readFileSync(path, "utf8"));
  if (!Array.isArray(raw.podcasts) || raw.podcasts.length === 0) {
    throw new Error("scenario.podcasts must be a non-empty array");
  }
  for (const podcast of raw.podcasts) {
    if (!podcast.slug || !/^[a-z0-9-]+$/.test(podcast.slug)) {
      throw new Error(`podcast.slug must match [a-z0-9-]+, got ${JSON.stringify(podcast.slug)}`);
    }
    if (!Number.isSafeInteger(podcast.episodes) || podcast.episodes < 0) {
      throw new Error(`podcast ${podcast.slug}: episodes must be a non-negative integer`);
    }
  }
  return {
    baseTime: raw.baseTime ?? "2026-12-01T09:00:00+08:00",
    timezoneOffsetMinutes: raw.timezoneOffsetMinutes ?? 480,
    podcasts: raw.podcasts,
  };
}

// ---------- feed 状态（epoch 由磁盘持久化，重启不丢） ----------

class FeedState {
  constructor(spec, baseTimeMs, tzOffsetMinutes, mirrorItems) {
    this.spec = spec;
    this.baseTimeMs = baseTimeMs;
    this.tzOffsetMinutes = tzOffsetMinutes;
    this.slug = spec.slug;
    this.audioHosts = spec.audioHosts ?? ["audio-a.sync598.local", "audio-b.sync598.local"];
    // 镜像条目（可能为空数组 = 生成模式）
    this.mirrorItems = mirrorItems ?? null;
    // epoch >= 0；0 = 首次导入看到的完整历史。
    this.epoch = 0;
    // epoch 记录：每代的 add/update/mutateAudio，用于生成确定性的代际差异。
    this.generations = [{ add: 0, update: 0, mutateAudio: false }];
    this.fault = spec.fault ?? null; // 常驻故障（empty/restricted/slow）
    this.armedFault = null; // 单次故障（http500/mid-stream-drop），触发即解除
  }

  get baseCount() {
    if (this.mirrorItems) return this.mirrorItems.length;
    return this.spec.episodes;
  }

  get episodeCount() {
    const added = this.generations.reduce((sum, gen) => sum + gen.add, 0);
    return this.baseCount + added;
  }

  advance({ add = 0, update = 0, mutateAudio = false, reguid = false }) {
    this.epoch += 1;
    this.generations.push({ add, update, mutateAudio, reguid });
    return this.epoch;
  }

  // 生成第 n 集（n 从 1 开始计）在 epoch 下的稳定元数据。
  // 身份锚点：guid 永不改变；音频地址在 mutateAudio 之后代次更换 host 别名。
  // 镜像模式：n ≤ baseCount 时取镜像行并按公式子集做音频地址变更；n 超出部分
  // 为 advance 追加的合成新集（guid 带 epoch 代次）。
  item(n, epoch) {
    if (this.mirrorItems) {
      const mirror = this.mirrorItems[n - 1];
      if (mirror) {
        return this.mirrorItem(mirror, n, epoch);
      }
      const appendedIndex = n - this.baseCount; // 1 起
      const rng = mulberry32(hashString(`${this.slug}:append:${appendedIndex}`));
      const minutes = 30 + Math.floor(rng() * 80);
      return {
        n,
        guid: `sync598-${this.slug}-x${appendedIndex}`,
        title: `${this.spec.title ?? this.slug} 追加第 ${appendedIndex} 期`,
        audioUrl: `http://${this.audioHosts[0]}/audio/${this.slug}/x${appendedIndex}.mp3`,
        publishedMs: this.baseTimeMs + appendedIndex * 3600 * 1000,
        durationMinutes: minutes,
        mirror: null,
      };
    }
    const rng = mulberry32(hashString(`${this.slug}:${n}`));
    const titleSeed = Math.floor(rng() * 5);
    // 追加集：编号超过基础集数，发布时间为 baseTime + (n - base) 天。
    const isAppended = n > this.spec.episodes;
    const publishedMs = isAppended
      ? this.baseTimeMs + (n - this.spec.episodes) * 24 * 3600 * 1000 + Math.floor(rng() * 3600 * 1000)
      : this.baseTimeMs - n * 24 * 3600 * 1000 + Math.floor(rng() * 6 * 3600 * 1000);
    let mutated = false;
    let mutationRound = 0;
    let reguidRound = 0;
    for (let gen = 1; gen <= epoch; gen += 1) {
      const g = this.generations[gen];
      if (g.mutateAudio) {
        mutated = true;
        mutationRound += 1;
      }
      if (g.reguid) {
        reguidRound += 1;
      }
    }
    const audioHost = this.audioHosts[(mutated ? mutationRound : 0) % this.audioHosts.length];
    const audioQuery = mutated ? `?src=round${mutationRound}` : "";
    const guidSuffix = reguidRound > 0 ? `-r${reguidRound}` : "";
    const titleVariant = ["特辑", "问答", "长谈", "随笔", "札记"][titleSeed];
    const minutes = 25 + Math.floor(rng() * 70);
    // plain 标题风格：不含可解析期号（T2 身份复用场景走不到期号身份键）。
    const cjk = ["之一", "之二", "之三", "之四", "之五", "之六", "之七", "之八", "之九", "之十"];
    const titleText = this.spec.titleStyle === "plain"
      ? `${this.spec.title ?? this.slug}：${titleVariant}${cjk[(n - 1) % 10]}`
      : `${this.spec.title ?? this.slug} 第 ${n} 期：${titleVariant}`;
    return {
      n,
      guid: `sync598-${this.slug}${guidSuffix}-ep${n}`,
      title: titleText,
      audioUrl: `http://${audioHost}/audio/${this.slug}/ep${n}.mp3${audioQuery}`,
      publishedMs,
      durationMinutes: minutes,
      // update 代次之后的既有集视为“实质修订”（描述文案追加修订标记）。
      revised: Array.from({ length: epoch }, (_, i) => i + 1)
        .filter((gen) => {
          const g = this.generations[gen];
          return g.update > 0 && ((n * 31 + gen * 17) % Math.max(1, this.episodeCount)) < g.update;
        })
        .length > 0,
    };
  }

  // 镜像条目：全字段取自库内导出；音频地址按代次公式对子集换源，制造实质更新。
  // 每轮只对「本轮新命中」的条目变更（已变更的轮次号不变，不再触发更新）。
  mirrorItem(mirror, n, epoch) {
    let mutationRound = 0;
    for (let gen = 1; gen <= epoch; gen += 1) {
      const g = this.generations[gen];
      const mutated = g.update > 0 &&
        ((n * 31 + gen * 17) % Math.max(1, this.episodeCount)) < g.update;
      if (mutated) mutationRound += 1;
    }
    const baseAudio = mirror.a || `http://${this.audioHosts[0]}/audio/${this.slug}/ep${n}.mp3`;
    const audioUrl = mutationRound
      ? `http://${this.audioHosts[mutationRound % this.audioHosts.length]}/audio/${this.slug}/ep${n}.mp3?src=round${mutationRound}`
      : baseAudio;
    return {
      n,
      guid: mirror.g,
      title: mirror.t,
      audioUrl,
      publishedMs: mirror.d,
      durationMinutes: null,
      mirror,
    };
  }

  // feed 内容由 epoch 完全决定，配合 ETag 做条件 GET。
  xml(port) {
    const count = this.episodeCount;
    const order = this.spec.order ?? "newest-first";
    const items = [];
    const numbers = Array.from({ length: count }, (_, i) => i + 1);
    if (order === "shuffled") {
      const rng = mulberry32(hashString(`${this.slug}:order:${this.epoch}`));
      for (let i = numbers.length - 1; i > 0; i -= 1) {
        const j = Math.floor(rng() * (i + 1));
        [numbers[i], numbers[j]] = [numbers[j], numbers[i]];
      }
    } else if (order === "oldest-first") {
      numbers.reverse();
    }
    const esc = (text) => String(text)
      .replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;")
      .replaceAll('"', "&quot;");
    const escControl = (text) => esc(String(text ?? "")
      // XML 1.0 不接受的控制字符，防止库内长文本破坏文档
      .replace(/[\u0000-\u0008\u000B\u000C\u000E-\u001F]/g, ""));
    const rfc822 = (ms) => new Date(ms).toUTCString();
    for (const n of numbers) {
      const item = this.item(n, this.epoch);
      if (item.mirror) {
        const m = item.mirror;
        const parts = [`    <item>`,
          `      <guid isPermaLink="false">${escControl(m.g)}</guid>`,
          `      <title>${escControl(m.t)}</title>`,
          m.k ? `      <link>${escControl(m.k)}</link>` : null,
          `      <pubDate>${rfc822(m.d)}</pubDate>`,
          `      <enclosure url="${escControl(item.audioUrl)}" length="${m.l ?? 0}" type="${m.e ? escControl(m.e) : "audio/mpeg"}"/>`,
          m.u ? `      <itunes:duration>${m.u}</itunes:duration>` : null,
          m.i ? `      <itunes:image href="${escControl(m.i)}"/>` : null,
          `      <description>${escControl(m.n ?? "")}</description>`,
          m.c ? `      <content:encoded>${escControl(m.c)}</content:encoded>` : null,
          `    </item>`];
        items.push(parts.filter(Boolean).join("\n"));
        continue;
      }
      const revisedNote = item.revised
        ? `<itunes:subtitle>修订于第 ${this.epoch} 轮同步</itunes:subtitle>`
        : "";
      const episodeLink = this.spec.stableLinks === false ? "" :
        `http://127.0.0.1:${port}/page/${esc(this.slug)}/ep${item.n}`;
      items.push(`    <item>
      <guid isPermaLink="false">${esc(item.guid)}</guid>
      <title>${esc(item.title)}</title>
      ${episodeLink ? `<link>${episodeLink}</link>` : ""}
      <pubDate>${rfc822(item.publishedMs)}</pubDate>
      <enclosure url="${esc(item.audioUrl)}" length="${item.durationMinutes * 60 * 16000}" type="audio/mpeg"/>
      <itunes:duration>${item.durationMinutes * 60}</itunes:duration>
      <description>第 ${n} 期合成验证内容，用于 #598 隔离基线，不含真实节目。</description>
      ${revisedNote}
    </item>`);
    }
    return `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd" xmlns:atom="http://www.w3.org/2005/Atom" xmlns:content="http://purl.org/rss/1.0/modules/content/">
  <channel>
    <title>${esc(this.spec.title ?? this.slug)}</title>
    <link>http://127.0.0.1:${port}/page/${esc(this.slug)}</link>
    <description>sync598 受控验证源（合成数据）</description>
    <language>zh-cn</language>
${items.join("\n")}
  </channel>
</rss>
`;
  }

  etag() {
    return `"sync598-${hashString(`${this.slug}:${this.epoch}:${this.episodeCount}`)}"`;
  }
}

// ---------- 主程序 ----------

function main() {
  const { values } = parseArgs({
    options: {
      scenario: { type: "string", required: true },
      state: { type: "string", required: true },
      mirror: { type: "string" },
      port: { type: "string", default: String(RSS_PORT_DEFAULT) },
    },
  });
  const scenario = loadScenario(values.scenario);
  const port = Number(values.port);
  if (!Number.isSafeInteger(port) || port <= 0 || port > 65535) {
    throw new Error("--port must be a valid port");
  }
  mkdirSync(values.state, { recursive: true });
  const requestLogPath = join(values.state, "rss-requests.jsonl");

  const baseTimeMs = new Date(scenario.baseTime).getTime();
  if (!Number.isFinite(baseTimeMs)) throw new Error("scenario.baseTime is not a valid date");

  // 镜像索引：podcastId -> 条目数组（lib-<id> feed 使用）。
  const mirrorByPodcast = new Map();
  if (values.mirror) {
    const rows = JSON.parse(readFileSync(values.mirror, "utf8"));
    for (const row of rows) {
      let list = mirrorByPodcast.get(row.p);
      if (!list) { list = []; mirrorByPodcast.set(row.p, list); }
      list.push(row);
    }
    let total = 0;
    for (const list of mirrorByPodcast.values()) total += list.length;
    console.error(`rss-server: mirror loaded for ${mirrorByPodcast.size} podcasts, ${total} episodes`);
  }

  const feeds = new Map(scenario.podcasts.map((spec) => {
    const mirrorMatch = /^lib-(\d+)$/.exec(spec.slug);
    const mirrorItems = values.mirror && mirrorMatch
      ? (mirrorByPodcast.get(Number(mirrorMatch[1])) ?? [])
      : null;
    return [spec.slug, new FeedState(spec, baseTimeMs, scenario.timezoneOffsetMinutes, mirrorItems)];
  }));

  // 恢复已持久化的 epoch 状态。
  const statePath = join(values.state, "feed-state.json");
  if (existsSync(statePath)) {
    const saved = JSON.parse(readFileSync(statePath, "utf8"));
    for (const record of saved.feeds ?? []) {
      const feed = feeds.get(record.slug);
      if (!feed) continue;
      feed.epoch = record.epoch;
      feed.generations = record.generations;
    }
    console.error(`rss-server: restored ${saved.feeds?.length ?? 0} feed states from ${statePath}`);
  }
  const persistState = () => {
    writeFileSync(statePath, JSON.stringify({
      savedAt: new Date().toISOString(),
      feeds: [...feeds.values()].map((feed) => ({
        slug: feed.slug, epoch: feed.epoch, generations: feed.generations,
      })),
    }, null, 2));
  };
  persistState();

  const appendRequestLog = (record) => {
    writeFileSync(requestLogPath, `${JSON.stringify(record)}\n`, { flag: "a" });
  };

  const server = createServer((req, res) => {
    const started = process.hrtime.bigint();
    const url = new URL(req.url, `http://127.0.0.1:${port}`);
    const finish = (status, headers, body) => {
      headers = headers ?? {};
      if (body != null && headers["Content-Length"] == null) {
        headers["Content-Length"] = Buffer.byteLength(body);
      }
      res.writeHead(status, headers);
      if (req.method === "HEAD" || body == null) res.end();
      else res.end(body);
      appendRequestLog({
        ts: new Date().toISOString(),
        method: req.method,
        path: url.pathname,
        slug: url.pathname.startsWith("/feed/") ? url.pathname.slice(6).replace(/\.xml$/, "") : null,
        status,
        bytes: body == null ? 0 : Buffer.byteLength(body),
        conditionalGet: req.headers["if-none-match"] ?? null,
        ms: Number(process.hrtime.bigint() - started) / 1e6,
      });
    };

    if (url.pathname === "/admin/state" && req.method === "GET") {
      finish(200, { "Content-Type": "application/json" }, JSON.stringify({
        baseTime: scenario.baseTime,
        feeds: [...feeds.values()].map((feed) => ({
          slug: feed.slug,
          episodes: feed.episodeCount,
          epoch: feed.epoch,
          fault: feed.fault,
          armedFault: feed.armedFault,
        })),
      }, null, 2));
      return;
    }

    if (url.pathname === "/admin/advance" && req.method === "POST") {
      let body = "";
      req.on("data", (chunk) => { body += chunk; });
      req.on("end", () => {
        const request = JSON.parse(body || "{}");
        const feed = feeds.get(request.slug);
        if (!feed) {
          finish(404, { "Content-Type": "application/json" }, JSON.stringify({ error: "unknown slug" }));
          return;
        }
        const epoch = feed.advance({
          add: request.add ?? 0,
          update: request.update ?? 0,
          mutateAudio: Boolean(request.mutateAudio),
          reguid: Boolean(request.reguid),
        });
        persistState();
        finish(200, { "Content-Type": "application/json" }, JSON.stringify(
          { slug: feed.slug, epoch, episodes: feed.episodeCount }));
      });
      return;
    }

    if (url.pathname === "/admin/fault" && req.method === "POST") {
      let body = "";
      req.on("data", (chunk) => { body += chunk; });
      req.on("end", () => {
        const request = JSON.parse(body || "{}");
        const feed = feeds.get(request.slug);
        if (!feed) {
          finish(404, { "Content-Type": "application/json" }, JSON.stringify({ error: "unknown slug" }));
          return;
        }
        feed.armedFault = request.fault ?? null;
        if (request.fault === "empty" || request.fault === "restricted" || request.fault === "slow") {
          feed.fault = request.fault;
        } else if (request.fault === null && feed.fault) {
          feed.fault = null;
        }
        persistState();
        finish(200, { "Content-Type": "application/json" }, JSON.stringify(
          { slug: feed.slug, fault: feed.fault, armedFault: feed.armedFault }));
      });
      return;
    }

    const feedMatch = /^\/feed\/([a-z0-9-]+)(?:\.xml)?$/.exec(url.pathname);
    if (feedMatch && (req.method === "GET" || req.method === "HEAD")) {
      const feed = feeds.get(feedMatch[1]);
      if (!feed) {
        finish(404, { "Content-Type": "text/plain" }, "unknown feed");
        return;
      }
      // 故障注入：armedFault 只触发一次，随后解除；常驻 fault 持续生效。
      const activeFault = feed.armedFault ?? feed.fault;
      feed.armedFault = null;
      if (activeFault === "http500") {
        finish(500, { "Content-Type": "text/plain" }, "sync598 injected failure");
        return;
      }
      if (activeFault === "restricted") {
        finish(403, { "Content-Type": "text/plain" }, "sync598 simulated restricted source");
        return;
      }
      if (activeFault === "slow") {
        setTimeout(() => {
          const body = feed.xml(port);
          finish(200, { "Content-Type": "application/rss+xml; charset=utf-8", ETag: feed.etag() }, body);
        }, 30_000);
        return;
      }
      const etag = feed.etag();
      if (req.headers["if-none-match"] === etag) {
        finish(304, { ETag: etag });
        return;
      }
      if (activeFault === "empty") {
        const body = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd">
  <channel><title>${feed.spec.title ?? feed.slug}</title><link>http://127.0.0.1:${port}/</link>
  <description>sync598 受控空源</description></channel></rss>
`;
        finish(200, { "Content-Type": "application/rss+xml; charset=utf-8", ETag: `"sync598-${feed.slug}-empty"` }, body);
        return;
      }
      let body = feed.xml(port);
      if (activeFault === "mid-stream-drop") {
        // 模拟抓取中途连接被掐断：只发送一半字节后直接断开，不给完整文档。
        const half = Math.floor(Buffer.byteLength(body) / 2);
        res.writeHead(200, { "Content-Type": "application/rss+xml; charset=utf-8", ETag: etag });
        res.write(body.slice(0, half));
        setTimeout(() => {
          res.destroy();
          appendRequestLog({
            ts: new Date().toISOString(), method: req.method, path: url.pathname,
            slug: feed.slug, status: "dropped-mid-stream", bytes: half,
            conditionalGet: req.headers["if-none-match"] ?? null,
            ms: Number(process.hrtime.bigint() - started) / 1e6,
          });
        }, 50);
        return;
      }
      finish(200, { "Content-Type": "application/rss+xml; charset=utf-8", ETag: etag }, body);
      return;
    }

    if (url.pathname.startsWith("/audio/") && req.method === "GET") {
      // 音频地址只用于身份核对，不提供真实音频流。
      finish(200, { "Content-Type": "audio/mpeg" }, "sync598 synthetic audio bytes");
      return;
    }

    finish(404, { "Content-Type": "text/plain" }, "not found");
  });

  server.listen(port, "127.0.0.1", () => {
    console.error(`rss-server: listening on 127.0.0.1:${port}, ${feeds.size} feeds, scenario ${values.scenario}`);
  });
  const shutdown = () => {
    server.close(() => process.exit(0));
    setTimeout(() => process.exit(0), 1500).unref();
  };
  process.on("SIGTERM", shutdown);
  process.on("SIGINT", shutdown);
}

main();
