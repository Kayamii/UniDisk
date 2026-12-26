import type { IncomingMessage, ServerResponse } from "node:http";
import { expect, test, type Page } from "@playwright/test";
import { json, openApp } from "./server";

// The Transfers page, with the real client against a made-up server.

const MB = 1024 * 1024;
const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const session = (id: string, name: string, more: object = {}) => ({
  id, name, parent_id: 7, size_bytes: 20 * MB, chunk_size: 8 * MB, offset: 8 * MB, status: "active",
  created_at: ago(60), updated_at: ago(30), expires_at: new Date(Date.now() + 23 * 3_600_000).toISOString(), ...more,
});
const drain = async (req: IncomingMessage) => {
  let n = 0;
  for await (const c of req) n += (c as Buffer).length;
  return n;
};
const section = (page: Page, name: string) => page.getByRole("region", { name, exact: true });
const row = (page: Page, where: string, name: string) => section(page, where).getByRole("listitem").filter({ hasText: name });

async function choose(page: Page, files: { name: string; size: number }[]) {
  const chooser = page.waitForEvent("filechooser");
  await page.getByRole("button", { name: "Upload", exact: true }).first().click();
  await (await chooser).setFiles(files.map((f) => ({ name: f.name, mimeType: "application/octet-stream", buffer: Buffer.alloc(f.size, "x") })));
  await page.getByRole("dialog").getByRole("button", { name: /^Upload/ }).click();
}

test("lists what other programs do, and what's over", async ({ page }) => {
  await openApp(page, [], {
    "GET /api/transfers": (_, res) => json(res, 200, {
      uploads: [
        session("a", "from-script.iso", { sending: true }),
        session("b", "interrupted.mkv", { error: "upload failed: the storage provider returned an error" }),
        session("c", "ready.zip", { status: "completed", offset: 20 * MB, updated_at: ago(120) }),
        session("d", "broken.zip", { status: "failed", error: "the folder was deleted during the upload" }),
      ],
      downloads: [{ id: 1, file_id: 3, name: "movie.mp4", size_bytes: 100 * MB, sent_bytes: 25 * MB, started_at: ago(1), api_key: "backup" }],
    }),
  });
  await page.getByRole("link", { name: "Transfers" }).click();
  await expect(row(page, "Now", "from-script.iso")).toContainText("another window or program · 40%");
  await expect(row(page, "Now", "movie.mp4")).toContainText("Downloading with the API key backup · 25% · 25.0 MB of 100 MB");
  await expect(row(page, "Interrupted", "interrupted.mkv")).toContainText("the storage provider returned an error");
  await expect(row(page, "Done", "ready.zip")).toContainText("Uploaded · 20.0 MB");
  await expect(row(page, "Done", "broken.zip")).toContainText("Failed: the folder was deleted during the upload");
});

