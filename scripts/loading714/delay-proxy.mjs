#!/usr/bin/env node
// 慢后端代理：把前端（服务端取数与浏览器代理）指向本代理，再由代理转发
// 到真实后端，对匹配的路径注入延迟或直接失败。用于 #714 加载体验场景。
//
// 用法：
//   node scripts/loading714/delay-proxy.mjs --port 18315 --target http://127.0.0.1:18314 \
//     --config /tmp/loading714/delays.json
//
// 配置文件（每次请求重新读取，便于运行中切换）：
//   { "/api/v1/podcasts": 3200, "/api/v1/tags": "abort" }
// 数值 = 注入延迟毫秒；"abort" = 直接 503。

import { readFileSync } from "node:fs";
import http from "node:http";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  options: {
    port: { type: "string", default: "18315" },
    target: { type: "string", required: true },
    config: { type: "string", default: "" },
  },
});

const target = new URL(values.target);

function readConfig() {
  if (!values.config) return {};
  try {
    const stats = readFileSync(values.config, "utf8");
    return JSON.parse(stats);
  } catch {
    return {};
  }
}

const server = http.createServer(async (req, res) => {
  const config = readConfig();
  const rules = Object.entries(config);
  const pathname = new URL(req.url, target).pathname;
  const matched = rules.sort(([a], [b]) => b.length - a.length)
    .find(([path]) => pathname === path || (path.endsWith("/") && pathname.startsWith(path)));
  const started = Date.now();
  if (matched && matched[1] === "abort") {
    res.writeHead(503, { "content-type": "application/json" });
    res.end(JSON.stringify({ success: false, error: { code: "scenario_abort", message: "delay-proxy abort" } }));
    console.log(`[delay-proxy] ${req.url} -> 503 (abort)`);
    return;
  }
  if (matched && typeof matched[1] === "number") {
    await new Promise((r) => setTimeout(r, matched[1]));
  }
  const proxyReq = http.request(
    {
      hostname: target.hostname,
      port: target.port,
      path: req.url,
      method: req.method,
      headers: { ...req.headers, host: `${target.hostname}:${target.port}` },
    },
    (proxyRes) => {
      res.writeHead(proxyRes.statusCode ?? 502, proxyRes.headers);
      proxyRes.pipe(res);
      const ms = Date.now() - started;
      if (matched) console.log(`[delay-proxy] ${req.url} -> ${proxyRes.statusCode} (+${ms}ms, rule ${matched[1]}ms)`);
    },
  );
  proxyReq.on("error", (error) => {
    res.writeHead(502, { "content-type": "application/json" });
    res.end(JSON.stringify({ success: false, error: { code: "proxy_error", message: String(error) } }));
  });
  req.pipe(proxyReq);
});

// 跨场景仍会复用前端连接，避免在慢响应与下一轮请求交界处关闭空闲连接。
server.keepAliveTimeout = 65_000;

server.listen(Number(values.port), "127.0.0.1", () => {
  console.log(`[delay-proxy] listening on 127.0.0.1:${values.port} -> ${values.target}`);
});
