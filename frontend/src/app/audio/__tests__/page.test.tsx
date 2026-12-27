import React from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import AudioPage from "../page";

vi.mock("@/components/layout/ManagementShell", () => ({
  default: ({children}: React.PropsWithChildren) => <main>{children}</main>,
}));
vi.mock("@/lib/localAdmin", () => ({isLoopbackOrigin: () => true}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

async function open(failures = new Set<string>()) {
  const rows = [
    {id: 5, assetId: 55, episodeId: 25, version: "a".repeat(32), title: "访谈", bytes: 65000000, estimated: 43000000},
    {id: 8, assetId: 88, episodeId: 28, version: "b".repeat(32), title: "短片", bytes: 3000000, estimated: 0, reason: "原件码率已较低"},
    {id: 9, assetId: 99, episodeId: 29, version: "c".repeat(32), title: "播客", bytes: 28000000, estimated: 11000000},
  ];
  let enabled = false;
  let batch: {running: boolean; items: object[]} = {running: false, items: []};
  const post = vi.fn();
  const api = vi.fn(async (url: string, options: RequestInit) => {
    if (url.endsWith("/local-port")) return Response.json({port: 8801});
    const path = url.split("/playback")[1];
    if (failures.delete(path)) throw new TypeError("offline");
    if (options.method === "POST") {
      const body = JSON.parse(String(options.body));
      post(path, body, options.headers);
      if (path === "/auto") enabled = body.enabled;
      if (path === "/batch") batch = {running: true, items: [{...rows[0], status: "running"}, {...rows[2], status: "running"}]};
      if (path === "/batch/stop") batch = {running: false, items: [
        {...rows[0], saved: 42000000, status: "done"}, {...rows[2], status: "pending"},
      ]};
    }
    if (path === "/auto") return Response.json({enabled});
    if (path.startsWith("/batch")) return Response.json(batch);
    if (path === "") return Response.json(rows);
    return Response.json(rows.find(row => path === "/" + row.id));
  });
  vi.stubGlobal("fetch", api);
  render(<AudioPage/>);
  const button = screen.getByRole("button", {name: "查看转写音频"});
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
  await screen.findByText(/预计省 11.0 MB/);
  return post;
}

it("previews without writes and only submits the confirmed selection", async () => {
  const post = await open();
  expect(screen.getByRole("checkbox", {name: "短片"})).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", {name: "访谈"}));
  fireEvent.click(screen.getByRole("button", {name: "压缩所选"}));
  expect(screen.getByText(/已选 1 集 · 预计节省 43.0 MB/)).toBeVisible();
  expect(screen.getByText(/无法无损还原/)).toBeVisible();
  expect(post).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", {name: "确认压缩并替换"}));
  expect(await screen.findByText(/正在压缩/)).toBeVisible();
  expect(post).toHaveBeenCalledWith("/batch", {items: [{id: 5, assetId: 55, version: "a".repeat(32)}]},
    expect.objectContaining({"X-MagicPodcast-Local": "1"}));
});

it("stops future work and distinguishes the measured amount from the estimate", async () => {
  const post = await open();
  fireEvent.click(screen.getByText("选择本页可压缩项"));
  fireEvent.click(screen.getByText("压缩所选"));
  expect(screen.getByText(/已选 2 集/)).toBeVisible();
  fireEvent.click(screen.getByText("确认压缩并替换"));
  const stop = await screen.findByText("停止后续处理");
  expect(screen.getByText("访谈", {selector: "p"})).toBeVisible();
  expect(screen.getByText("播客", {selector: "p"})).toBeVisible();
  fireEvent.click(stop);
  expect(await screen.findByText(/实际节省 42.0 MB/)).toBeVisible();
  expect(screen.getByText(/成功 1 .*未处理 1/)).toBeVisible();
  expect(post).toHaveBeenCalledTimes(2);
});

it("changing the opt-in only changes future uploads", async () => {
  const post = await open();
  const toggle = screen.getByRole("switch");
  expect(toggle).not.toBeChecked();
  fireEvent.click(toggle);
  await waitFor(() => expect(toggle).toBeChecked());
  expect(post).toHaveBeenCalledTimes(1);
  expect(post).toHaveBeenCalledWith("/auto", {enabled: true}, expect.anything());
  fireEvent.click(screen.getByText("刷新"));
  await waitFor(() => expect(toggle).toBeEnabled());
  expect(toggle).toBeChecked();
});

it("continues after a preview fails and retries without clearing another choice", async () => {
  const failures = new Set(["/5"]);
  const post = await open(failures);
  expect(screen.getByRole("link", {name: "访谈"})).toHaveAttribute("href", "/episodes/25");
  fireEvent.click(screen.getByRole("checkbox", {name: "播客"}));
  fireEvent.click(screen.getByText("重试读取"));
  await screen.findByText(/预计省 43.0 MB/);
  expect(screen.getByRole("checkbox", {name: "访谈"})).not.toBeChecked();
  failures.add("");
  fireEvent.click(screen.getByText("刷新"));
  await screen.findByRole("alert");
  expect(screen.getByRole("checkbox", {name: "播客"})).toBeChecked();
  fireEvent.click(screen.getByText("刷新"));
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(screen.getByRole("checkbox", {name: "播客"})).toBeChecked();
  expect(post).not.toHaveBeenCalled();
});

it("resumes progress after an interruption without submitting another batch", async () => {
  const failures = new Set<string>();
  const post = await open(failures);
  fireEvent.click(screen.getByRole("checkbox", {name: "访谈"}));
  fireEvent.click(screen.getByText("压缩所选"));
  fireEvent.click(screen.getByText("确认压缩并替换"));
  await screen.findByText(/正在压缩/);
  failures.add("/batch");
  fireEvent.click(await screen.findByText("重试读取进度", {}, {timeout: 4000}));
  await waitFor(() => expect(screen.queryByText("重试读取进度")).toBeNull());
  expect(post).toHaveBeenCalledTimes(1);
});