test("an interrupted upload goes on with the same file, or is given up", async ({ page }) => {
  let list = [session("a", "big.bin"), session("b", "other.bin")];
  const cancelled: string[] = [];
  const chunks: string[] = [];
  let at = 8 * MB;
  const view = () => session("a", "big.bin", { offset: at, status: at === 20 * MB ? "completed" : "active", updated_at: ago(0) });
  const cancel = (id: string) => (_: IncomingMessage, res: ServerResponse) => {
    cancelled.push(id);
    list = list.filter((u) => u.id !== id);
    res.writeHead(204).end();
  };
  await openApp(page, [], {
    "GET /api/transfers": (_, res) => json(res, 200, { uploads: list, downloads: [] }),
    "GET /api/uploads/a": (_, res) => json(res, 200, view()),
    "PUT /api/uploads/a": async (req, res) => {
      chunks.push(req.headers["content-range"]!);
      at += await drain(req);
      if (at === 20 * MB) list = [];
      json(res, 200, view());
    },
    "DELETE /api/uploads/b": cancel("b"),
  });
  await page.getByRole("link", { name: "Transfers" }).click();
  const pick = async (size: number, name = "big.bin") => {
    const chooser = page.waitForEvent("filechooser");
    await page.getByRole("button", { name: "Go on with big.bin" }).click();
    await (await chooser).setFiles({ name, mimeType: "", buffer: Buffer.alloc(size, "x") });
  };
  await page.getByRole("button", { name: "Give up other.bin" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Give up" }).click();
  await expect(row(page, "Interrupted", "other.bin")).toHaveCount(0);
  expect(cancelled).toEqual(["b"]);
  await pick(19 * MB);
  await expect(page.getByText("That’s another file")).toBeVisible();
  await pick(20 * MB, "part02.bin");
  await expect(page.getByRole("dialog")).toContainText("This one is called part02.bin");
  await page.getByRole("dialog").getByRole("button", { name: "Cancel" }).click();
  expect(chunks).toHaveLength(0);
  await pick(20 * MB);
  await expect(page.getByText("Uploaded big.bin")).toBeVisible();
  expect(chunks).toEqual([`bytes ${8 * MB}-${16 * MB - 1}/${20 * MB}`, `bytes ${16 * MB}-${20 * MB - 1}/${20 * MB}`]);
  await expect(row(page, "Done", "big.bin")).toContainText("Uploaded");
  await page.getByRole("button", { name: "Clear finished" }).click();
  await expect(page.getByText("Nothing on its way")).toBeVisible();
});

for (const [what, answers, says] of [
  ["is gone", { get: 404, put: 0 }, "this upload has expired"],
  ["can’t be stored", { get: 200, put: 502 }, "the storage provider returned an error"],
] as const) {
  test(`going on with an upload that ${what} never starts another one`, async ({ page }) => {
    await page.clock.install();
    const sent: string[] = [];
    const other = (what: string) => (_: IncomingMessage, res: ServerResponse) => {
      sent.push(what);
      json(res, 500, { error: "not expected" });
    };
    await openApp(page, [], {
      "GET /api/transfers": (_, res) => json(res, 200, { uploads: [session("a", "big.bin")], downloads: [] }),
      "GET /api/uploads/a": (_, res) => (answers.get === 404 ? json(res, 404, { error: "gone" }) : json(res, 200, session("a", "big.bin"))),
      "PUT /api/uploads/a": async (req, res) => {
        await drain(req);
        json(res, answers.put, { error: "the storage provider returned an error" });
      },
      "DELETE /api/uploads/a": other("cancel"),
      "POST /api/uploads": other("start"),
      "POST /api/files/upload": other("upload"),
    });
    await page.getByRole("link", { name: "Transfers" }).click();
    const chooser = page.waitForEvent("filechooser");
    await page.getByRole("button", { name: "Go on with big.bin" }).click();
    await (await chooser).setFiles({ name: "big.bin", mimeType: "", buffer: Buffer.alloc(20 * MB, "x") });
    for (const failed = page.getByRole("button", { name: "Try big.bin again" }); !(await failed.isVisible());) {
      await page.clock.runFor(5000);
      await page.waitForTimeout(50);
    }
    await expect(row(page, "Done", "big.bin")).toContainText(says);
    expect(sent).toEqual([]);
  });
}

test("a large upload waits for its turn, too", async ({ page }) => {
  let tries = 0;
  let at = 0;
  const view = () => session("a", "big.bin", { offset: at, status: at === 20 * MB ? "completed" : "active", file: { id: 9 } });
  await openApp(page, [], {
    "GET /api/transfers": (_, res) => json(res, 200, { uploads: [], downloads: [] }),
    "POST /api/uploads": (_, res) => json(res, 201, view()),
    "PUT /api/uploads/a": async (req, res) => {
      const n = await drain(req);
      if (++tries === 2) return json(res, 429, { error: "too many uploads at a time" });
      at += n;
      json(res, 200, view());
    },
  });
  await choose(page, [{ name: "big.bin", size: 20 * MB }]);
  await expect(page.getByText("Waiting for other uploads…")).toBeVisible();
  await expect(page.getByText("Uploaded big.bin")).toBeVisible({ timeout: 15_000 });
  expect(tries).toBe(4);
});

test("uploads can be cancelled and tried again", async ({ page }) => {
  let deleted = 0;
  let fail = true;
  await openApp(page, [], {
    "GET /api/transfers": (_, res) => json(res, 200, { uploads: [], downloads: [] }),
    "POST /api/uploads": async (req, res) => {
      await drain(req);
      json(res, 201, session("a", "big.bin", { offset: 0 }));
    },
    "PUT /api/uploads/a": (req) => void drain(req).catch(() => {}), // never answers
    "DELETE /api/uploads/a": (_, res) => {
      deleted++;
      res.writeHead(204).end();
    },
    "POST /api/files/upload": async (req, res) => {
      await drain(req);
      if (fail) json(res, 507, { error: "no storage account has enough free space" });
      else json(res, 201, { id: 9, name: "small.txt" });
    },
  });
  await choose(page, [{ name: "big.bin", size: 20 * MB }, { name: "dropped.txt", size: 10 }, { name: "small.txt", size: 10 }]);
  await expect(page.getByText("2 more files waiting")).toBeVisible();
  await page.getByRole("link", { name: "All transfers" }).click();
  await expect(row(page, "Now", "small.txt")).toContainText("Waiting");
  await page.getByRole("button", { name: "Cancel uploading dropped.txt" }).click();
  await expect(row(page, "Now", "dropped.txt")).toHaveCount(0);
  await page.getByRole("button", { name: "Cancel uploading big.bin" }).click();
  await expect.poll(() => deleted).toBe(1);
  await expect(row(page, "Done", "small.txt")).toContainText("Failed: no storage account has enough free space");
  await expect(page.getByText("big.bin")).toHaveCount(0);
  await expect(page.getByText("dropped.txt")).toHaveCount(0);
  expect(await page.evaluate(() => localStorage.getItem("unidisk_uploads"))).toBe("{}");
  fail = false;
  await page.getByRole("button", { name: "Try small.txt again" }).click();
  await expect(row(page, "Done", "small.txt")).toContainText("Uploaded");
});

test("too many uploads at a time: it waits for its turn", async ({ page }) => {
  let tries = 0;
  await openApp(page, [], {
    "GET /api/transfers": (_, res) => json(res, 200, { uploads: [], downloads: [] }),
    "POST /api/files/upload": async (req, res) => {
      await drain(req);
      if (++tries === 1) json(res, 429, { error: "too many uploads at a time" });
      else json(res, 201, { id: 9, name: "small.txt" });
    },
  });
  await choose(page, [{ name: "small.txt", size: 10 }]);
  await expect(page.getByText("Uploaded small.txt")).toBeVisible({ timeout: 15_000 });
  expect(tries).toBe(2);
});
