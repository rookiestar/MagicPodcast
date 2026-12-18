#!/usr/bin/env node
// lark-stub.mjs —— lark-cli 外部工具的零依赖本地桩（Node >= 20，禁用 npm 包）。
//
// 角色：
//   MagicPodcast 转录管线（backend/internal/processing）通过配置
//   processing.lark_cli 调用外部 lark-cli。本桩在隔离验证栈
//   （scripts/transcription666）中顶替真实 CLI：所有操作只落在
//   LARK_STUB_HOME 本地目录，零网络调用（不连 feishu.cn，也不监听端口），
//   用于证明「隔离栈对飞书真实写入为零」并驱动 result_unknown / 重试对账
//   等故障路径。
//
// 命令面（与 Go 侧调用点一一对应）：
//   auth status --json --verify                          feishu_drive_upload.go 鉴权预检
//   drive +upload --file <path> --as user --format json  uploadDriveFile
//   drive +download --file-token T --output ./n --overwrite --as user --format json
//                                                        audio_recovery.go 恢复下载
//   drive files list --as user --format json             feishu_retry.go findRetryDriveFile
//   minutes +upload --file-token T --as user --format json
//                                                        createMinute
//   minutes +detail --minute-tokens T --summary --chapter --keyword --transcript
//                     --overwrite --output-dir ./detail --as user --format json
//                                                        readMinute（真实写出转录等文件）
//   minutes minutes get --params '{"minute_token":T}' --as user --format json
//                                                        findRetryMinute
//   note +detail --note-id ID --as user --format json    captureNoteEnrichment
//   docs +fetch --doc T --doc-format xml --detail simple --as user --format json
//                                                        captureNoteEnrichment
//   whiteboard +query --whiteboard-token T --output_as image --output ./p --overwrite
//                      --as user                         captureWhiteboardPreview
//   docs +media-download --token T --output ./p --overwrite --as user
//                                                        captureMinutesImagePreview
//   未知子命令：非零退出 + stderr 使用说明（与真实 CLI 的失败形态一致）。
//
// 环境契约：
//   LARK_STUB_HOME            持久化状态目录（默认 /tmp/lark-stub-home）。
//                             state.json 记录 uploads/minutes/计数器/明细读取次数，
//                             blobs/<token> 保存上传文件字节（供 +download 复原）。
//   LARK_STUB_LOG             JSONL 调用日志路径：{ts, argv, exit, mode, resultSummary}。
//                             每次调用必记一行——这是「外部写入计数」的验收证据。
//   LARK_STUB_TRANSCRIPT_FILE 转录夹具文本；minutes +detail 时复制进 --output-dir。
//   LARK_STUB_SCENARIO        场景 JSON；未设置时回退 $LARK_STUB_HOME/scenario.json
//                             （不存在则全部成功路径）。
//
// 场景 JSON 字段：
//   {
//     "minutePendingReads": 0,          // 每个 minute 前 N 次 +detail 报 pending
//     "transcriptFile": "/path",        // 同 LARK_STUB_TRANSCRIPT_FILE
//     "summary": "## 核心观点\n\n……",   // artifacts.summary
//     "chapters":  [{"start_ms":0,"end_ms":60000,"title":"开场","summary":"…"}],
//     "keywords":  ["飞书妙记", "隔离验证"],
//     "noteSections": {                 // 生成智能纪要 XML（docs +fetch 内容）
//       "总结":   ["段落一", "段落二"],
//       "关键决策": ["决策一"],
//       "金句时刻": [{"quote":"「……」","explanation":"解释"}],
//       "相关链接": [{"title":"指南","url":"https://example.com/guide"}]
//     },
//     "noteDocument": "<h1>总结</h1>…", // 可选：整体覆盖自动生成的 XML
//     "whiteboardToken": "wbcnstub…",   // 非空则注入 <whiteboard token=…/> 并放行 +query
//     "imageTokens": ["filecnstub…"],   // docs +media-download 放行的图片 token
//     "authStatus": {...},              // 可选：覆盖 auth status 输出
//     "failRules": [                    // 故障注入（op 计数持久化，nth 为 1 基）
//       {"op":"drive+upload","nth":1,"mode":"wrote-then-fail"}
//       // mode: "exit1" | "stderr:<msg|符号名>" | "hang:<秒>" | "wrote-then-fail"
//       // 符号名: auth_expired|permission_denied|not_found|rate_limited|pending|
//       //        invalid|unknown（映射为规范 JSON 错误信封；以 { 开头则原样透传）
//     ]
//   }
//
// 关键语义：
//   - "wrote-then-fail"：先完成状态变更（登记上传文件/创建妙记/写出明细文件），
//     再以未知结果信封（type=network）非零退出——精确复现「外部写入已发生、
//     结果未知」，驱动 lark_*_result_unknown 与 feishu_retry.go 对账流程。
//   - "exit1" / "stderr:…" / "hang:…"：不执行任何状态变更即失败（写操作在
//     真实 CLI 中会先被鉴权/限流挡住，外部无写入）。
//   - 上传 token = sha256(内容 sha256 + 上传序号) 派生：同一文件重复上传可得
//     可区分的新 token（重复上传可检测），且对同一状态目录确定性可复现。
//   - stdout 恒为单个 JSON 文档，字段与 Go 解析器逐一核对：
//     parseDriveFileToken / parseMinuteIdentity / parseMinuteDetail /
//     parseNoteDocToken / parseDocsFetchContent / driveUploadAuthorizationError /
//     findRetryDriveFile / findRetryMinute。

