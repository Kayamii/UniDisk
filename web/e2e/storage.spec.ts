import { expect, test, type Page } from "@playwright/test";

// The storage page (UD-014): people see what they store themselves; the pool
// and everyone's usage are for admins. Against the demo build.

const DEVBOT = "devbot@unidisk.local";

async function signIn(page: Page, email: string) {
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

test.beforeEach(async ({ page }) => page.goto("./"));

test("someone who uploads sees their own storage, not the pool", async ({ page }) => {
  await signIn(page, DEVBOT);
  await expect(page.getByRole("link", { name: "Storage Pool" })).toHaveCount(0);
  await page.locator("input[type=file]").setInputFiles([
    { name: "holiday.png", mimeType: "image/png", buffer: Buffer.alloc(3 * 1024 * 1024) },
  ]);
  await page.getByRole("dialog").getByRole("button", { name: "Upload" }).click();
  await expect(page.getByText("Uploaded holiday.png")).toBeVisible();

  await page.getByRole("link", { name: "My storage" }).click();
  await expect(page.getByRole("heading", { name: "My storage" })).toBeVisible();
  const images = page.getByRole("list", { name: "By type" }).getByRole("listitem").filter({ hasText: "Images" });
  await expect(images).toContainText("1 file");
  await expect(images).toContainText("3.0 MB");
  await expect(page.getByText(/free for everyone/)).toBeVisible();
  // Nothing about accounts, other people or settings.
  await expect(page.getByText("Accounts", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Usage by user")).toHaveCount(0);
  await expect(page.getByText("Fill threshold")).toHaveCount(0);

  await page.getByRole("button", { name: /holiday\.png/ }).click();
  await expect(page.getByRole("dialog")).toContainText("holiday.png");
  await page.keyboard.press("Escape");
  await page.getByRole("link", { name: /You share/ }).click();
  await expect(page.getByRole("button", { name: "Shared by me" })).toHaveAttribute("aria-pressed", "true");
});

test("My storage follows an upload that finishes while it's open", async ({ page }) => {
  await signIn(page, DEVBOT);
  await page.locator("input[type=file]").setInputFiles([
    { name: "clip.mp4", mimeType: "video/mp4", buffer: Buffer.alloc(40 * 1024 * 1024) },
  ]);
  await page.getByRole("dialog").getByRole("button", { name: "Upload" }).click();
  await page.getByRole("link", { name: "My storage" }).click();
  await expect(page.getByRole("heading", { name: "My storage" })).toBeVisible();
  // Read before the upload was done, then again after it.
  await expect(page.getByRole("heading", { name: "Sharing" })).toBeVisible();
  await expect(page.getByText("Uploaded clip.mp4")).toHaveCount(0);
  await expect(page.getByRole("button", { name: /clip\.mp4/ })).toBeVisible();
});

test("a viewer has nothing of their own, and finds what's shared", async ({ page }) => {
  await signIn(page, "maya@unidisk.local");
  await page.getByRole("link", { name: "My storage" }).click();
  await expect(page.getByText("You don’t have files of your own.")).toBeVisible();
  await expect(page.getByText(/free for everyone/)).toHaveCount(0); // they can't upload
  await page.getByRole("link", { name: /shared with you/ }).click();
  await expect(page.getByRole("button", { name: "Shared with me" })).toHaveAttribute("aria-pressed", "true");
});

test("an admin sees the pool and who uses it", async ({ page }) => {
  await signIn(page, "admin@unidisk.local");
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await expect(page.getByText("Accounts", { exact: true })).toBeVisible();
  await expect(page.getByText("Usage by user")).toBeVisible();
  const rows = page.getByRole("table").getByRole("row");
  await expect(rows.nth(1)).toContainText("admin@unidisk.local (you)");
  await expect(rows.filter({ hasText: DEVBOT })).toBeVisible();
  await expect(rows.filter({ hasText: "maya@unidisk.local" })).toContainText("0%");
});

test("an admin sees what the pool holds", async ({ page }) => {
  await signIn(page, "admin@unidisk.local");
  await page.getByRole("link", { name: "Storage Pool" }).click();
  const types = page.getByRole("list", { name: "By type" }).getByRole("listitem");
  await expect(types.first()).toContainText("Archives"); // most bytes first
  const origins = page.getByRole("list", { name: "Uploaded or indexed" }).getByRole("listitem");
  await expect(origins).toHaveCount(2);
  // Both lists add up to the same number of files, which the summary gives.
  const files = async (rows: typeof types) =>
    (await rows.allInnerTexts()).reduce((n, text) => n + Number(/([\d,]+) files?/.exec(text)![1].replace(",", "")), 0);
  const total = await files(types);
  expect(await files(origins)).toBe(total);
  await expect(page.getByText(new RegExp(`in ${total} files and \\d+ folders`))).toBeVisible();

  const largest = page.getByRole("list", { name: "Largest files" }).getByRole("listitem");
  await expect(largest).toHaveCount(10);
  await expect(largest.first()).toContainText("db-2026-08-14.sql.gz");
  await expect(largest.first()).toContainText("in Backups · on ");
  await largest.first().getByRole("button").click();
  await expect(page.getByRole("dialog")).toContainText("db-2026-08-14.sql.gz");
});

test("uploads on a disconnected account are still counted, and said to be lost", async ({ page }) => {
  await signIn(page, "admin@unidisk.local");
  await page.getByRole("link", { name: "Providers" }).click();
  await page.getByRole("button", { name: "Disconnect Backblaze B2 · cold" }).click();
  await page.getByRole("button", { name: "Disconnect", exact: true }).click();
  await expect(page.getByText("Account disconnected")).toBeVisible();
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await expect(page.getByText(/^5 files \(.* MB\) can’t be opened/)).toBeVisible();
  const largest = page.getByRole("list", { name: "Largest files" }).getByRole("listitem").first();
  await expect(largest).toContainText("in Backups");
  await expect(largest).not.toContainText("Backblaze");
});

test("whoever manages accounts but not files sees no file names", async ({ page }) => {
  // The demo has no such role, so take files.all away from the admin's.
  await signIn(page, "admin@unidisk.local");
  await page.evaluate(() => {
    for (const key of Object.keys(localStorage)) {
      const value = localStorage.getItem(key)!;
      if (value.includes("files.all")) localStorage.setItem(key, value.replaceAll(/"files\.all",|,"files\.all"/g, ""));
    }
  });
  await page.reload();
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await expect(page.getByRole("list", { name: "By type" })).toBeVisible();
  await expect(page.getByText("Largest files")).toHaveCount(0);
});
