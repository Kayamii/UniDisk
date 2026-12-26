import { readFileSync } from "node:fs";
import { expect, test, type Page, type Route } from "@playwright/test";
import { APP_URL } from "../../playwright.config";

// The page of an upload request (backend/internal/api/public), with its script,
// and a server made up here. requests_test.go has the real one's side.

const PUBLIC = new URL("../../../backend/internal/api/public/", import.meta.url);
const file = (name: string) => readFileSync(new URL(name, PUBLIC), "utf8");
const AT = `${APP_URL}u/token`;

/** The upload page as its template makes it, if everything in it applies. */
function render(): string {
  const values: Record<string, string> = {
    ".CSS": file("page.css"), ".Title": "Photos", ".Name": "Photos", ".Text": "All of them, please", ".Action": "/u/token",
    ".Upload.MaxBytes": "1000", ".Upload.Ext": ".txt,.pdf", ".Upload.Limits": "Up to 5 files.", ".Until": "tomorrow", ".Upload.JS": file("upload.js"),
  };
  const html = file("page.html");
  const [head, ...kinds] = html.split(/\{\{(?:else )?if eq \.Kind "\w+"\}\}\n<main/);
  const main = kinds.find((k) => k.includes('id="upload"'))!.split("\n{{else}}\n")[0];
  return `${head}<main${main}</body></html>`.replace(/\{\{(if [^}]+|end)\}\}/g, "")
    .replace(/\{\{([^}]+)\}\}/g, (_, name: string) => {
      if (!(name in values)) throw new Error(`the test has no ${name}`);
      return values[name];
    });
}

interface Sent { name: string; size: number; data: string; chunks: number; status: string }

/** A server with parts of 10 bytes. before can answer a request in its place. */
async function serve(page: Page, before?: (route: Route, method: string, sent: Sent | undefined) => Promise<boolean> | boolean) {
  const sent = new Map<string, Sent>();
  await page.route(`${AT}**`, async (route) => {
    const req = route.request(), method = req.method(), path = new URL(req.url()).pathname;
    if (path === "/u/token") return route.fulfill({ contentType: "text/html", body: render() });
    const id = path.split("/")[4];
    const u = sent.get(id);
    if (await before?.(route, method, u)) return;
    const view = (id: string, u: Sent) => ({ id, name: u.name, size_bytes: u.size, chunk_size: 10, offset: u.data.length, status: u.status });
    if (method === "POST") {
      const { name, size } = req.postDataJSON();
      const id = `up${sent.size + 1}`;
      const u = { name, size, data: "", chunks: 0, status: "active" };
      sent.set(id, u);
      return route.fulfill({ status: 201, json: view(id, u) });
    }
    if (!u) return route.fulfill({ status: 404, json: { error: "gone" } });
    if (method === "DELETE") { sent.delete(id); return route.fulfill({ status: 204 }); }
    if (method === "PUT") {
      const from = Number(req.headers()["content-range"].match(/bytes (\d+)-/)![1]);
      if (from !== u.data.length) return route.fulfill({ status: 409, json: view(id, u) });
      u.data += req.postData();
      u.chunks++;
      if (u.data.length === u.size) u.status = "completed";
    }
    return route.fulfill({ json: view(id, u) });
  });
  await page.goto(AT);
  return sent;
}

const text = (name: string, body: string) => ({ name, mimeType: "text/plain", buffer: Buffer.from(body) });
const choose = (page: Page, ...files: ReturnType<typeof text>[]) => page.locator("#input").setInputFiles(files);
const row = (page: Page, name: string) => page.getByRole("list", { name: "Files to send" }).getByRole("listitem").filter({ hasText: name });
const LONG = "0123456789abcdefghijABCDE";