import nodePath from "node:path";
import nodeFs from "node:fs";
import nodeCrypto from "node:crypto";
import nodeZlib from "node:zlib";

const BOOL_FLAGS = new Set([
  "--summary", "--chapter", "--keyword", "--transcript", "--overwrite",
  "--verify", "--json", "--help",
]);

const SYMBOLIC_ERRORS = {
  auth_expired: {
    type: "authentication", code: 99991663,
    message: "user login required or token expired",
  },
  permission_denied: {
    type: "permission_denied", code: 2091005,
    message: "user permission is insufficient",
  },
  not_found: {
    type: "not_found", code: 99991672,
    message: "resource not found or deleted",
  },
  rate_limited: {
    type: "rate_limit", code: 99991400,
    message: "rate limit exceeded, please retry later",
  },
  pending: {
    type: "minutes_processing", code: 99991671,
    message: "transcript not ready",
  },
  invalid: {
    type: "invalid_request", code: 99991665,
    message: "unsupported request",
  },
  unknown: {
    type: "network", code: 1254001,
    message: "network error, write result unknown",
  },
};

const HOST = "stub-local.feishu.cn";

const DEFAULT_SUMMARY =
  "## 核心观点\n\n本纪要由 lark-stub 在隔离验证栈中生成，用于核对解析器字段。\n\n" +
  "## 后续动作\n\n所有外部写入均记录于桩调用日志，未触碰真实飞书。";

const DEFAULT_CHAPTERS = [
  { start_ms: 0, end_ms: 60000, title: "开场", summary: "介绍本期主题与嘉宾。" },
  { start_ms: 60000, end_ms: 180000, title: "隔离验证方案", summary: "说明本地桩如何顶替真实飞书调用。" },
];

const DEFAULT_KEYWORDS = ["飞书妙记", "隔离验证", "lark-stub"];

const DEFAULT_NOTE_SECTIONS = {
  总结: ["本纪要由 lark-stub 在隔离验证栈中自动生成，仅用于解析器字段核对。"],
  关键决策: [
    "采用本地桩替代真实飞书调用，转录写入全部留痕。",
    "验证结论以 Go 解析器实际接受为准。",
  ],
  金句时刻: [
    { quote: "「验证要落在真实解析器上，而不是桩的自觉上。」", explanation: "强调以解析器实测为准。" },
  ],
  相关链接: [{ title: "验证说明", url: "https://example.com/magicpodcast-verify" }],
};

// 默认转录夹具：元数据行 + Keywords 行 + 单调时间轴分段，
// 可被 processing.parseTranscriptSegments / validTranscriptPreamble 直接解析。
const DEFAULT_TRANSCRIPT = [
  "2026-12-19 10:00:00 GMT+8|31min 40s",
  "Keywords:",
  "妙记 播客 隔离验证",
  "",
  "主持人 00:00:01.000",
  "欢迎大家收听本期节目，我们今天聊聊转录管线的隔离验证。",
  "",
  "嘉宾 00:01:30.500",
  "好的，我先介绍本地桩如何顶替真实的飞书妙记调用。",
  "",
  "主持人 00:05:00",
  "那我们开始第一个话题。",
].join("\n") + "\n";

function sha256Hex(text) {
  return nodeCrypto.createHash("sha256").update(text, "utf8").digest("hex");
}

function deterministicLogID(seed) {
  return sha256Hex("logid:" + seed).slice(0, 24).toUpperCase();
}

