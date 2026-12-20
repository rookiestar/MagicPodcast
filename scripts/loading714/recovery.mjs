// journey 受控数据回归。只拦截目标 GET，避免把同步状态误判为列表失败。
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { parseArgs } from "node:util";

const { chromium } = createRequire(import.meta.url)("playwright");
const { values } = parseArgs({ options: {
  "base-url": { type: "string", default: "http://127.0.0.1:13314" },
  "out-dir": { type: "string", default: "/tmp/loading714/recovery" },
} });
const out = values["out-dir"];
mkdirSync(out, { recursive: true });
const browser = await chromium.launch();
const errors = [];
const results = [];
async function visit(path, target, respond) {
  const page = await browser.newPage({ viewport: { width: 390, height: 844 } });
  page.setDefaultTimeout(7000);
  page.on("pageerror", error => errors.push(error.message));
  await page.route(url => url.pathname === target, respond, { times: 1 });
  await page.goto(new URL(path, values["base-url"]).href);
  return page;
}

async function fail(route) {
  await new Promise(resolve => setTimeout(resolve, 1300));
  await route.fulfill({ status: 503, json: { success: false, error: { message: "受控读取失败" } } });
}

async function record(page, name, data = {}) {
  assert.doesNotMatch(await page.locator("body").innerText(), /网络错误，请检查网络连接/);
  await page.screenshot({ path: join(out, name + ".png") });
  results.push({ name, ...data });
  console.log(name, data);
}

const tags = ["商业", "科技", "社会与文化", "投资", "职场", "自我成长", "AI", "休闲"];
const cover = ".podcast-library-card:not(.is-skeleton) .podcast-library-card-cover";
const episodes = ".podcast-episode-list [id^=episode-]:has(a[href^='/episodes/'])";
try {
  for (const [name, names] of Object.entries({
    single: tags.slice(0, 2), normal: tags, long: ["长标签".repeat(20), ...tags], empty: [],
  })) {
    const gate = Promise.withResolvers();
    const page = await visit("/podcasts", "/api/v1/tags", async route => {
      await gate.promise;
      await route.fulfill({ json: { success: true, data: names.map((name, i) =>
        ({ name, id: 3001 + i, podcast_count: 1, color: "#45678a" })) } });
    });
    const first = page.locator(cover).first();
    await first.waitFor();
    await page.locator(".podcast-library-filters.is-pending").waitFor();
    const before = (await first.boundingBox()).y;
    gate.resolve();
    await page.locator(".podcast-library-filters.is-pending").waitFor({ state: "detached" });
    const after = (await first.boundingBox()).y;
    if (["normal", "single"].includes(name)) assert.equal(after, before);
    if (!names.length) assert.equal(await page.locator(".podcast-library-filters").count(), 0);
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await record(page, name, { before, after });
    if (names.length > 5) {
      await page.getByText("更多标签").click();
      await page.getByText("休闲", { exact: true }).waitFor();
      await page.getByText("收起标签").click();
    }
    await page.close();
  }
  for (const action of ["重试标签", "清除标签"]) {
    const page = await visit("/podcasts?tag_id=3001", "/api/v1/tags", fail);
    await page.getByText("标签读取失败").waitFor();
    await page.locator(cover).first().waitFor();
    await record(page, action);
    await page.getByRole("button", { name: action }).click();
    if (action === "重试标签") await page.locator(".podcast-library-filter-tag[aria-pressed=true]").waitFor();
    else await page.waitForURL(url => !url.searchParams.has("tag_id"));
    await page.close();
  }
  for (const profile of [true, false]) {
    const path = "/podcasts/1001";
    const page = await visit(path, "/api/v1" + path + (profile ? "" : "/episodes"), fail);
    const rows = page.locator(episodes);
    const retry = page.getByRole("button", { name: profile ? "重试节目资料" : "重试", exact: true });
    await retry.waitFor();
    if (profile) {
      assert.equal(await rows.count(), 8);
      await page.locator("#episode-2001 a").first().waitFor();
      await page.locator("#episode-2001").evaluate(el => { el.dataset.retained = "yes"; });
    } else {
      assert.match(await page.locator(".podcast-reading-hero").innerText(), /8 集/);
      assert.doesNotMatch(await page.locator(".podcast-episode-ledger").innerText(), /0 集|暂无单集/);
    }
    await record(page, profile ? "profile-error" : "list-error");
    await retry.click();
    await page.locator(".podcast-reading-hero:not(.is-skeleton)").waitFor();
    await rows.nth(7).waitFor();
    assert.equal(await rows.count(), 8);
    if (profile) assert.equal(await page.locator("#episode-2001").getAttribute("data-retained"), "yes");
    await record(page, profile ? "profile-restored" : "list-restored");
    await page.close();
  }
  assert.deepEqual(errors, []);
} catch (error) {
  errors.push(error.message);
  throw error;
} finally {
  writeFileSync(join(out, "recovery.json"), JSON.stringify({ results, errors }, null, 2));
  await browser.close();
}
