#!/usr/bin/env node
// 从场景 JSON 生成 OPML 导入文件（合成节目，feed 指向受控 RSS 源）。
//
// 用法：
//   node scripts/sync598/make-opml.mjs --scenario <scenario.json> --rss-base http://127.0.0.1:18730 \
//     --out /path/to/import-33.opml [--slugs a,b,c] [--out-slugs /path/to/slugs.json]
//
// --slugs 选子集（用于 32+1 分批重放）；--out-slugs 把本批 slug 顺序写成 JSON 供驱动器使用。

import { readFileSync, writeFileSync } from "node:fs";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  options: {
    scenario: { type: "string", required: true },
    "rss-base": { type: "string", required: true },
    out: { type: "string", required: true },
    slugs: { type: "string" },
    "out-slugs": { type: "string" },
  },
});

const scenario = JSON.parse(readFileSync(values.scenario, "utf8"));
const wanted = values.slugs ? new Set(values.slugs.split(",").map((s) => s.trim())) : null;
const podcasts = scenario.podcasts.filter((p) => !wanted || wanted.has(p.slug));
if (!podcasts.length) throw new Error("no podcasts selected");

const esc = (text) => text.replaceAll("&", "&amp;").replaceAll("<", "&lt;")
  .replaceAll(">", "&gt;").replaceAll('"', "&quot;");

const outlines = podcasts.map((p, index) =>
  `  <outline text="${esc(p.title ?? p.slug)}" title="${esc(p.title ?? p.slug)}">
    <outline type="rss" text="${esc(p.title ?? p.slug)}" xmlUrl="${values["rss-base"]}/feed/${p.slug}.xml" htmlUrl="${values["rss-base"]}/page/${p.slug}" sync598-index="${index}"/>
  </outline>`);

const opml = `<?xml version="1.0" encoding="UTF-8"?>
<opml version="2.0">
  <head><title>sync598 隔离验证导入（合成数据）</title><dateCreated>${new Date().toUTCString()}</dateCreated></head>
  <body>
${outlines.join("\n")}
  </body>
</opml>
`;
writeFileSync(values.out, opml);
writeFileSync(values["out-slugs"] ?? `${values.out}.slugs.json`,
  JSON.stringify(podcasts.map((p) => p.slug), null, 2));
console.error(`make-opml: wrote ${podcasts.length} outlines to ${values.out}`);
