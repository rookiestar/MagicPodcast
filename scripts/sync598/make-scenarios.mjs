#!/usr/bin/env node
// 生成 sync598 验证场景。所有数字用于对照 #598 的调查规模，均为合成数据，
// 不包含任何真实节目内容；规模数字注明对照来源，不写死为业务逻辑。
//
// 用法：node scripts/sync598/make-scenarios.mjs --out-dir /path/to/scenarios
// 产物：
//   import33.json   33 档、共 6,670 集（对照 2026-12-14 事件：33 档新增 6,670 集）
//   counting.json   共 8,541 集 = 常规 7,941 + 冲突样例 600（226/48/52/274，
//                   对照 #598「实际新增 8,541、汇总 7,941、差额 600」）
//
// 命名对照说明（脱敏）：真实节目名不出现在场景里，只用规模类别名。

import { writeFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { parseArgs } from "node:util";

// 把 total 分成 count 份大小在 [min, max] 的确定性分布（最大余数法）。
function distribute(total, count, min, max) {
  if (count * min > total || count * max < total) {
    throw new Error(`cannot distribute ${total} over ${count} podcasts in [${min},${max}]`);
  }
  const rng = (() => {
    let a = 0x9e3779b9;
    return () => {
      a ^= a << 13; a >>>= 0;
      a ^= a >> 17;
      a ^= a << 5; a >>>= 0;
      return a / 4294967296;
    };
  })();
  const sizes = Array.from({ length: count }, () => min + Math.floor(rng() * (max - min + 1)));
  let diff = total - sizes.reduce((a, b) => a + b, 0);
  const order = Array.from({ length: count }, (_, i) => i).sort((a, b) => sizes[b] - sizes[a]);
  let cursor = 0;
  while (diff !== 0) {
    const i = order[cursor % count];
    if (diff > 0 && sizes[i] < max) { sizes[i] += 1; diff -= 1; }
    else if (diff < 0 && sizes[i] > min) { sizes[i] -= 1; diff += 1; }
    cursor += 1;
    if (cursor > 1_000_000) throw new Error("distribution did not converge");
  }
  return sizes;
}

function pad2(n) { return String(n).padStart(2, "0"); }

const { values } = parseArgs({ options: { "out-dir": { type: "string", required: true } } });
mkdirSync(values["out-dir"], { recursive: true });

// ---------- 场景一：33 档导入重放（对照 6,670 集） ----------

// 结构：1 档乱序千集样刊(1201) + 5 档换址样刊(各100) + 1 档断流样刊(60)
//      + 26 档常规样刊（规模确定性分布，合计 4,909）。
const importPodcasts = [
  { slug: "big-1201", title: "乱序千集样刊", episodes: 1201, order: "shuffled" },
];
for (let i = 1; i <= 5; i += 1) {
  importPodcasts.push({ slug: `mutator-${pad2(i)}`, title: `换址样刊 ${pad2(i)}`, episodes: 100 });
}
importPodcasts.push({ slug: "dropper-01", title: "断流样刊", episodes: 60 });
const regularTotal = 6670 - 1201 - 500 - 60;
const regularSizes = distribute(regularTotal, 26, 120, 260);
regularSizes.forEach((episodes, i) => {
  importPodcasts.push({ slug: `reg-${pad2(i + 1)}`, title: `常规样刊 ${pad2(i + 1)}`, episodes });
});

const importTotal = importPodcasts.reduce((sum, p) => sum + p.episodes, 0);
if (importTotal !== 6670) throw new Error(`import33 total ${importTotal} != 6670`);

writeFileSync(join(values["out-dir"], "import33.json"), JSON.stringify({
  baseTime: "2026-06-01T09:00:00+08:00",
  comment: "33 档导入重放；总集数对照 2026-12-14 事件的 6,670（合成数据）",
  podcasts: importPodcasts,
}, null, 2));

// ---------- 场景二：计数对账样本（8,541 = 7,941 + 600） ----------

const countingPodcasts = [
  // 冲突样例四档：集数对照 #598 的 226/48/52/274（合计 600）。
  // 这四档在第二轮同步推进换址+修订，模拟「伴随条目冲突」的写入情形。
  { slug: "conflict-226", title: "对账冲突样刊 226", episodes: 226 },
  { slug: "conflict-048", title: "对账冲突样刊 048", episodes: 48 },
  { slug: "conflict-052", title: "对账冲突样刊 052", episodes: 52 },
  { slug: "conflict-274", title: "对账冲突样刊 274", episodes: 274 },
];
const normalSizes = distribute(7941, 112, 55, 90);
normalSizes.forEach((episodes, i) => {
  countingPodcasts.push({ slug: `norm-${pad2(i + 1)}`, title: `对账常规样刊 ${pad2(i + 1)}`, episodes });
});

const countingTotal = countingPodcasts.reduce((sum, p) => sum + p.episodes, 0);
if (countingTotal !== 8541) throw new Error(`counting total ${countingTotal} != 8541`);

writeFileSync(join(values["out-dir"], "counting.json"), JSON.stringify({
  baseTime: "2026-06-01T09:00:00+08:00",
  comment: "计数对账样本：8,541 = 常规 7,941 + 冲突样例 600（226/48/52/274），对照 #598 调查数字（合成数据）",
  podcasts: countingPodcasts,
}, null, 2));

console.error(`make-scenarios: import33 = ${importPodcasts.length} podcasts / ${importTotal} episodes`);
console.error(`make-scenarios: counting = ${countingPodcasts.length} podcasts / ${countingTotal} episodes`);
