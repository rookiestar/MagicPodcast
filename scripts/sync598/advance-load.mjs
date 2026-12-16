#!/usr/bin/env node
// sync598 负载推进器：给 674 档库载 feed 推进代次，制造「数千新增、上万更新」。
//
//   daily   模式：每档 +2 新增、+15 修订，编号可被 3 整除的档换音频地址
//   history 模式：每档 +4 新增、+40 修订、全部换音频地址（对照 12-14 事件量级：
//           674 档 → 约 +2,700 新增、约 +27,000 修订；其中 33 档此前零单集的
//           大补档在导入演练中单独覆盖）
//
// 用法：node advance-load.mjs --rss http://127.0.0.1:18730 \
//         --scenario load-lib.json --mode daily|history --out advance.json

import { readFileSync, writeFileSync } from "node:fs";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  options: {
    rss: { type: "string", default: "http://127.0.0.1:18730" },
    scenario: { type: "string", required: true },
    mode: { type: "string", required: true },
    out: { type: "string", required: true },
    concurrency: { type: "string", default: "16" },
  },
});

const scenario = JSON.parse(readFileSync(values.scenario, "utf8"));
const mode = values.mode;
if (mode !== "daily" && mode !== "history") throw new Error("--mode must be daily or history");

const plan = scenario.podcasts.map((spec, index) => {
  const numericId = Number(spec.slug.replace("lib-", ""));
  if (mode === "daily") {
    return { slug: spec.slug, add: 2, update: 15, mutateAudio: numericId % 3 === 0 };
  }
  return { slug: spec.slug, add: 4, update: 40, mutateAudio: true };
});

const results = [];
const concurrency = Number(values.concurrency);
let cursor = 0;
async function worker() {
  for (;;) {
    const index = cursor;
    cursor += 1;
    if (index >= plan.length) return;
    const item = plan[index];
    try {
      const response = await fetch(new URL("/admin/advance", values.rss), {
        method: "POST",
        body: JSON.stringify(item),
        signal: AbortSignal.timeout(15_000),
      });
      results.push(await response.json());
    } catch (error) {
      results.push({ slug: item.slug, error: String(error.message ?? error) });
    }
  }
}
await Promise.all(Array.from({ length: concurrency }, worker));

const adds = plan.reduce((sum, row) => sum + row.add, 0);
const updates = plan.reduce((sum, row) => sum + row.update, 0);
writeFileSync(values.out, JSON.stringify({
  mode, feeds: plan.length, plannedAdds: adds, plannedUpdates: updates,
  applied: results.filter((row) => !row.error).length,
  errors: results.filter((row) => row.error).length,
  at: new Date().toISOString(),
}, null, 2));
console.error(`advance-load: ${mode} applied to ${plan.length} feeds (+${adds} new, ~${updates} updated)`);
