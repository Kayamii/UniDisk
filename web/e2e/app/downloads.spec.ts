import { expect, test, type Page } from "@playwright/test";
import { json, node, openApp } from "./server";

// Downloads over a connection that breaks, and previews, with the real client.

const content = Buffer.from(Array.from({ length: 300_000 }, (_, i) => i % 251));

async function download(page: Page, name: string) {
  await page.getByRole("button", { name: `Actions for ${name}` }).click();
  const saved = page.waitForEvent("download");
  saved.catch(() => {}); // when it isn't expected to work
  await page.getByRole("menuitem", { name: "Download" }).click();
  const chunks: Buffer[] = [];
  for await (const c of await (await saved).createReadStream()) chunks.push(c as Buffer);
  return Buffer.concat(chunks);
}

/** Serves the content like UniDisk, and breaks off the first few answers. */
function flaky(etag: string, breaks: number, ignoreRange = false) {
  return (req: import("node:http").IncomingMessage, res: import("node:http").ServerResponse) => {
    const from = !ignoreRange && req.headers["if-range"] === etag ? Number(/bytes=(\d+)-/.exec(req.headers.range ?? "")?.[1] ?? 0) : 0;
    const rest = content.subarray(from);
    res.writeHead(from ? 206 : 200, { "Content-Type": "application/octet-stream", "Content-Length": rest.length, ETag: etag,
      ...(from && { "Content-Range": `bytes ${from}-${content.length - 1}/${content.length}` }) });
    if (breaks-- > 0) res.write(rest.subarray(0, 100_000), () => setTimeout(() => res.destroy(), 100));
    else res.end(rest);
  };
}

const files = [node(1, "data.bin", "application/octet-stream", content.length)];

test("a download that breaks off goes on from where it was", async ({ page }) => {
  const seen = await openApp(page, files, { "GET /api/files/1/download": flaky('"a"', 1) });
  expect((await download(page, "data.bin")).equals(content)).toBe(true);
  expect(seen.map((r) => r.headers.range)).toEqual([undefined, "bytes=100000-"]);
  expect(seen[1].headers["if-range"]).toBe('"a"');
});

test("a file that may have changed is downloaded again from the start", async ({ page }) => {
  const seen = await openApp(page, files, { "GET /api/files/1/download": flaky('W/"a"', 1) });
  expect((await download(page, "data.bin")).equals(content)).toBe(true);
  expect(seen.map((r) => r.headers.range)).toEqual([undefined, undefined]);
});

test("an answer from the start replaces what was there", async ({ page }) => {
  await openApp(page, files, { "GET /api/files/1/download": flaky('"a"', 1, true) });
  expect((await download(page, "data.bin")).equals(content)).toBe(true);
});

test("a download that never gets any further is given up", async ({ page }) => {
  await page.clock.install(); // it waits longer before each try
  const seen = await openApp(page, files, { "GET /api/files/1/download": flaky('W/"a"', 1000) });
  await page.getByRole("button", { name: "Actions for data.bin" }).click();
  await page.getByRole("menuitem", { name: "Download" }).click();
  await expect(async () => {
    await page.clock.runFor(16_000);
    await expect(page.getByText("the connection broke off")).toBeVisible({ timeout: 300 });
  }).toPass();
  expect(seen).toHaveLength(6);
});

test("previews keep their type, and players load by themselves", async ({ page }) => {
  const svg = '<svg xmlns="http://www.w3.org/2000/svg" width="40" height="30"/>';
  const seen = await openApp(page, [node(2, "drawing.svg", "image/svg+xml", svg.length), node(3, "film.mp4", "video/mp4", 10)], {
    "GET /api/files/2/download": (_, res) => { res.writeHead(200, { "Content-Type": "image/svg+xml" }); res.end(svg); },
    "POST /api/files/3/stream": (_, res) => json(res, 201, { url: "/api/stream/abc" }),
    "GET /api/stream/abc": (_, res) => { res.writeHead(200, { "Content-Type": "video/mp4" }); res.end("not a film"); },
  });
  await page.getByRole("button", { name: "drawing.svg", exact: true }).click();
  await expect.poll(() => page.getByRole("img", { name: "drawing.svg" }).evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(40);
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "film.mp4", exact: true }).click();
  await expect(page.getByText("can’t be played here")).toBeVisible();
  expect(seen.find((r) => r.route === "GET /api/stream/abc")!.headers.authorization).toBeUndefined();
});
