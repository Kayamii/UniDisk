import { expect, test, type Page } from "@playwright/test";

// Compression in the demo. How it goes with a server is in app/compress.spec.ts.

async function signIn(page: Page, email = "admin@unidisk.local") {
  await page.goto("./");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

async function openDialog(page: Page, name: string) {
  await page.getByRole("button", { name: `Actions for ${name}` }).click();
  await page.getByRole("menuitem", { name: "Compress" }).click();
  return page.getByRole("dialog");
}

test("compressing a folder saves space, and the storage page says how much", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "Documents", exact: true }).click();
  await page.locator("input[type=file][multiple]").setInputFiles({ name: "server.log", mimeType: "text/plain", buffer: Buffer.alloc(2 * 1024 * 1024, "log ") });
  await expect(page.getByRole("row").filter({ hasText: "server.log" })).toBeVisible();
  await page.getByRole("link", { name: "Files" }).click();
  let dialog = await openDialog(page, "Documents");
  await dialog.getByRole("button", { name: "Compress" }).click();
  await expect(dialog.getByText("1.4 MB saved")).toBeVisible();
  await expect(dialog.getByText("Left as they are:")).toBeVisible();
  await dialog.getByRole("button", { name: "Close" }).first().click();

  dialog = await openDialog(page, "README.md");
  await dialog.getByRole("button", { name: "Compress" }).click();
  await expect(dialog.getByText("Files under 1 MB aren’t compressed")).toBeVisible();
  await dialog.getByRole("button", { name: "Close" }).first().click();

  await page.getByRole("link", { name: "Storage Pool" }).click();
  await expect(page.getByText("1.4 MB saved")).toBeVisible();
  await page.getByRole("combobox", { name: "What to compress" }).click();
  await page.getByRole("option", { name: "All files that get smaller" }).click();
  await page.getByRole("button", { name: "Compress all" }).click();
  await expect(page.getByText("Files are compressed in the background")).toBeVisible();
  await expect(page.getByRole("combobox", { name: "What to compress" })).toHaveText("All files that get smaller");
});

test("others don't see it", async ({ page }) => {
  await signIn(page, "maya@unidisk.local");
  await page.getByRole("button", { name: /^Actions for/ }).first().click();
  await expect(page.getByRole("menuitem").first()).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Compress" })).toHaveCount(0);
});