function stubToken(seed, prefix) {
  return prefix + "stub" + sha256Hex("token:" + seed).slice(0, 20);
}

function sleepSync(milliseconds) {
  if (milliseconds > 0) {
    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, milliseconds);
  }
}

function errorEnvelope(symbolicOrJSON, seed) {
  const payload = String(symbolicOrJSON ?? "unknown").trim();
  if (payload.startsWith("{")) {
    return payload; // 原样透传调用方提供的 JSON 信封
  }
  const known = SYMBOLIC_ERRORS[payload] ?? SYMBOLIC_ERRORS.unknown;
  return JSON.stringify({
    ok: false,
    error: {
      type: known.type,
      code: known.code,
      log_id: deterministicLogID(seed),
      message: known.message,
    },
  });
}

// 极小 PNG 生成（2x2 RGB）：Go 侧 sniffManagedImage 走 http.DetectContentType
// + png.DecodeConfig，因此画板/图片预览必须是结构正确的 PNG。
function makePNG(width = 2, height = 2) {
  const table = new Int32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) {
      c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    }
    table[n] = c;
  }
  const crc32 = (buffer) => {
    let c = 0xffffffff;
    for (const byte of buffer) {
      c = table[(c ^ byte) & 0xff] ^ (c >>> 8);
    }
    return (c ^ 0xffffffff) >>> 0;
  };
  const chunk = (type, data) => {
    const length = Buffer.alloc(4);
    length.writeUInt32BE(data.length);
    const body = Buffer.concat([Buffer.from(type, "ascii"), data]);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(crc32(body));
    return Buffer.concat([length, body, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8;  // bit depth
  ihdr[9] = 2;  // truecolor RGB
  const rows = [];
  for (let y = 0; y < height; y++) {
    const row = Buffer.alloc(1 + width * 3);
    for (let x = 0; x < width; x++) {
      row[1 + x * 3] = 0x33;
      row[2 + x * 3] = 0x66;
      row[3 + x * 3] = 0x99;
    }
    rows.push(row);
  }
  const idat = nodeZlib.deflateSync(Buffer.concat(rows));
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", ihdr),
    chunk("IDAT", idat),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}

class StubFailure extends Error {
  constructor(symbolic, message) {
    super(message ?? symbolic);
    this.symbolic = symbolic;
  }
}

function fail(symbolic, message) {
  throw new StubFailure(symbolic, message);
}

class StubContext {
  constructor(argv) {
    this.argv = argv;
    this.home = process.env.LARK_STUB_HOME?.trim() || "/tmp/lark-stub-home";
    this.logPath = process.env.LARK_STUB_LOG?.trim() || "";
    this.cwd = process.cwd();
    this.state = new StubState(this.home);
    this.scenario = this.loadScenario();
    this.opKey = this.deriveOpKey();
  }

  loadScenario() {
    const explicit = process.env.LARK_STUB_SCENARIO?.trim() || "";
    for (const candidate of [explicit, nodePath.join(this.home, "scenario.json")]) {
      if (!candidate) continue;
      try {
        const parsed = JSON.parse(nodeFs.readFileSync(candidate, "utf8"));
        if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) return parsed;
      } catch {
        continue;
      }
    }
    return {};
  }

  deriveOpKey() {
    const words = [];
    for (const arg of this.argv) {
      if (arg.startsWith("--")) break;
      words.push(arg);
    }
    return words.join(" ") || "(none)";
  }

  opToken() {
    return this.opKey.replaceAll(" ", "");
  }

  flags() {
    const flags = { _: [] };
    for (let index = 0; index < this.argv.length; index++) {
      const arg = this.argv[index];
      if (arg.startsWith("--")) {
        if (BOOL_FLAGS.has(arg)) {
          flags[arg.slice(2)] = true;
        } else {
          flags[arg.slice(2)] = this.argv[index + 1] ?? "";
          index++;
        }
      } else {
        flags._.push(arg);
      }
    }
    return flags;
  }

  transcriptContent() {
    // 场景级 transcriptFile 优先于栈常驻 env：env 只是未指定场景时的缺省。
    const fromScenario = typeof this.scenario.transcriptFile === "string"
      ? this.scenario.transcriptFile.trim()
      : "";
    const source = fromScenario || process.env.LARK_STUB_TRANSCRIPT_FILE?.trim() || "";
    if (source) {
      try {
        return nodeFs.readFileSync(source, "utf8");
      } catch {
        fail("invalid", `transcript fixture unreadable: ${source}`);
      }
    }
    return DEFAULT_TRANSCRIPT;
  }

  pendingReads() {
    const value = Number(this.scenario.minutePendingReads ?? 0);
    return Number.isFinite(value) && value > 0 ? Math.floor(value) : 0;
  }

  matchFailRule(counter) {
    const rules = Array.isArray(this.scenario.failRules) ? this.scenario.failRules : [];
    const normalized = this.opToken();
    for (const rule of rules) {
      if (!rule || typeof rule.op !== "string") continue;
      if (rule.op.replaceAll(" ", "") !== normalized) continue;
      if (rule.nth !== undefined && rule.nth !== null && Number(rule.nth) !== counter) continue;
      return rule;
    }
    return null;
  }
}

class StubState {
  constructor(home) {
    this.home = home;
    this.path = nodePath.join(home, "state.json");
    this.lockPath = nodePath.join(home, "state.lock");
    this.data = null;
  }

  ensureHome() {
    nodeFs.mkdirSync(this.home, { recursive: true });
    nodeFs.mkdirSync(nodePath.join(this.home, "blobs"), { recursive: true, mode: 0o700 });
  }

  // mkdir 互斥锁：隔离栈并发 5，多个桩进程可能同时改写 state.json。
  withLock(fn) {
    this.ensureHome();
    const started = Date.now();
    for (;;) {
      try {
        nodeFs.mkdirSync(this.lockPath);
        break;
      } catch {
        if (Date.now() - started > 15000) {
          // 超过 15s 视为僵锁，破除后继续尝试；30s 放弃。
          try { nodeFs.rmdirSync(this.lockPath); } catch { /* 忽略 */ }
          if (Date.now() - started > 30000) {
            fail("unknown", "lark-stub state lock timeout");
          }
        }
        sleepSync(50);
      }
    }
    try {
      this.load();
      const result = fn();
      this.save();
      return result;
    } finally {
      try { nodeFs.rmdirSync(this.lockPath); } catch { /* 忽略 */ }
    }
  }

  load() {
    try {
      this.data = JSON.parse(nodeFs.readFileSync(this.path, "utf8"));
    } catch {
      this.data = {};
    }
    this.data.version ??= 1;
    this.data.counters ??= {};
    this.data.uploads ??= [];
    this.data.minutes ??= [];
    this.data.noteImages ??= [];
    this.data.detailReads ??= {};
  }

  save() {
    const tmp = this.path + ".tmp";
    nodeFs.writeFileSync(tmp, JSON.stringify(this.data, null, 2) + "\n", { mode: 0o600 });
    nodeFs.renameSync(tmp, this.path);
  }

  bump(opKey) {
    this.data.counters[opKey] = (this.data.counters[opKey] ?? 0) + 1;
    return this.data.counters[opKey];
  }
}

function resolveAgainstCwd(value, label) {
  if (!value) fail("invalid", `missing required ${label ?? "path"} argument`);
  return nodePath.resolve(process.cwd(), value);
}

function findUpload(state, token) {
  return state.uploads.find((item) => item.token === token) ?? null;
}

function findMinute(state, token) {
  return state.minutes.find((item) => item.token === token) ?? null;
}

function escapeXML(value) {
  return String(value)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

function asList(value) {
  if (Array.isArray(value)) return value;
  if (value === undefined || value === null) return [];
  return [value];
}

// ---- 各子命令实现（返回 {output, summary}） ----

function runAuthStatus(ctx) {
  const override = ctx.scenario.authStatus;
  const output = override && typeof override === "object"
    ? JSON.stringify(override)
    : JSON.stringify({
        identities: {
          user: {
            status: "ready",
            available: true,
            verified: true,
            scope: "drive:file:upload",
          },
        },
      });
  return { output, summary: "auth user=ready verified=true" };
}

function runDriveUpload(ctx, flags) {
  const filePath = resolveAgainstCwd(flags.file, "--file");
  let content;
  try {
    content = nodeFs.readFileSync(filePath);
  } catch {
    fail("not_found", `file not found: ${flags.file}`);
  }
  const state = ctx.state.data;
  const seq = state.uploads.length + 1;
  const digest = nodeCrypto.createHash("sha256").update(content).digest("hex");
  // token 由 内容 sha256 + 上传序号 派生：同内容重复上传得到可区分新 token。
  const token = stubToken(digest + ":" + seq, "boxcn");
  const name = nodePath.basename(filePath);
  nodeFs.writeFileSync(nodePath.join(ctx.home, "blobs", token), content, { mode: 0o600 });
  state.uploads.push({
    seq,
    name,
    size: content.length,
    sha256: digest,
    token,
    uploadedAt: new Date().toISOString(),
  });
  return {
    output: JSON.stringify({ file_token: token }),
    summary: `uploaded seq=${seq} name=${name} bytes=${content.length} sha256=${digest.slice(0, 12)} token=${token}`,
  };
}

function runDriveDownload(ctx, flags) {
  const token = String(flags["file-token"] ?? "");
  const upload = findUpload(ctx.state.data, token);
  if (!upload) fail("not_found", `unknown file token: ${token}`);
  let content;
  try {
    content = nodeFs.readFileSync(nodePath.join(ctx.home, "blobs", token));
  } catch {
    fail("not_found", `blob missing for token: ${token}`);
  }
  const outputPath = resolveAgainstCwd(flags.output, "--output");
  nodeFs.mkdirSync(nodePath.dirname(outputPath), { recursive: true });
  nodeFs.writeFileSync(outputPath, content, { mode: 0o600 });
  return {
    output: JSON.stringify({ ok: true }),
    summary: `downloaded bytes=${content.length} to ${nodePath.basename(outputPath)}`,
  };
}

function runDriveFilesList(ctx) {
  const files = ctx.state.data.uploads.map((item) => ({
    name: item.name,
    token: item.token,
    type: "file",
  }));
  return {
    output: JSON.stringify({ ok: true, data: { has_more: false, files } }),
    summary: `files=${files.length}`,
  };
}

function runMinutesUpload(ctx, flags) {
  const fileToken = String(flags["file-token"] ?? "");
  const state = ctx.state.data;
  const upload = findUpload(state, fileToken);
  if (!upload) {
    // 真实服务端接受任何语法有效的 token；桩对未知 token 记名合成条目，
    // 不报 404（避免桩自身状态丢失把隔离流程伪装成远端失败）。
    state.uploads.push({
      seq: state.uploads.length + 1,
      token: fileToken,
      name: `synthetic-${fileToken.slice(0, 12)}`,
      size: 0,
      sha256: "",
      synthetic: true,
      createdAt: new Date().toISOString(),
    });
  }
  const known = findUpload(state, fileToken);
  const seq = state.minutes.length + 1;
  const minuteToken = stubToken(fileToken + ":minute:" + seq, "obcn");
  const title = known.name.replace(/\.[^./\\]+$/, "") || known.name || "synthetic";
  const url = `https://${HOST}/minutes/${minuteToken}`;
  state.minutes.push({
    seq,
    token: minuteToken,
    url,
    title,
    fileToken,
    noteId: stubToken(fileToken + ":note:" + seq, "notestub"),
    docToken: stubToken(fileToken + ":doc:" + seq, "docxstub"),
    createdAt: new Date().toISOString(),
  });
  return {
    output: JSON.stringify({ minute_url: url }),
    summary: `minute seq=${seq} title=${title} token=${minuteToken}`,
  };
}

function runMinutesDetail(ctx, flags) {
  const requested = String(flags["minute-tokens"] ?? "")
    .split(",")
    .map((item) => item.trim())
    .filter(Boolean);
  if (requested.length === 0) fail("invalid", "missing --minute-tokens");
  const state = ctx.state.data;
  const outputDir = nodePath.resolve(ctx.cwd, String(flags["output-dir"] ?? "./detail"));
  const pendingLimit = ctx.pendingReads();
  const entries = [];
  let written = 0;
  for (const token of requested) {
    const minute = findMinute(state, token);
    if (!minute) {
      entries.push({
        minute_token: token,
        error: { type: "not_found", code: 99991672, message: "minute not found or deleted" },
      });
      continue;
    }
    const reads = (state.detailReads[token] ?? 0) + 1;
    state.detailReads[token] = reads;
    if (reads <= pendingLimit) {
      // pending 读取：不写任何文件，与 Go 测试夹具形态一致（error 传 pending 文案）。
      entries.push({ minute_token: token, error: "transcript not ready" });
      continue;
    }
    nodeFs.mkdirSync(outputDir, { recursive: true, mode: 0o700 });
    const transcriptPath = nodePath.join(outputDir, "transcript.txt");
    nodeFs.writeFileSync(transcriptPath, ctx.transcriptContent(), { mode: 0o600 });
    const summaryText = String(ctx.scenario.summary ?? DEFAULT_SUMMARY);
    const chapters = Array.isArray(ctx.scenario.chapters) ? ctx.scenario.chapters : DEFAULT_CHAPTERS;
    const keywords = Array.isArray(ctx.scenario.keywords) ? ctx.scenario.keywords : DEFAULT_KEYWORDS;
    nodeFs.writeFileSync(nodePath.join(outputDir, "summary.md"), summaryText, { mode: 0o600 });
    nodeFs.writeFileSync(
      nodePath.join(outputDir, "chapters.json"),
      JSON.stringify(chapters, null, 2) + "\n",
      { mode: 0o600 },
    );
    nodeFs.writeFileSync(
      nodePath.join(outputDir, "keywords.json"),
      JSON.stringify(keywords, null, 2) + "\n",
      { mode: 0o600 },
    );
    written += 4;
    // transcript_file 相对工作目录（run 目录）报告，如 "detail/transcript.txt"。
    const relative = nodePath.relative(ctx.cwd, transcriptPath).split(nodePath.sep).join("/");
    entries.push({
      minute_token: token,
      note_id: minute.noteId,
      artifacts: { summary: summaryText, chapters, keywords, transcript_file: relative },
    });
  }
  return {
    output: JSON.stringify({ data: { minutes: entries } }, null, 2),
    summary: `entries=${entries.length} pendingLimit=${pendingLimit} files=${written}`,
  };
}

function runMinutesGet(ctx, flags) {
  let requested = "";
  try {
    const params = JSON.parse(String(flags.params ?? "{}"));
    requested = String(params.minute_token ?? "");
  } catch {
    fail("invalid", "--params is not valid JSON");
  }
  if (!requested) fail("invalid", "missing minute_token in --params");
  const minute = findMinute(ctx.state.data, requested);
  if (!minute) fail("not_found", `minute not found: ${requested}`);
  return {
    output: JSON.stringify({
      ok: true,
      data: { minute: { title: minute.title, token: minute.token } },
    }),
    summary: `minute=${minute.token} title=${minute.title}`,
  };
}

function runNoteDetail(ctx, flags) {
  const noteId = String(flags["note-id"] ?? "");
  const minute = ctx.state.data.minutes.find((item) => item.noteId === noteId);
  if (!minute) fail("not_found", `note not found: ${noteId}`);
  return {
    output: JSON.stringify({ note_doc_token: minute.docToken }),
    summary: `note=${noteId} doc=${minute.docToken}`,
  };
}

function buildNoteDocument(ctx) {
  if (typeof ctx.scenario.noteDocument === "string" && ctx.scenario.noteDocument.trim()) {
    return ctx.scenario.noteDocument;
  }
  const sections = ctx.scenario.noteSections && typeof ctx.scenario.noteSections === "object"
    ? ctx.scenario.noteSections
    : DEFAULT_NOTE_SECTIONS;
  const parts = [];
  const whiteboardToken = String(ctx.scenario.whiteboardToken ?? "").trim();
  parts.push("<h1>总结</h1>");
  if (whiteboardToken) parts.push(`<whiteboard token="${escapeXML(whiteboardToken)}"/>`);
  for (const item of asList(sections["总结"])) {
    parts.push(`<p>${escapeXML(item)}</p>`);
  }
  if (sections["智能章节"] !== undefined) {
    parts.push("<h1>智能章节</h1>");
    for (const item of asList(sections["智能章节"])) parts.push(`<p>${escapeXML(item)}</p>`);
  }
  parts.push("<h1>关键决策</h1>");
  const decisions = asList(sections["关键决策"]);
  if (decisions.length > 0) {
    parts.push("<ul>");
    for (const item of decisions) parts.push(`<li>${escapeXML(item)}</li>`);
    parts.push("</ul>");
  }
  parts.push("<h1>金句时刻</h1>");
  for (const quote of asList(sections["金句时刻"])) {
    // 与真实妙记文档一致：引句用 <p>「…」</p>，解释段落以「——」开头，
    // 走 processing.extractParagraphQuotes 的配对解析路径。
    if (typeof quote === "string") {
      parts.push(`<p>${escapeXML(quote)}</p>`);
      continue;
    }
    parts.push(`<p>${escapeXML(quote?.quote ?? "")}</p>`);
    if (quote?.explanation) parts.push(`<p>—— ${escapeXML(quote.explanation)}</p>`);
  }
  parts.push("<h1>相关链接</h1>");
  for (const link of asList(sections["相关链接"])) {
    const entry = typeof link === "string" ? { url: link } : link;
    parts.push(
      `<p><a href="${escapeXML(entry.url)}">${escapeXML(entry.title ?? entry.url)}</a></p>`,
    );
  }
  return parts.join("\n");
}

function runDocsFetch(ctx, flags) {
  const docToken = String(flags.doc ?? "");
  const minute = ctx.state.data.minutes.find((item) => item.docToken === docToken);
  if (!minute) fail("not_found", `unknown doc token: ${docToken}`);
  const document = buildNoteDocument(ctx);
  // 记录文档引用的画板/图片 token，供 whiteboard +query 与 docs +media-download 放行。
  const referenced = new Set(ctx.state.data.noteImages);
  for (const match of document.matchAll(/<whiteboard\b[^>]*\btoken="([^"]+)"/g)) {
    referenced.add(match[1]);
  }
  for (const match of document.matchAll(/<img\b[^>]*\bsrc="([^"]+)"/g)) {
    referenced.add(match[1]);
  }
  ctx.state.data.noteImages = [...referenced];
  return {
    output: JSON.stringify({ data: { document: { content: document } } }),
    summary: `doc=${docToken} contentBytes=${Buffer.byteLength(document)} mediaRefs=${ctx.state.data.noteImages.length}`,
  };
}

