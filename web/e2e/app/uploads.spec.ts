import { createHash } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";
import { expect, test, type Page } from "@playwright/test";
import { json, openApp } from "./server";

// Large uploads over a connection that breaks, with the real client.

const MB = 1024 * 1024;
const content = Buffer.alloc(20 * MB, "0123456789abcdef-");
const sha = (b: Buffer) => createHash("sha256").update(b).digest("hex");

/** The upload API of a server. fault may take over a request. */
class Uploads {
  got = Buffer.alloc(0);
  starts = 0;
  status = "active";
  error = "";
  cancelled = 0;
  busy = 0; // GETs that say the last chunk is still being stored
  stored = () => { this.status = "completed"; }; // after being busy
  started: Record<string, unknown> = {};
  chunks: string[] = [];
  fault: ((n: number, req: IncomingMessage, res: ServerResponse, body: Buffer, store: () => void) => boolean) | null = null;

  view() {
    return { id: "u1", name: "big.bin", parent_id: null, size_bytes: content.length, chunk_size: 8 * MB, offset: this.got.length,
      status: this.status, busy: this.busy > 0, error: this.error, created_at: "", expires_at: "",
      ...(this.status === "completed" && { file: { id: 9 } }) };
  }

  handlers() {
    const body = async (req: IncomingMessage) => {
      const parts: Buffer[] = [];
      for await (const c of req) parts.push(c as Buffer);
      return Buffer.concat(parts);
    };
    return {
      "POST /api/uploads": async (req: IncomingMessage, res: ServerResponse) => {
        this.starts++;
        this.started = JSON.parse((await body(req)).toString());
        [this.got, this.status] = [Buffer.alloc(0), "active"];
        json(res, 201, this.view());
      },
      "GET /api/uploads/u1": (_: IncomingMessage, res: ServerResponse) => {
        const view = this.view();
        if (this.busy > 0 && --this.busy === 0) this.stored();
        json(res, 200, view);
      },
      "DELETE /api/uploads/u1": (_: IncomingMessage, res: ServerResponse) => {
        this.cancelled++;
        res.writeHead(204).end();
      },
      "PUT /api/uploads/u1": async (req: IncomingMessage, res: ServerResponse) => {
        const chunk = await body(req).catch(() => null);
        if (!chunk) return;
        this.chunks.push(req.headers["content-range"]!);
        const from = Number(/bytes (\d+)-/.exec(req.headers["content-range"]!)![1]);
        const store = () => {
          this.got = Buffer.concat([this.got, chunk]);
          if (this.got.length === content.length) this.status = "completed";
        };
        if (this.fault?.(this.chunks.length, req, res, chunk, store)) return;
        if (from !== this.got.length) return json(res, 409, { ...this.view(), error: "not the next part" });
        expect(req.headers["upload-checksum"]).toBe(`sha256=${sha(chunk)}`);
        store();
        json(res, 200, this.view());
      },
    };
  }
}

async function choose(page: Page, name = "big.bin") {
  const chooser = page.waitForEvent("filechooser");
  await page.getByRole("button", { name: "Upload", exact: true }).first().click();
  await (await chooser).setFiles({ name, mimeType: "application/octet-stream", buffer: content });
  await page.getByRole("dialog").getByRole("button", { name: /^Upload/ }).click();
}

/**
 * A file of the same name and size but with another date isn't the same; a
 * chosen buffer has the time it was chosen at, so that's fixed here.
 */
const sameDate = (page: Page) => page.evaluate(() => {
  const [[key, { id }]] = Object.entries(JSON.parse(localStorage.getItem("unidisk_uploads")!));
  const parts = JSON.parse(key);
  Object.defineProperty(File.prototype, "lastModified", { get: () => parts[2] });
  if (id !== "u1") throw new Error(String(id));
});

test("a large file is sent in parts, and goes on after failures", async ({ page }) => {
  const up = new Uploads();
  let [cut, failed] = [false, false];
  up.fault = (_n, _req, res, _chunk, store) => {
    if (!cut) { // stored, but the answer gets lost
      cut = true;
      store();
      res.destroy();
      return true;
    }
    if (!failed && up.chunks.at(-1)!.startsWith(`bytes ${8 * MB}-`)) { // not stored
      failed = true;
      json(res, 502, { ...up.view(), error: "the storage provider returned an error" });
      return true;
    }
    return false;
  };
  await openApp(page, [], up.handlers());
  await choose(page);
  await expect(page.getByText("Storage problem, trying again…")).toBeVisible();
  await expect(page.getByText("Uploaded big.bin")).toBeVisible({ timeout: 15_000 });
  expect(sha(up.got)).toBe(sha(content));
  const [a, b, c] = [`bytes 0-${8 * MB - 1}`, `bytes ${8 * MB}-${16 * MB - 1}`, `bytes ${16 * MB}-${20 * MB - 1}`].map((s) => `${s}/${20 * MB}`);
  // The browser may send the first one again by itself, which is refused.
  expect(up.chunks.filter((x, i) => x !== a || i === 0)).toEqual([a, b, b, c]);
  expect(up.started).toMatchObject({ name: "big.bin", size: 20 * MB, parent_id: null });
  // Nothing to go on with any more.
  expect(await page.evaluate(() => localStorage.getItem("unidisk_uploads"))).toBe("{}");
});