test("sending files in parts", async ({ page }) => {
  const sent = await serve(page);
  await expect(page.getByRole("button", { name: /^Send/ })).toHaveCount(0);
  await choose(page, text("a.txt", LONG), text("b.txt", "short"), text("c.exe", "x"), text("d.txt", "y".repeat(1001)), text("e.txt", ""));
  await expect(row(page, "c.exe")).toContainText("Only .txt, .pdf");
  await expect(row(page, "d.txt")).toContainText("Too large: up to 1000 B");
  await expect(row(page, "e.txt")).toContainText("empty");
  await page.getByLabel("Your name").fill("Ana");
  await page.getByRole("button", { name: "Send 2 files" }).click();
  await expect(page.getByRole("status")).toHaveText("Thank you. 2 files were sent.");
  await expect(row(page, "a.txt")).toContainText("Sent");
  expect([...sent.values()].map((u) => [u.name, u.data, u.chunks])).toEqual([["a.txt", LONG, 3], ["b.txt", "short", 1]]);
  expect(await page.evaluate(() => localStorage.length)).toBe(0);
});

test("a dropped connection goes on by itself", async ({ page }) => {
  let drops = 0;
  const sent = await serve(page, async (route, method, u) => {
    if (method !== "PUT" || u?.data.length !== 10 || drops > 0) return false;
    drops++;
    await route.abort();
    return true;
  });
  await choose(page, text("a.txt", LONG));
  await page.getByRole("button", { name: "Send 1 file" }).click();
  await expect(row(page, "a.txt")).toContainText("Waiting for the connection");
  await expect(page.getByRole("status")).toHaveText("Thank you. 1 file was sent.", { timeout: 10_000 });
  expect([...sent.values()].map((u) => u.data)).toEqual([LONG]);
});

test("after a reload, the same file goes on where it stopped", async ({ page }) => {
  let hold = true;
  const sent = await serve(page, (_, method, u) => hold && method === "PUT" && u?.data.length === 10); // no answer
  const a = { ...text("a.txt", LONG) };
  await page.locator("#input").setInputFiles(a);
  // The same file has the same time; those made up here get the current one.
  await page.getByRole("button", { name: "Send 1 file" }).click();
  await expect.poll(() => sent.get("up1")?.data.length).toBe(10);
  const remembered = await page.evaluate(() => Object.entries(localStorage)[0]);
  expect(remembered[1]).toContain("up1");
  hold = false;
  page.on("dialog", (d) => void d.accept()); // leaving while sending asks first
  await page.reload();
  await expect(page.getByText("You have an unfinished file here")).toBeVisible();
  await page.evaluate(([key, value]) => {
    const dropped = new File(["0123456789abcdefghijABCDE"], "a.txt", { lastModified: 5 });
    localStorage.setItem(key, value.replace(/a\.txt\|25\|\d+/, "a.txt|25|5"));
    const data = new DataTransfer();
    data.items.add(dropped);
    dispatchEvent(new DragEvent("drop", { dataTransfer: data }));
  }, remembered);
  await page.getByRole("button", { name: "Send 1 file" }).click();
  await expect(page.getByRole("status")).toHaveText("Thank you. 1 file was sent.");
  expect(sent.size).toBe(1);
  expect(sent.get("up1")).toMatchObject({ data: LONG, chunks: 3 });
});

test("a refused file says why, and can be sent again", async ({ page }) => {
  let full = true;
  await serve(page, async (route, method) => {
    if (method !== "POST" || !full) return false;
    await route.fulfill({ status: 410, json: { error: "no more files can be sent with this link" } });
    return true;
  });
  await choose(page, text("a.txt", "aaa"), text("b.txt", "bbb"));
  await page.getByRole("button", { name: "Send 2 files" }).click();
  await expect(row(page, "a.txt")).toContainText("No more files can be sent with this link");
  await expect(page.getByRole("status")).toBeFocused();
  await expect(page.getByRole("status")).toHaveText("2 files couldn’t be sent.");
  full = false;
  await page.getByRole("button", { name: "Remove a.txt" }).click();
  await page.getByRole("button", { name: "Try again" }).click();
  await expect(row(page, "b.txt")).toContainText("Sent");
});

