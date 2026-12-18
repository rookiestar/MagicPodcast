#!/usr/bin/env node
// transcription666 受控音频源（mock audio origin）。
//
// 为转写健壮性专项（#666-#677）提供完全受控、确定性的音频回源服务器，模拟真实
// 播客音频站点的正向与恶意行为，供 Go 侧 audio_store（backend/internal/processing/
// audio_store.go：UA "MagicPodcast/managed-audio"、最多 5 跳重定向、Content-Length
// 预检、io.LimitReader 限流读取、按扩展名白名单校验 Content-Type）做隔离验证。
// 零依赖：Node >= 20，仅内置 http/fs。
//
// 用法：
//   node scripts/transcription666/audio-server.mjs <fixtureDir> [port] [logFile] [extraFixtureDir]
//     fixtureDir       第一夹具目录（如 ~/.local/share/magicpodcast/transcription-666/fixtures）
//     port             监听端口（默认 18740），只绑 127.0.0.1
//     logFile          JSONL 请求日志路径（默认 <fixtureDir>/audio-server.access.log）
//     extraFixtureDir  额外搜索目录（可选）；脚本相对的 testdata/audio 始终参与搜索，
//                      提交的负向夹具（webpage-as-mp3.mp3、empty.mp3 等）无需复制即可命中。
//                      搜索顺序：fixtureDir 优先，其后 extraFixtureDir，最后 testdata/audio。
//
// URL 契约（测试脚本务必与此保持一致）：
//   /a/<fixtureName>        按夹具真实类型返回正确 Content-Type 与 Content-Length；
//   /a/<任意路径>/<段>      从最后一段向前回溯，第一个命中夹具名的段被服务——
//                           URL 后缀可与夹具名不同，用于构造 wrong-suffix 场景；
//   /a/noext-<stem>         无扩展名 URL：按 stem 命中夹具（/a/noext-normal-10s
//                           -> normal-10s.m4a），纯 stem（/a/normal-10s）同样可命中；
//                           最后一段无点且无法命中任何夹具 -> 404；
//   /r/<hops>/<rest>        重定向链：hops>1 时 302 -> /r/<hops-1>/<rest>，
//                           hops==1 时 302 -> /<rest>（rest 以 a/ 开头则最终落到音频）。
//                           查询串原样保留在每一跳 Location 里：
//                           /r/5/a/normal-10s.m4a = 5 跳后出音频（下载器上限内），
//                           /r/6/a/normal-10s.m4a = 第 6 跳触发下载器重定向上限拒绝；
//   /login                  302 -> /a/normal-10s.m4a（?next=/a/xxx 可指定目标），
//                           模拟登录页重定向；
//   POST /admin/reset       截断日志文件并清零内存计数器；
//   GET  /admin/stats       {requests, served, redirects}；
//   其余路径                404 JSON。
//
// 音频 URL 查询开关（可组合，按以下顺序生效）：
//   ct=none|generic|wrong|text  Content-Type 覆写：none 不下发该头；generic 为
//                               application/octet-stream；wrong 下发与夹具真实类型
//                               相反的类型（m4a 给 audio/mpeg，mp3 给 audio/mp4）；
//                               text 为 text/html；
//   status=<code>               不出音频，直接返回该状态码（200/403/404/410/429/500/503），
//                               body 为小段文本；retry_after=<sec> 在 429/503 上附带
//                               Retry-After；
//   truncate=<n>                只发送夹具前 n 字节后 socket.destroy()（中途断流）；
//   clmismatch=<n>              声明 Content-Length: n 但发完整夹具后 destroy（长度不符）；
//   cl=<n>                      把声明的 Content-Length 覆写为 n（如 cl=9999999999999
//                               模拟 >6GiB 声明），只发真实字节后 destroy，让测试快速结束；
//                               n 小于真实大小时只发 n 字节（静默截短变体）；
//   slow=<Bps>                  以指定字节速率滴灌发送；
//   ext=none                    兼容标记：与 noext- 前缀等价，命中夹具后照常服务。
//
// 每个请求向 logFile 追加一行 JSONL：
//   {ts, method, path, query, range, userAgent, status, bytesSent,
//    outcome: "served"|"redirect"|"truncated"|"destroyed"|"error"}
// 日志经串行化队列写入（O_APPEND），并发请求下逐行原子追加。
// 客户端中途断开（下载器 Content-Length 预检失败、停止读取后主动断开）是预期行为：
// 记 outcome="destroyed"，服务器不崩溃。

