// #714 受控 journey 数据。仅第一次打开文档，后续使用页面入口和浏览器返回。
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { writeFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { parseArgs } from "node:util";

const { chromium } = createRequire(import.meta.url)("playwright");
const { values } = parseArgs({ options: {
  "base-url": { type: "string", default: "http://127.0.0.1:13314" },
  "out-dir": { type: "string", default: "/tmp/loading714/sweep" },
} });
const out = values["out-dir"];
mkdirSync(out, { recursive: true });
const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, locale: "zh-CN" });
page.setDefaultTimeout(10000);
const results = [];
const errors = [];
const documentId = crypto.randomUUID();
const visible = (selector) => page.locator(selector).filter({ visible: true }).first();
const link = (href) => visible(`a[href="${href}"]`).click();
const back = () => page.goBack({ waitUntil: "commit" });
const stale = ".is-skeleton, .editorial-loading-hint, .episode-pending-skeleton, .workflow-detail-skeleton, .editorial-loading-rows, [role=alert], [role=dialog]";
page.on("pageerror", error => errors.push(error.message));

async function check(name, path, selector, expected) {
  await page.waitForURL(url => url.pathname === path);
  await visible(selector).waitFor();
  if (expected) await page.locator(selector).filter({ hasText: expected, visible: true }).first().waitFor();
  await page.waitForFunction(sel => ![...document.querySelectorAll(sel)].some(el =>
    el.checkVisibility({ opacityProperty: true, visibilityProperty: true })), stale);
  assert.equal(await page.evaluate(() => window.sweepDocument), documentId, "页面发生整页刷新");
  assert.deepEqual(errors, []);
  await page.screenshot({ path: join(out, name + ".png") });
  results.push({ name, url: page.url(), content: (await visible(selector).innerText()).slice(0, 60) });
  console.log(name);
}

async function closeAndRestore(trigger) {
  await page.keyboard.press("Escape");
  await page.getByRole("dialog").waitFor({ state: "hidden" });
  await page.waitForFunction(el => document.activeElement === el, await trigger.elementHandle());
}

try {
  await page.goto(new URL("/discovery", values["base-url"]).href);
  await page.evaluate(id => { window.sweepDocument = id; }, documentId);
  const heading = ".workflow-report-heading";
  await check("discovery", "/discovery", heading, "投资日报");
  await page.getByLabel("查看更早一份报告").click();
  await check("report", "/discovery", heading, "科技日报");
  const search = visible(".app-navbar-search");
  await search.click();
  const input = page.locator("#search-workbench-input");
  await input.fill("科技");
  await input.press("Enter");
  await page.getByRole("dialog").getByText(/深度科技/).first().waitFor();
  assert.equal(await input.inputValue(), "科技");
  await closeAndRestore(search);
  await check("report-restored", "/discovery", heading, "科技日报");

  // 保留已收到的真实响应，直到用户离开页面才交给浏览器。
  const gate = Promise.withResolvers();
  const sent = Promise.withResolvers();
  await page.route("**/api/v1/tags", async route => {
    const response = await route.fetch();
    await gate.promise;
    await route.fulfill({ response });
    sent.resolve();
  }, { times: 1 });
  await link("/tags");
  await visible(".tag-grid.is-skeleton").waitFor();
  await page.waitForTimeout(1100);
  await visible(".editorial-loading-hint").waitFor();
  await link("/inbox");
  await page.waitForURL(url => url.pathname === "/inbox");
  gate.resolve();
  await Promise.race([sent.promise, page.waitForTimeout(8000).then(() => { throw Error("标签响应未送达"); })]);
  await check("inbox", "/inbox", 'button[aria-label^="打开 "][aria-label$=" 明细"]');
  await link("/inbox/history");
  await check("history", "/inbox/history", '[aria-label="完成历史记录"]', "已手动完成");
  await back();
  await check("inbox-back", "/inbox", 'button[aria-label^="打开 "][aria-label$=" 明细"]');
  await link("/tags");
  await check("tags", "/tags", ".tag-card-label", "科技");
  await link("/podcasts");
  const podcast = 'a[href^="/podcasts/1001"]';
  await check("podcasts", "/podcasts", podcast, "深度科技");
  await visible(podcast).click();
  await check("podcast", "/podcasts/1001", "#episode-2001", "离线开发");
  await visible('a[href^="/episodes/2001"]').click();
  await check("episode", "/episodes/2001", "#consumption-detail-title", "离线开发");
  await back();
  await check("podcast-back", "/podcasts/1001", "#episode-2001", "离线开发");
  await link("/");
  await link("/collections");
  await check("collections", "/collections", 'a[href="/collections/1"]');
  await link("/collections/1");
  await check("collection", "/collections/1", ".collection-item", "离线开发");
  await back();
  await check("collections-back", "/collections", 'a[href="/collections/1"]');
  await link("/workflows");
  const workflow = 'a[href="/workflows/4001"]';
  await check("workflows", "/workflows", workflow, "科技日报");
  const trigger = page.getByRole("button", { name: /已完成/ }).first();
  await trigger.click();
  await page.getByRole("dialog", { name: /科技日报的执行详情/ }).waitFor();
  await closeAndRestore(trigger);
  await check("workflows-restored", "/workflows", workflow, "科技日报");
  await link("/workflows/4001");
  await page.getByRole("dialog").getByText("打开完整页面").click();
  await page.waitForURL(url => url.pathname === "/workflows/4001" && url.searchParams.get("tab") === "jobs");
  await page.getByRole("tab", { name: "概览" }).click();
  await check("workflow", "/workflows/4001", ".workflow-panel", "调度与范围");
} catch (error) {
  errors.push(error.message);
  await page.screenshot({ path: join(out, "failed.png") }).catch(() => {});
  throw error;
} finally {
  writeFileSync(join(out, "sweep.json"), JSON.stringify({ results, errors }, null, 2));
  await browser.close();
}