function runWhiteboardQuery(ctx, flags) {
  const token = String(flags["whiteboard-token"] ?? "");
  const known = ctx.scenario.whiteboardToken === token ||
    ctx.state.data.noteImages.includes(token);
  if (!known) fail("not_found", `unknown whiteboard token: ${token}`);
  return writeImageOutput(ctx, flags, token, "whiteboard");
}

function runDocsMediaDownload(ctx, flags) {
  const token = String(flags.token ?? "");
  const known = (Array.isArray(ctx.scenario.imageTokens) && ctx.scenario.imageTokens.includes(token)) ||
    ctx.state.data.noteImages.includes(token);
  if (!known) fail("not_found", `unknown media token: ${token}`);
  return writeImageOutput(ctx, flags, token, "image");
}

function writeImageOutput(ctx, flags, token, label) {
  const outputPath = resolveAgainstCwd(flags.output, "--output");
  nodeFs.mkdirSync(nodePath.dirname(outputPath), { recursive: true });
  const png = makePNG();
  nodeFs.writeFileSync(outputPath, png, { mode: 0o600 });
  return {
    output: JSON.stringify({ ok: true }),
    summary: `${label} token=${token} bytes=${png.length} to ${nodePath.basename(outputPath)}`,
  };
}

// ---- 故障注入计划 ----