import { createServer } from "node:http";
import {
  existsSync,
  readFileSync,
  openSync,
  readSync,
  closeSync,
  readdirSync,
  statSync,
} from "node:fs";
import { appendFile, truncate } from "node:fs/promises";
import { join, dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url));
const COMMITTED_TESTDATA = join(SCRIPT_DIR, "testdata", "audio");
const DEFAULT_PORT = 18740;

// 夹具真实类型：优先按魔数嗅探（"从字节判断"），嗅探不出再按扩展名回退。
const EXT_CONTENT_TYPES = {
  mp3: "audio/mpeg",
  m4a: "audio/mp4",
  aac: "audio/aac",
  wav: "audio/wav",
  ogg: "audio/ogg",
  opus: "audio/opus",
  wma: "audio/x-ms-wma",
  amr: "audio/amr",
};

// ct=wrong：下发与夹具真实类型相反的类型（没列到的类型统一给 audio/mpeg）。
const WRONG_CONTENT_TYPES = {
  "audio/mpeg": "audio/mp4",
  "audio/mp4": "audio/mpeg",
  "audio/opus": "audio/mpeg",
};

const STATUS_BODY_TEXT = "audio-server: simulated origin status";

// ---------- 小工具 ----------

function parseArgsOrExit(argv) {
  const [fixtureDir, portArg, logFileArg, extraDirArg] = argv;
  if (!fixtureDir) {
    console.error(
      "用法: node audio-server.mjs <fixtureDir> [port] [logFile] [extraFixtureDir]",
    );
    process.exit(2);
  }
  const dir = resolve(fixtureDir);
  if (!existsSync(dir) || !statSync(dir).isDirectory()) {
    console.error(`夹具目录不存在或不是目录: ${dir}`);
    process.exit(2);
  }
  const port = Number.parseInt(portArg ?? "", 10) || DEFAULT_PORT;
  const logFile = logFileArg
    ? resolve(logFileArg)
    : join(dir, "audio-server.access.log");
  const extraDir = extraDirArg ? resolve(extraDirArg) : null;
  return { fixtureDir: dir, port, logFile, extraDir };
}

function headBytes(path, n = 16) {
  const fd = openSync(path, "r");
  try {
    const buf = Buffer.alloc(n);
    const got = readSync(fd, buf, 0, n, 0);
    return buf.subarray(0, got);
  } finally {
    closeSync(fd);
  }
}

// 按魔数嗅探真实类型；嗅探不出时按扩展名回退（对照 audio_store 的扩展名白名单）。
function sniffContentType(bytes, ext) {
  if (bytes.length >= 8 && bytes.subarray(4, 8).toString("latin1") === "ftyp") {
    return "audio/mp4";
  }
  if (bytes.length >= 4 && bytes.subarray(0, 4).toString("latin1") === "OggS") {
    return "audio/opus";
  }
  if (bytes.length >= 3 && bytes.subarray(0, 3).toString("latin1") === "ID3") {
    return "audio/mpeg";
  }
  if (bytes.length >= 2 && bytes[0] === 0xff && (bytes[1] & 0xe0) === 0xe0) {
    return "audio/mpeg";
  }
  return EXT_CONTENT_TYPES[ext] ?? "application/octet-stream";
}

function buildFixtureIndex(searchDirs) {
  const byName = new Map(); // "normal-10s.m4a" -> entry
  const byStem = new Map(); // "normal-10s" -> entry（供无扩展名 URL 命中）
  let loaded = 0;
  for (const dir of searchDirs) {
    if (!dir || !existsSync(dir)) continue;
    for (const name of readdirSync(dir)) {
      const full = join(dir, name);
      let st;
      try {
        st = statSync(full);
      } catch {
        continue;
      }
      if (!st.isFile() || name.startsWith(".")) continue;
      const dot = name.lastIndexOf(".");
      const ext = dot > 0 ? name.slice(dot + 1).toLowerCase() : "";
      const entry = {
        name,
        path: full,
        size: st.size,
        ext,
        contentType: sniffContentType(headBytes(full), ext),
      };
      // 先搜到的目录优先：后遇到的同名夹具不覆盖已有条目。
      if (!byName.has(name)) byName.set(name, entry);
      const stem = dot > 0 ? name.slice(0, dot) : name;
      if (!byStem.has(stem)) byStem.set(stem, entry);
      loaded += 1;
    }
  }
  return { byName, byStem, loaded };
}

