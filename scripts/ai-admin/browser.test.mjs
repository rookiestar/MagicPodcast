import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { setTimeout as pause } from "node:timers/promises";

test("Management manual calibration → Go → project ledger", async (t) => {
  const { chromium } = createRequire(import.meta.url)("playwright");
  const secret = randomBytes(32).toString("hex");
  const proc = spawn(
    process.env.MP_GRANT_HARNESS,
    ["-test.run=^TestGrantBrowserHarness$"],
    {
      env: {
        PATH: process.env.PATH,
        NODE_PATH: process.env.NODE_PATH,
        PLAYWRIGHT_BROWSERS_PATH: process.env.PLAYWRIGHT_BROWSERS_PATH,
        MP_GRANT_BROWSER_TEST: "1",
        MAGICPODCAST_GRANT_ADMIN_TOKEN: secret,
        MAGICPODCAST_GRANT_ORG: "org-test",
        MAGICPODCAST_GRANT_PROJECT: "proj_test",
      },
      stdio: ["ignore", "ignore", "inherit"],
    },
  );
  t.after(() => proc.kill());
  const browser = await chromium.launch({
    channel: "chromium",
    args: ["--proxy-server=http://127.0.0.1:1"],
  });
  t.after(() => browser.close());
  const page = await browser.newPage({ hasTouch: true });
  page.setDefaultTimeout(10000);
  const posts = [];
  const port = process.env.MP_ADMIN_TEST_PORT || "3000";
  assert.match(port, /^[1-9]\d{2,4}$/);
  const base = "http://localhost:" + port;
  await page.route("**/*", (route) => {
    const url = route.request().url();
    if (url.startsWith(base + "/api/v1/admin/grant")) {
      if (route.request().method() === "POST")
        posts.push(route.request().postData());
      return route.continue();
    }
    if (url.startsWith(base + "/api/v1/episodes/201/copilot/"))
      return route.continue();
    if (url.endsWith("/api/v1/consumption/episodes/201"))
      return route.fulfill({
        json: {
          success: true,
          data: {
            episode_id: 201,
            podcast_id: 20,
            podcast_title: "测试节目",
            podcast_author: "测试作者",
            podcast_cover_url: "",
            episode_title: "单集助手测试",
            episode_no: "201",
            duration: 2400,
            published_date: "2026-08-10T08:00:00Z",
            show_notes: "演示节目",
            original_url: "https://example.com/episode/201",
            image_url: "",
            notes: "",
            tags: [],
            queue_state: "focus",
          },
        },
      });
    if (
      url.includes("/episodes/201/") ||
      url.endsWith("/tags") ||
      url.endsWith("/processing-schedule")
    )
      return route.fulfill({ status: 404, json: { success: false } });
    if (url.startsWith(base + "/api/"))
      return route.fulfill({
        json: { success: true, data: { counts: { inbox: 0 }, workflows: [] } },
      });
    if (url.startsWith(base + "/")) return route.continue();
    return route.abort();
  });
  await t.test(
    "profile and Fast are transmitted to the local router",
    async () => {
      const fast = page.getByRole("checkbox", { name: "Fast 加速" });
      const box = page.getByRole("textbox", { name: "向单集助手提问" });
      for (const [width, label, model] of [
        [1280, "快速", "gpt-6.1-terra medium"],
        [375, "深度", "gpt-6.3-astra medium"],
        [320, "均衡", "gpt-6.2-astra low"],
      ]) {
        await page.setViewportSize({ width, height: 880 });
        await page.goto(base + "/episodes/201?assistant=1", {
          waitUntil: "networkidle",
        });
        await fast.waitFor();
        assert.equal(await fast.isChecked(), false);
        await page.getByTestId("copilot-profiles").click();
        await page
          .getByRole("menuitemradio", { name: new RegExp("^" + label + "：") })
          .click();
        if (width === 1280) {
          await fast.focus();
          await page.keyboard.press("Space");
        } else {
          await fast.tap();
        }
        assert.match(await fast.ariaSnapshot(), /Fast 加速.*checked/);
        assert.equal(await fast.isChecked(), true);
        if (process.env.MP_ADMIN_SHOTS)
          await page.screenshot({
            path: process.env.MP_ADMIN_SHOTS + "/fast-" + width + ".png",
          });
        await box.fill("请引用节目原文");
        await page.getByRole("button", { name: "提问", exact: true }).click();
        await page
          .getByText(new RegExp("本轮使用 " + model + " Fast"))
          .first()
          .waitFor();
        assert.equal(
          await page.evaluate(() => document.documentElement.scrollWidth),
          width,
        );
      }
    },
  );
  await page.goto(base + "/workflows", {
    waitUntil: "networkidle",
  });
  assert.equal(proc.exitCode, null);
  await page.getByRole("link", { name: "管理" }).click();
  const tabs = page.getByRole("navigation", { name: "管理分区" });
  const key = page.getByLabel("MagicPodcast 管理口令");
  const read = page.getByRole("button", { name: "查看账本" });
  const calibrate = page.getByRole("button", { name: "手动校准" });
  const status = page.locator("main [role=status]");
  const waitFor = async (s) => {
    try {
      await status.filter({ hasText: s }).waitFor();
    } catch {
      throw Error("Expected " + s + " received " + (await status.innerText()));
    }
  };
  for (const width of [1280, 375, 320]) {
    await page.setViewportSize({ width, height: 830 });
    for (const label of ["导入", "工作流", "OpenAI 赠额"]) {
      await tabs.getByRole("link", { name: label }).click();
      await tabs
        .locator('[aria-current="page"]')
        .filter({ hasText: label })
        .waitFor();
      assert.equal(
        await page
          .getByRole("link", { name: "管理", exact: true })
          .getAttribute("aria-current"),
        "page",
      );
      assert.equal(
        await page.evaluate(() => document.documentElement.scrollWidth),
        width,
      );
    }
  }
  await key.fill("wrong");
  await read.click();
  await waitFor("口令无效");
  await key.fill(secret);
  await read.click();
  await waitFor("尚无校准");
  const amount = page.getByLabel("剩余额度（美元）");
  const expiry = page.getByLabel(/到期时间（/);
  const save = page.getByRole("button", { name: "保存校准" });
  await calibrate.click();
  await amount.fill("29");
  await expiry.fill("2099-01-01T00:00:00");
  assert.equal(
    await page.evaluate(() => document.documentElement.scrollWidth),
    320,
  );
  if (process.env.MP_ADMIN_SHOTS)
    await page.screenshot({
      path: process.env.MP_ADMIN_SHOTS + "/manual-320.png",
      mask: [key],
    });
  assert.equal(posts.length, 0);
  await save.click();
  await waitFor("手填记录已保存");
  await page.getByText("手动填写 · 未经官方核验").waitFor();
  await calibrate.click();
  assert.ok(await expiry.isDisabled());
  await amount.fill("29");
  await save.click();
  await waitFor("手填记录已保存");
  await page.reload({ waitUntil: "networkidle" });
  assert.equal(await key.inputValue(), "");
  await key.fill(secret);
  await read.click();
  await waitFor("已读取项目账本");
  await page.getByText("$29.00", { exact: true }).waitFor();
  for (const width of [1280, 375, 320]) {
    await page.setViewportSize({ width, height: 930 });
    await pause(200);
    assert.equal(
      await page.evaluate(() => document.documentElement.scrollWidth),
      width,
    );
    if (process.env.MP_ADMIN_SHOTS)
      await page.screenshot({
        path: process.env.MP_ADMIN_SHOTS + "/ledger-" + width + ".png",
        mask: [key],
      });
  }
  const enable = page.getByRole("button", { name: "启用 $3 试点" });
  assert.ok(await enable.isDisabled());
  const checks = page.getByRole("checkbox");
  assert.equal(await checks.count(), 13);
  for (const check of (await checks.all()).slice(0, 5)) await check.check();
  assert.ok(await enable.isDisabled());
  const fastProfile = page.getByLabel("快速 Fast");
  assert.ok(await fastProfile.isDisabled());
  await page.getByLabel("快速 标准").check();
  await fastProfile.check();
  await page.getByLabel("快速 标准").uncheck();
  assert.ok(!(await fastProfile.isChecked()));
  assert.ok(await enable.isDisabled());
  await page.getByLabel("人物识别 标准").check();
  await enable.click();
  await waitFor("已启用本期试点");
  await page.getByText("本期已选组合 · 人物识别 标准").waitFor();
  await page.getByText("API 优先 · 订阅兜底").waitFor();
  await page.getByText("各入口累计用量与限制").click();
  await page.getByRole("button", { name: "单集助手限制为仅订阅" }).click();
  const restricted = page.getByRole("button", {
    name: "单集助手已限制为仅订阅",
  });
  await restricted.waitFor();
  assert.ok(await restricted.isDisabled());
  assert.ok(
    await page
      .getByRole("button", { name: "跨集人物问答限制为仅订阅" })
      .isEnabled(),
  );
  const stop = page.getByRole("button", { name: "紧急停用 API" });
  await stop.click();
  await page.getByText("API 已紧急停用").waitFor();
  await page.reload({ waitUntil: "networkidle" });
  await key.fill(secret);
  await read.click();
  await page.getByText("API 已紧急停用").waitFor();
  await page.getByText("各入口累计用量与限制").click();
  await restricted.waitFor();
  await calibrate.click();
  await amount.fill("30");
  await save.click();
  await waitFor("不能增加");
  await amount.fill("12");
  await save.click();
  await waitFor("手填记录已保存");
  await page.getByText("$10.00", { exact: true }).waitFor();
  await page.getByText("API 已紧急停用").waitFor();
  assert.equal(posts.length, 7);
  // Fixture responses exercise presentation only. The preceding checks used the real handler.
  let state;
  await page.route(base + "/api/v1/admin/grant", (route) =>
    route.fulfill(state),
  );
  for (const width of [1280, 375, 320]) {
    await page.setViewportSize({ width, height: 900 });
    state = { status: 503, json: { error: "unconfigured" } };
    await read.click();
    await waitFor("尚未配置");
    const snap = {
      Observed: Date.now(),
      Expires: Date.now() + 600000,
      Remaining: 29000000,
      Ceiling: 27000000,
      Available: 500000,
      Pending: 500000,
      Held: 0,
      Settled: 26000000,
      PilotUsed: 2500000,
      Warning: true,
    };
    state = {
      json: {
        snapshot: snap,
        entries: [
          {
            Entry: "episode",
            API: 1,
            Subscription: 1,
            Cost: 280000,
            Switched: 0,
            Pending: 0,
          },
        ],
        speeds: [
          {
            Entry: "episode",
            Profile: "balanced",
            Channel: "API",
            Fast: true,
            Actual: "Standard",
            Attempts: 1,
          },
          {
            Entry: "episode",
            Profile: "balanced",
            Channel: "subscription",
            Fast: true,
            Actual: "unknown",
            Attempts: 1,
          },
        ],
      },
    };
    await read.click();
    await page.getByText(/预算占用已达/).waitFor();
    if (
      !(await page
        .locator("details")
        .first()
        .evaluate((el) => el.open))
    )
      await page.getByText("各入口累计用量与限制").click();
    await page.getByText(/均衡 · API · 请求 Fast · 实际标准/).waitFor();
    await page.getByText(/均衡 · 订阅 · 请求 Fast · 实际未知/).waitFor();
    await page.getByText(/待核账费用继续/).waitFor();
    await page.getByText("$0.50", { exact: true }).waitFor();
    state = {
      json: {
        snapshot: {
          ...snap,
          Expired: true,
          Expires: Date.now() - 1,
          Pending: 0,
        },
      },
    };
    await read.click();
    await page.getByText(/赠额已到期/).waitFor();
    await page.getByText("$0.00", { exact: true }).waitFor();
    assert.equal(
      await page.evaluate(() => document.documentElement.scrollWidth),
      width,
    );
  }
});
