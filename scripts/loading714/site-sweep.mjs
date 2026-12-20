// 全站连续切页清扫（慢网 1800ms 统一注入）：每个入口一页导航链，
// 记录每站等待期可见提示 + 完成后残留检查 + 截图。
import { createRequire } from "node:module";
import { readFileSync, writeFileSync, mkdirSync } from "node:fs";
const require = createRequire("/Users/rookiestar/.local/share/magicpodcast/loading-714/tools/node_modules/");
const { chromium } = require("playwright");
const browser = await chromium.launch();
mkdirSync("/tmp/loading714/sweep", { recursive: true });

const sites = [
  { name: "discovery", path: "/discovery", skelSel: ".workflow-report-workbench.is-skeleton" },
  { name: "podcasts", path: "/podcasts", skelSel: ".podcast-library-card.is-skeleton" },
  { name: "podcast-detail", path: "/podcasts/1001", skelSel: ".podcast-reading-hero.is-skeleton" },
  { name: "collections", path: "/collections", skelSel: ".collection-card.is-skeleton" },
  { name: "collection-detail", path: "/collections/1", skelSel: ".collection-item.is-skeleton" },
  { name: "inbox", path: "/inbox", skelSel: "[class*='cardSkeleton']" },
  { name: "inbox-history", path: "/inbox/history", skelSel: "[class*='loadingRow']" },
  { name: "workflows", path: "/workflows", skelSel: ".workflow-rhythm-row.is-skeleton" },
  { name: "workflow-detail", path: "/workflows/4001", skelSel: ".workflow-detail-skeleton" },
  { name: "tags", path: "/tags", skelSel: ".tag-card.is-skeleton" },
];

const results = [];
let context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "zh-CN" });
let page = await context.newPage();

for (const site of sites) {
  writeFileSync("/tmp/loading714/delay-config.json", JSON.stringify({ "/api/v1/": 1800 }));
  await page.goto("http://127.0.0.1:13314" + site.path, { waitUntil: "domcontentloaded" });
  // 等待期：记录可见的「正在…」提示与骨架
  const waiting = await page.evaluate((skelSel) => {
    const visibleHints = [...document.querySelectorAll("[role='status']")]
      .filter(el => el.checkVisibility?.({ opacityProperty: true }))
      .map(el => el.textContent.trim().slice(0, 24))
      .filter(t => t.includes("正在"));
    return { hints: [...new Set(visibleHints)], skeletonVisible: !!document.querySelector(skelSel) };
  }, site.skelSel).catch(() => ({ hints: ["<页面错误>"], skeletonVisible: false }));
  // 数据到达（2.4s + 余量）
  await page.waitForTimeout(3200);
  writeFileSync("/tmp/loading714/delay-config.json", "{}");
  await page.waitForTimeout(600);
  const settled = await page.evaluate((skelSel) => ({
    staleSkeleton: !!document.querySelector(skelSel),
    staleHints: [...document.querySelectorAll("[role='status']")]
      .filter(el => el.checkVisibility?.({ opacityProperty: true }))
      .map(el => el.textContent.trim().slice(0, 24))
      .filter(t => t.includes("正在")),
  }), site.skelSel).catch(() => ({ staleSkeleton: null, staleHints: [] }));
  await page.screenshot({ path: `/tmp/loading714/sweep/${site.name}-settled.png` });
  results.push({ site: site.name, waiting, settled });
}
writeFileSync("/tmp/loading714/delay-config.json", "{}");
console.log(JSON.stringify(results, null, 1));
await browser.close();