function planFailRule(ctx, rule, counter) {
  const mode = String(rule.mode ?? "exit1");
  if (mode === "wrote-then-fail") {
    return { kind: "wrote-then-fail", exit: 1 };
  }
  if (mode === "exit1") {
    return { kind: "silent", exit: 1, summary: `failRule exit1 #${counter}` };
  }
  if (mode.startsWith("stderr:")) {
    return {
      kind: "stderr",
      payload: errorEnvelope(mode.slice(7), `${ctx.opKey}:${counter}`),
      exit: 1,
      summary: `failRule stderr:${mode.slice(7)} #${counter}`,
    };
  }
  if (mode.startsWith("hang:")) {
    const seconds = Math.min(Math.max(Number(mode.slice(5)) || 0, 0), 600);
    return {
      kind: "hang",
      seconds: Math.round(seconds * 1000),
      exit: 1,
      summary: `failRule hang:${seconds}s #${counter}`,
    };
  }
  return {
    kind: "stderr",
    payload: errorEnvelope("unknown", `${ctx.opKey}:${counter}`),
    exit: 1,
    summary: `failRule ${mode} #${counter}`,
  };
}

// ---- 主流程 ----

function usage() {
  return [
    "lark-stub: local lark-cli stub for the isolated transcription verification stack.",
    "usage: lark-stub <auth|drive|minutes|note|docs|whiteboard> ...",
    "see scripts/transcription666/lark-stub.mjs header for the env contract.",
  ].join("\n");
}