test("a slow server isn't a lost connection", async ({ page }) => {
  // Every part is answered before it's stored, more often than failures are allowed.
  let busy = false;
  await page.clock.install();
  const sent = await serve(page, async (route, method, u) => {
    if (!u || (method !== "PUT" && method !== "GET")) return false;
    const view = { id: "up1", name: u.name, size_bytes: u.size, chunk_size: 10, status: "active" };
    if (method === "PUT") {
      busy = true;
      await route.fulfill({ status: 202, json: { ...view, offset: u.data.length, busy } });
      u.data += route.request().postData();
      u.chunks++;
      return true;
    }
    busy = false;
    if (u.data.length === u.size) u.status = "completed";
    return false;
  });
  await choose(page, text("a.txt", LONG.repeat(5)));
  await page.getByRole("button", { name: "Send 1 file" }).click();
  await expect(async () => {
    await page.clock.runFor(2000);
    await expect(page.getByRole("status")).toHaveText("Thank you. 1 file was sent.", { timeout: 50 });
  }).toPass({ timeout: 20_000 });
  expect(sent.get("up1")).toMatchObject({ data: LONG.repeat(5), chunks: 13 });
});

test("waiting for its turn ends when the file is removed", async ({ page }) => {
  await serve(page, async (route, method, u) => {
    if (method !== "PUT" || u?.name !== "a.txt") return false;
    await route.fulfill({ status: 429, headers: { "Retry-After": "900" }, json: { error: "too many uploads at a time" } });
    return true;
  });
  await choose(page, text("a.txt", LONG), text("b.txt", "bbb"));
  await page.getByRole("button", { name: "Send 2 files" }).click();
  await expect(row(page, "a.txt")).toContainText("Waiting for its turn");
  await page.getByRole("button", { name: "Cancel a.txt" }).click();
  await expect(page.getByRole("status")).toHaveText("Thank you. 1 file was sent.");
});

test("beginning again after a lost answer uses the same key", async ({ page }) => {
  const keys: string[] = [];
  await serve(page, async (route, method) => {
    if (method !== "POST") return false;
    keys.push(route.request().postDataJSON().key);
    if (keys.length > 1) return false;
    await route.abort();
    return true;
  });
  await choose(page, text("a.txt", "aaa"));
  await page.getByRole("button", { name: "Send 1 file" }).click();
  await expect(page.getByRole("status")).toHaveText("Thank you. 1 file was sent.", { timeout: 10_000 });
  expect(keys[0]).toMatch(/^[0-9a-f]{32}$/);
  expect(keys).toEqual([keys[0], keys[0]]);
});

test("a connection that stalls is given up, and the upload goes on", async ({ page }) => {
  await page.clock.install();
  let stuck = false;
  const sent = await serve(page, (_, method) => {
    if (method !== "PUT" || stuck) return false;
    return (stuck = true); // no answer
  });
  await choose(page, text("a.txt", LONG));
  await page.getByRole("button", { name: "Send 1 file" }).click();
  await expect.poll(() => stuck).toBe(true);
  await page.clock.runFor(61_000);
  await expect(row(page, "a.txt")).toContainText("Waiting for the connection");
  await page.clock.runFor(3000);
  await expect(page.getByRole("status")).toHaveText("Thank you. 1 file was sent.");
  expect(sent.get("up1")?.data).toBe(LONG);
});

test("an unfinished file is forgotten when it can't go on any more", async ({ page }) => {
  await serve(page);
  const visit = async (days: number) => {
    await page.evaluate((at) => localStorage.setItem("unidisk-sent:/u/token", JSON.stringify({ "a.txt|3|5": { id: "up1", at } })),
      Date.now() - days * 86_400_000);
    await page.reload();
  };
  await visit(5);
  await expect(page.getByText("You have an unfinished file here")).toBeVisible();
  await visit(7);
  await expect(page.getByRole("button", { name: "Choose files" })).toBeVisible();
  await expect(page.getByText("You have an unfinished file here")).toBeHidden();
});

test("cancelling one gives its place back, and the next one goes on", async ({ page }) => {
  const sent = await serve(page, (_, method, u) => method === "PUT" && u?.name === "a.txt"); // never answered
  await choose(page, text("a.txt", LONG), text("b.txt", "bbb"));
  await page.getByRole("button", { name: "Send 2 files" }).click();
  await page.getByRole("button", { name: "Cancel a.txt" }).click();
  await expect(page.getByRole("status")).toHaveText("Thank you. 1 file was sent.");
  await expect.poll(() => [...sent.values()].map((u) => u.name)).toEqual(["b.txt"]);
});

test("the upload page fits a phone", async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 740 });
  await serve(page);
  await choose(page, text(`${"long-name-".repeat(12)}.txt`, "aaa"));
  expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false);
});