function intFlag(raw) {
  if (raw === undefined || raw === null || raw === "") return null;
  const n = Number.parseInt(String(raw), 10);
  return Number.isSafeInteger(n) && n >= 0 ? n : null;
}

function flattenQuery(searchParams) {
  const out = {};
  for (const [key, value] of searchParams.entries()) {
    if (!(key in out)) out[key] = value;
  }
  return out;
}

function decodeSegment(raw) {
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

// ---------- 全局状态 ----------

const args = parseArgsOrExit(process.argv.slice(2));
const index = buildFixtureIndex([
  args.fixtureDir,
  args.extraDir,
  COMMITTED_TESTDATA,
]);
const counters = { requests: 0, served: 0, redirects: 0 };
let logChain = Promise.resolve(); // 串行化追加，保证行序与计数一致

function logRequest(entry) {
  const line = `${JSON.stringify(entry)}\n`;
  logChain = logChain
    .then(() => appendFile(args.logFile, line))
    .catch((err) => {
      console.error(`[audio-server] 日志写入失败: ${err.message}`);
    });
}

// ---------- 请求级上下文：统一发包、计数与日志 ----------

class RequestContext {
  constructor(req, res, url) {
    this.req = req;
    this.res = res;
    this.url = url;
    this.socket = res.socket;
    this.bytesSent = 0;
    this.finished = false;
    this.clientGone = false;
    this.timers = new Set();
    res.socket?.on("error", () => {
      // ECONNRESET 等：客户端（下载器）主动断开属预期行为，吞掉避免崩溃。
    });
    res.on("error", () => {});
    res.on("close", () => {
      this.clientGone = true;
    });
  }

  // 发送完整响应并记录日志。opts: {status, headers, body, outcome, destroy}
  send(opts) {
    if (this.finished) return;
    this.finished = true;
    const { status, headers = {}, body = null, outcome = "served", destroy = false } = opts;
    const isHead = this.req.method === "HEAD";
    // 小响应补显式 Content-Length（音频路径自行声明，可能是故意写错的值）。
    if (body && headers["Content-Length"] === undefined) {
      headers["Content-Length"] = String(body.length);
    }
    this.res.writeHead(status, headers);
    if (body && !isHead) {
      this.res.write(body);
      this.bytesSent += body.length;
    }
    if (destroy) {
      // 销毁 socket 模拟中途断流/长度不符。不能在 write 后同步 destroy：
      // 未冲出到内核的缓冲会被 RST 一起丢掉，客户端将一个字节都收不到。
      // 等待 socket 缓冲冲刷完毕后再 destroy，保证已写字节真实到达对端。
      this.destroyAfterFlush();
      this.finishLog(status, outcome);
      return;
    }
    this.res.end(() => this.finishLog(status, outcome));
  }

  // 以指定速率滴灌 buffer，完毕后按 tail 决定干净收尾还是销毁。
  trickle(buffer, bytesPerSec, { headers, destroyOutcome, willDestroy }) {
    if (this.finished) return;
    const chunkSize = Math.max(1, Math.min(65536, Math.ceil(bytesPerSec / 4)));
    const intervalMs = Math.max(1, (chunkSize / bytesPerSec) * 1000);
    let offset = 0;
    const step = () => {
      if (this.finished || this.clientGone) {
        this.clearTimers();
        if (!this.finished) {
          this.finished = true;
          this.socket?.destroy();
          this.finishLog(200, this.clientGone ? "destroyed" : destroyOutcome);
        }
        return;
      }
      const end = Math.min(offset + chunkSize, buffer.length);
      const chunk = buffer.subarray(offset, end);
      offset = end;
      this.res.write(chunk);
      this.bytesSent += chunk.length;
      if (offset >= buffer.length) {
        this.clearTimers();
        this.finished = true;
        if (willDestroy) {
          this.socket?.destroy();
          this.finishLog(200, destroyOutcome);
        } else {
          this.res.end(() => this.finishLog(200, "served"));
        }
        return;
      }
      const timer = setTimeout(step, intervalMs);
      this.timers.add(timer);
    };
    this.res.writeHead(200, headers);
    const timer = setTimeout(step, 0);
    this.timers.add(timer);
  }

  // 等待 socket 写缓冲冲刷完毕后突然销毁（无干净 FIN）。客户端中途断开时直接销毁。
  destroyAfterFlush(delayMs = 30) {
    this.clearTimers();
    const socket = this.socket;
    if (!socket || socket.destroyed) return;
    const attempt = () => {
      if (socket.destroyed) return;
      if (this.clientGone) {
        socket.destroy();
        return;
      }
      if (socket.writableLength === 0) {
        const t = setTimeout(() => socket.destroy(), delayMs);
        this.timers.add(t);
      } else {
        const t = setTimeout(attempt, 5);
        this.timers.add(t);
      }
    };
    attempt();
  }

  clearTimers() {
    for (const t of this.timers) clearTimeout(t);
    this.timers.clear();
  }

  finishLog(status, outcome) {
    // 每个请求只落一条日志/只计一次数：destroyAfterFlush 与 res.end 可能
    // 两条路径都到达这里。
    if (this.logged) return;
    this.logged = true;
    // /admin/* 是驱动器的控制面，不算下载：不计数、日志单独标注，
    // 否则 reset 自身的响应会把 served 重新顶成 1。
    const isAdmin = this.url.pathname.startsWith("/admin/");
    if (isAdmin) outcome = "admin";
    // 注意：这里不能 clearTimers——destroyAfterFlush 的定时器还挂着，
    // 提前清掉会导致 socket 永不销毁、客户端挂死。
    if (outcome === "served") counters.served += 1;
    if (outcome === "redirect") counters.redirects += 1;
    logRequest({
      ts: new Date().toISOString(),
      method: this.req.method,
      path: this.url.pathname,
      query: flattenQuery(this.url.searchParams),
      range: this.req.headers.range ?? null,
      userAgent: this.req.headers["user-agent"] ?? null,
      status,
      bytesSent: this.bytesSent,
      outcome,
    });
  }
}

// ---------- 路由 ----------

function notFound(ctx, why) {
  ctx.send({
    status: 404,
    headers: { "Content-Type": "application/json; charset=utf-8" },
    body: Buffer.from(`${JSON.stringify({ error: "not_found", why, path: ctx.url.pathname })}\n`),
    outcome: "served",
  });
}

function sendRedirect(ctx, location) {
  ctx.send({
    status: 302,
    headers: { Location: location, "Content-Length": "0" },
    body: null,
    outcome: "redirect",
  });
}

// /a/...：从最后一段向前回溯找到夹具；最后一段支持 noext-/纯 stem 命中。
function resolveFixture(pathname) {
  const segments = pathname.split("/").filter((s) => s.length > 0);
  if (segments.length === 0) return null;
  for (let i = segments.length - 1; i >= 0; i -= 1) {
    const seg = decodeSegment(segments[i]);
    const exact = index.byName.get(seg);
    if (exact) return { fixture: exact, matchedBy: "exact", segmentIndex: i };
    if (i === segments.length - 1) {
      // 仅最后一段允许 stem 命中（noext- 前缀或裸 stem）。
      const stem = seg.startsWith("noext-") ? seg.slice("noext-".length) : seg;
      const hit = index.byStem.get(stem);
      if (hit) {
        return { fixture: hit, matchedBy: seg.startsWith("noext-") ? "noext" : "stem" };
      }
    }
  }
  return null;
}

// failfirst=<n>：同一路径的前 n 次请求按 status=（默认 500）失败，之后正常出音频。
// 以路径为键（不含查询串），供「首次 5xx、重试成功」场景使用。
const failFirstCounters = new Map();

// swapafter=<n>&swapto=<fixture>：同一路径前 n 次返回原夹具，之后返回 swapto
// 夹具（按名查找，含扩展名）。供「首次坏内容、重取到好文件」场景使用。
const swapCounters = new Map();

function handleAudio(ctx, fixture, matchedBy) {
  const q = ctx.url.searchParams;
  const swapTo = q.get("swapto");
  const swapAfter = intFlag(q.get("swapafter"));
  if (swapTo && swapAfter !== null) {
    const seen = swapCounters.get(ctx.url.pathname) ?? 0;
    swapCounters.set(ctx.url.pathname, seen + 1);
    if (seen >= swapAfter) {
      const swapped = index.byName.get(swapTo) ?? index.byStem.get(String(swapTo).replace(/\.[^.]+$/, ""));
      if (swapped) {
        fixture = swapped;
        ctx.res.setHeader("X-Swapped-To", swapped.name);
      }
    }
  }
  const ctFlag = q.get("ct");
  let statusFlag = intFlag(q.get("status"));
  const failFirstN = intFlag(q.get("failfirst"));
  if (failFirstN !== null && failFirstN > 0) {
    const seen = failFirstCounters.get(ctx.url.pathname) ?? 0;
    failFirstCounters.set(ctx.url.pathname, seen + 1);
    if (seen < failFirstN && statusFlag === null) statusFlag = 500;
    if (seen >= failFirstN) statusFlag = null; // 之后正常出音频
  }
  const retryAfter = q.get("retry_after");
  const truncateN = intFlag(q.get("truncate"));
  const clMismatchN = intFlag(q.get("clmismatch"));
  const clN = intFlag(q.get("cl"));
  const slowBps = intFlag(q.get("slow"));

  // 1) status=<code>：不出音频，直接返回该状态码 + 小段文本。
  if (statusFlag !== null) {
    const headers = { "Content-Type": "text/plain; charset=utf-8" };
    if ((statusFlag === 429 || statusFlag === 503) && retryAfter) {
      headers["Retry-After"] = retryAfter;
    }
    ctx.send({
      status: statusFlag,
      headers,
      body: Buffer.from(`${STATUS_BODY_TEXT} ${statusFlag} (fixture=${fixture.name})\n`),
      outcome: "served",
    });
    return;
  }

  // 2) ct=...：Content-Type 覆写（none 时整个头不下发）。
  const headers = {
    // 调试辅助头：测试脚本可直接断言命中的夹具与命中方式。
    "X-Fixture": fixture.name,
    "X-Fixture-Matched-By": matchedBy,
  };
  if (ctFlag !== "none") {
    let ct = fixture.contentType;
    if (ctFlag === "generic") ct = "application/octet-stream";
    else if (ctFlag === "wrong") ct = WRONG_CONTENT_TYPES[fixture.contentType] ?? "audio/mpeg";
    else if (ctFlag === "text") ct = "text/html; charset=utf-8";
    headers["Content-Type"] = ct;
  }

  // 3) 声明长度：cl 优先，其次 clmismatch，默认真实大小。
  let declared = fixture.size;
  if (clN !== null) declared = clN;
  else if (clMismatchN !== null) declared = clMismatchN;
  headers["Content-Length"] = String(declared);

  // 4) 实际发送量：truncate 截前 n 字节；cl 小于真实大小时只发 n 字节；
  //    clmismatch 不改发送量（声明 n、发完整夹具）。
  let sendLen = fixture.size;
  if (truncateN !== null) sendLen = Math.min(truncateN, fixture.size);
  else if (clN !== null) sendLen = Math.min(clN, fixture.size);
  const willDestroy = truncateN !== null || clN !== null || clMismatchN !== null;
  const destroyOutcome = truncateN !== null ? "truncated" : "destroyed";

  const payload = readFileSync(fixture.path).subarray(0, sendLen);
  if (slowBps !== null && slowBps > 0) {
    ctx.trickle(payload, slowBps, { headers, destroyOutcome, willDestroy });
    return;
  }
  ctx.send({
    status: 200,
    headers,
    body: payload,
    outcome: willDestroy ? destroyOutcome : "served",
    destroy: willDestroy,
  });
}

function handleRedirect(ctx) {
  // /r/<hops>/<rest>：hops>1 递减转发，hops==1 去掉 r/<hops>/ 前缀落地。
  const rest = ctx.url.pathname.slice(3); // 去掉 "/r/"
  const slash = rest.indexOf("/");
  const hopsRaw = slash >= 0 ? rest.slice(0, slash) : rest;
  const tail = slash >= 0 ? rest.slice(slash + 1) : "";
  const hops = Number.parseInt(hopsRaw, 10);
  if (!Number.isSafeInteger(hops) || hops <= 0 || tail.length === 0) {
    notFound(ctx, "invalid redirect chain");
    return;
  }
  const location =
    hops > 1 ? `/r/${hops - 1}/${tail}` : `/${tail}`;
  sendRedirect(ctx, location + ctx.url.search); // 查询串原样保留到每一跳
}

function handleAdmin(ctx) {
  const { pathname } = ctx.url;
  if (pathname === "/admin/stats") {
    if (ctx.req.method !== "GET" && ctx.req.method !== "HEAD") {
      ctx.send({ status: 405, headers: { "Content-Type": "text/plain" }, body: Buffer.from("method not allowed\n") });
      return;
    }
    ctx.send({
      status: 200,
      headers: { "Content-Type": "application/json; charset=utf-8" },
      body: Buffer.from(`${JSON.stringify({ ...counters })}\n`),
    });
    return;
  }
  if (pathname === "/admin/reset") {
    if (ctx.req.method !== "POST") {
      ctx.send({ status: 405, headers: { "Content-Type": "text/plain" }, body: Buffer.from("method not allowed\n") });
      return;
    }
    logChain = logChain
      .then(async () => {
        counters.requests = 0;
        counters.served = 0;
        counters.redirects = 0;
        failFirstCounters.clear();
        swapCounters.clear();
        await truncate(args.logFile, 0);
        ctx.send({
          status: 200,
          headers: { "Content-Type": "application/json; charset=utf-8" },
          body: Buffer.from(`${JSON.stringify({ ok: true, logFile: args.logFile, ...counters })}\n`),
        });
      })
      .catch((err) => {
        ctx.send({
          status: 500,
          headers: { "Content-Type": "application/json; charset=utf-8" },
          body: Buffer.from(`${JSON.stringify({ error: "reset_failed", message: err.message })}\n`),
          outcome: "error",
        });
      });
    return;
  }
  notFound(ctx, "unknown admin endpoint");
}

async function handleRequest(req, res) {
  const url = new URL(req.url, "http://127.0.0.1");
  const ctx = new RequestContext(req, res, url);
  counters.requests += 1;
  try {
    if (url.pathname === "/admin/stats" || url.pathname === "/admin/reset") {
      handleAdmin(ctx);
      return;
    }
    if (url.pathname === "/login") {
      const next = url.searchParams.get("next");
      const target = next && next.startsWith("/") ? next : "/a/normal-10s.m4a";
      sendRedirect(ctx, target + (next ? "" : url.search));
      return;
    }
    if (url.pathname === "/r" || url.pathname.startsWith("/r/")) {
      handleRedirect(ctx);
      return;
    }
    if (url.pathname === "/a" || url.pathname.startsWith("/a/")) {
      // ext=none 为兼容标记：命中夹具后照常服务（等价于 noext- 前缀）。
      const match = resolveFixture(url.pathname);
      if (!match) {
        notFound(ctx, "no fixture matches any path segment");
        return;
      }
      handleAudio(ctx, match.fixture, match.matchedBy);
      return;
    }
    notFound(ctx, "unknown path");
  } catch (err) {
    if (!ctx.finished) {
      ctx.send({
        status: 500,
        headers: { "Content-Type": "application/json; charset=utf-8" },
        body: Buffer.from(`${JSON.stringify({ error: "internal", message: err.message })}\n`),
        outcome: "error",
      });
    }
    console.error(`[audio-server] 请求处理异常: ${err.stack ?? err}`);
  }
}

// ---------- 启动 ----------

const nodeMajor = Number.parseInt(process.versions.node.split(".")[0], 10);
if (nodeMajor < 20) {
  console.error(`需要 Node >= 20（当前 ${process.versions.node}）`);
  process.exit(2);
}

const server = createServer((req, res) => {
  handleRequest(req, res).catch((err) => {
    console.error(`[audio-server] 未捕获异常: ${err.stack ?? err}`);
    res.destroy();
  });
});

// 请求行解析失败等底层错误：吞掉并断开，不崩进程。
server.on("clientError", (err, socket) => {
  if (socket.writable) {
    socket.end("HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\n");
  } else {
    socket.destroy();
  }
});

process.on("uncaughtException", (err) => {
  console.error(`[audio-server] uncaughtException（保持存活）: ${err.stack ?? err}`);
});
process.on("unhandledRejection", (err) => {
  console.error(`[audio-server] unhandledRejection（保持存活）: ${err?.stack ?? err}`);
});

server.listen(args.port, "127.0.0.1", () => {
  console.log(`[audio-server] 监听 http://127.0.0.1:${args.port} （仅回环）`);
  console.log(`[audio-server] 夹具: ${args.fixtureDir} + ${args.extraDir ?? "-"} + ${COMMITTED_TESTDATA}（共加载 ${index.loaded} 个文件, ${index.byName.size} 个唯一名）`);
  console.log(`[audio-server] 日志: ${args.logFile}`);
  console.log(`[audio-server] PID: ${process.pid}`);
});

for (const signal of ["SIGINT", "SIGTERM"]) {
  process.on(signal, () => {
    console.log(`[audio-server] 收到 ${signal}，关闭`);
    server.close(() => process.exit(0));
    setTimeout(() => process.exit(0), 1000).unref();
  });
}