function perform(ctx) {
  const argv = ctx.argv;
  const command = argv[0];
  const sub = argv[1] ?? "";
  const flags = ctx.flags();
  switch (command) {
    case "auth":
      if (sub !== "status") fail("invalid", `unknown auth subcommand: ${sub}`);
      return runAuthStatus(ctx);
    case "drive":
      if (sub === "+upload") return runDriveUpload(ctx, flags);
      if (sub === "+download") return runDriveDownload(ctx, flags);
      if (sub === "files" && argv[2] === "list") return runDriveFilesList(ctx);
      fail("invalid", `unknown drive subcommand: ${sub} ${argv[2] ?? ""}`.trim());
      break;
    case "minutes":
      if (sub === "+upload") return runMinutesUpload(ctx, flags);
      if (sub === "+detail") return runMinutesDetail(ctx, flags);
      if (sub === "minutes" && argv[2] === "get") return runMinutesGet(ctx, flags);
      fail("invalid", `unknown minutes subcommand: ${sub} ${argv[2] ?? ""}`.trim());
      break;
    case "note":
      if (sub === "+detail") return runNoteDetail(ctx, flags);
      fail("invalid", `unknown note subcommand: ${sub}`);
      break;
    case "docs":
      if (sub === "+fetch") return runDocsFetch(ctx, flags);
      if (sub === "+media-download") return runDocsMediaDownload(ctx, flags);
      fail("invalid", `unknown docs subcommand: ${sub}`);
      break;
    case "whiteboard":
      if (sub === "+query") return runWhiteboardQuery(ctx, flags);
      fail("invalid", `unknown whiteboard subcommand: ${sub}`);
      break;
    default:
      break;
  }
  // 未知命令：与真实 CLI 一致——stderr 使用说明 + 非零退出（无 JSON 信封）。
  process.stderr.write(usage() + "\n");
  return { usageExit: 2, summary: `unknown command: ${command ?? "(none)"}` };
}