test("after a reload, choosing the same file goes on", async ({ page }) => {
  const up = new Uploads();
  up.fault = (n) => n === 2; // never answered
  await openApp(page, [], up.handlers());
  await choose(page);
  await expect.poll(() => up.chunks.length).toBe(2);
  up.fault = null;
  await page.reload();
  await sameDate(page);
  await choose(page);
  await expect(page.getByText("Uploaded big.bin")).toBeVisible();
  expect(up.starts).toBe(1);
  expect(up.chunks).toHaveLength(4); // two before, two after
  expect(sha(up.got)).toBe(sha(content));
});

test("the server takes its time with the last part", async ({ page }) => {
  const up = new Uploads();
  up.fault = (n, _req, res, _chunk, store) => {
    if (n < 3) return false;
    store();
    up.status = "active";
    up.busy = 2;
    json(res, 202, up.view());
    return true;
  };
  await openApp(page, [], up.handlers());
  await choose(page);
  await expect(page.getByText("Uploaded big.bin")).toBeVisible({ timeout: 15_000 });
  expect(up.chunks).toHaveLength(3);
});

test("the last part fails after a while, and is sent again", async ({ page }) => {
  const up = new Uploads();
  up.stored = () => { up.error = "upload failed: no space"; };
  up.fault = (n, _req, res) => {
    if (n !== 3) return false;
    up.busy = 1;
    json(res, 202, up.view());
    return true;
  };
  await openApp(page, [], up.handlers());
  await choose(page);
  await expect(page.getByText("Storage problem, trying again…")).toBeVisible({ timeout: 10_000 });
  await expect(page.getByText("Uploaded big.bin")).toBeVisible({ timeout: 10_000 });
  expect(up.chunks).toHaveLength(4);
});

test("an upload from before that gets nowhere is started over", async ({ page }) => {
  test.slow(); // it waits 7 seconds between its tries
  const up = new Uploads();
  up.fault = (n) => n === 2; // never answered
  await openApp(page, [], up.handlers());
  await choose(page);
  await expect.poll(() => up.chunks.length).toBe(2);
  up.fault = (_n, _req, res) => {
    if (up.cancelled) return false;
    json(res, 502, { ...up.view(), error: "upload failed" });
    return true;
  };
  await page.reload();
  await sameDate(page);
  await choose(page);
  await expect(page.getByText("Uploaded big.bin")).toBeVisible({ timeout: 45_000 });
  expect([up.starts, up.cancelled]).toEqual([2, 1]);
  expect(sha(up.got)).toBe(sha(content));
});

test("one that completed long ago isn’t taken for this one", async ({ page }) => {
  const up = new Uploads();
  await openApp(page, [], up.handlers());
  up.fault = (n) => n === 2; // never answered
  await choose(page);
  await expect.poll(() => up.chunks.length).toBe(2);
  await page.reload();
  await sameDate(page);
  // It went on somewhere else, two days ago.
  up.fault = null;
  up.status = "completed";
  await page.evaluate(() => {
    const [[key, one]] = Object.entries<{ id: string; at: number }>(JSON.parse(localStorage.getItem("unidisk_uploads")!));
    localStorage.setItem("unidisk_uploads", JSON.stringify({ [key]: { ...one, at: one.at - 48 * 3_600_000 } }));
  });
  await choose(page);
  await expect(page.getByText("Uploaded big.bin")).toBeVisible();
  expect(up.starts).toBe(2);
  expect(sha(up.got)).toBe(sha(content));
});

test("nothing more is sent after signing out", async ({ page }) => {
  const up = new Uploads();
  up.fault = (n) => n === 2; // never answered
  await openApp(page, [], up.handlers());
  await choose(page);
  await expect.poll(() => up.chunks.length).toBe(2);
  up.fault = null;
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByLabel("Password")).toBeVisible();
  await page.waitForTimeout(2500); // it would try again after a second
  expect(up.chunks).toHaveLength(2);
  expect(up.cancelled).toBe(0); // it can still go on
});

test("the connection breaks off while the last part is stored", async ({ page }) => {
  const up = new Uploads();
  up.fault = (n, _req, res, _chunk, store) => {
    if (n < 3) return false;
    store();
    [up.status, up.busy] = ["active", 2];
    json(res, 202, up.view());
    return true;
  };
  const handlers = up.handlers();
  const ask = handlers["GET /api/uploads/u1"];
  let cut = true;
  handlers["GET /api/uploads/u1"] = (req, res) => {
    if (!cut) return ask(req, res);
    res.destroy();
  };
  await openApp(page, [], handlers);
  await choose(page);
  await expect(page.getByText("Connection lost, trying again…")).toBeVisible({ timeout: 10_000 });
  cut = false;
  await expect(page.getByText("Uploaded big.bin")).toBeVisible({ timeout: 20_000 });
  expect(up.chunks).toHaveLength(3);
});

test("a failed upload says why", async ({ page }) => {
  const up = new Uploads();
  up.fault = (_n, _req, res) => {
    [up.status, up.error] = ["failed", "the folder was deleted during the upload"];
    json(res, 409, up.view());
    return true;
  };
  await openApp(page, [], up.handlers());
  await choose(page);
  await expect(page.getByText("the folder was deleted during the upload")).toBeVisible();
  expect(up.chunks).toHaveLength(1);
});

test("a server that can't take parts gets the file in one request", async ({ page }) => {
  let sent = 0;
  await openApp(page, [], {
    "POST /api/uploads": (_req, res) => json(res, 501, { error: "send it to /api/files/upload" }),
    "POST /api/files/upload": (req, res) => {
      req.on("data", (c: Buffer) => { sent += c.length; });
      req.on("end", () => json(res, 201, { id: 9, name: "big.bin" }));
    },
  });
  await choose(page);
  await expect(page.getByText("Uploaded big.bin")).toBeVisible();
  expect(sent).toBe(content.length);
});