function appendLog(ctx, exit, mode, summary) {
  if (!ctx.logPath) return;
  const line = JSON.stringify({
    ts: new Date().toISOString(),
    argv: ctx.argv,
    exit,
    mode,
    resultSummary: summary,
  }) + "\n";
  try {
    nodeFs.mkdirSync(nodePath.dirname(ctx.logPath), { recursive: true });
    nodeFs.appendFileSync(ctx.logPath, line, { mode: 0o600 });
  } catch {
    // 日志失败不改变命令结果；调用日志属于验收证据而非业务路径。
  }
}

function main() {
  const ctx = new StubContext(process.argv.slice(2));
  let exit = 0;
  let mode = "ok";
  let summary = "";
  let plan = null;
  try {
    // 计数器自增 + failRule 匹配必须在状态锁内完成，保证 nth 语义跨进程确定。
    ctx.state.withLock(() => {
      const counter = ctx.state.bump(ctx.opKey);
      const rule = ctx.matchFailRule(counter);
      plan = rule ? planFailRule(ctx, rule, counter) : null;
      if (plan && plan.kind !== "wrote-then-fail") {
        // exit1 / stderr / hang：真实 CLI 会在写入前被挡住，这里不做任何状态变更。
        exit = plan.exit;
        mode = plan.kind;
        summary = plan.summary;
        return;
      }
      const result = perform(ctx);
      if (result.usageExit) {
        exit = result.usageExit;
        mode = "usage";
        summary = result.summary;
        plan = null;
        return;
      }
      summary = result.summary;
      if (plan) {
        // wrote-then-fail：变更已提交，再以未知结果信封失败。
        exit = plan.exit;
        mode = "wrote-then-fail";
        summary += " [wrote-then-fail]";
      }
      process.stdout.write(result.output.endsWith("\n") ? result.output : result.output + "\n");
    });
  } catch (error) {
    if (error instanceof StubFailure) {
      process.stderr.write(errorEnvelope(error.symbolic, ctx.opKey) + "\n");
      exit = 1;
      mode = `stderr:${error.symbolic}`;
      summary = `error ${error.symbolic}: ${error.message}`;
    } else {
      process.stderr.write(`lark-stub internal error: ${error?.message ?? error}\n`);
      exit = 3;
      mode = "internal-error";
      summary = `internal: ${error?.message ?? error}`;
    }
    plan = null;
  }
  if (mode === "silent") {
    // exit1：不产生任何输出。
  } else if (mode === "hang") {
    sleepSync(plan?.seconds ?? 0);
    process.stderr.write(errorEnvelope("unknown", ctx.opKey) + "\n");
  } else if (mode === "stderr") {
    process.stderr.write((plan?.payload ?? errorEnvelope("unknown", ctx.opKey)) + "\n");
  } else if (mode === "wrote-then-fail") {
    process.stderr.write(errorEnvelope("unknown", `${ctx.opKey}:wrote`) + "\n");
  }
  appendLog(ctx, exit, mode, summary);
  process.exit(exit);
}

main();
