import { expect, test, type Page } from "@playwright/test";

// Upload requests in the app (UD-061), against the demo. The page that visitors
// see is served by the backend; upload-page.spec.ts has its script.

async function signIn(page: Page, email = "admin@unidisk.local") {
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

const row = (page: Page, name: string) => page.getByRole("list", { name: "Requests" }).getByRole("listitem").filter({ hasText: name });
const nav = (page: Page) => page.getByRole("link", { name: "Upload requests" });

test.beforeEach(async ({ page }) => page.goto("./"));

test("requesting files into a folder", async ({ page, context, browserName }) => {
  if (browserName === "chromium") await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await signIn(page);
  await page.getByRole("button", { name: "Actions for Photos" }).click();
  await page.getByRole("menuitem", { name: "Request files" }).click();
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByRole("alert")).toContainText("Say what you need");
  await page.getByLabel("What do you need?").fill("Wedding photos");
  await expect(page.getByRole("alert")).toHaveCount(0);
  await page.getByRole("button", { name: "Limits, file types and password" }).click();
  await page.getByLabel("Number of files").fill("0");
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByRole("alert")).toContainText("from 1 to");
  await page.getByLabel("Number of files").fill("200");
  await page.getByLabel("File types").fill(".JPG, h?ic");
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByRole("alert")).toContainText("endings like pdf");
  await page.getByLabel("File types").fill(".JPG, heic");
  await page.getByRole("checkbox", { name: "Ask for a password" }).check();
  await page.getByLabel("Password", { exact: true }).fill("open sesame");
  await page.getByRole("button", { name: "Create link" }).click();

  await expect(page.getByLabel("Link", { exact: true })).toHaveValue(/\/u\/[0-9a-f]{32}$/);
  await expect(page.getByText("They need the password too")).toBeVisible();
  const url = await page.getByLabel("Link", { exact: true }).inputValue();
  await page.getByRole("button", { name: "Copy" }).click();
  await expect(page.getByRole("button", { name: "Copied" })).toBeVisible();
  if (browserName === "chromium") expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(url);
  await page.getByRole("button", { name: "Done" }).click();

  await nav(page).click();
  await expect(row(page, "Wedding photos")).toContainText("to Photos · 0 of 200 files");
  await page.getByRole("button", { name: "Change Wedding photos" }).click();
  await expect(page.getByLabel("File types")).toHaveValue("jpg, heic");
  await page.getByLabel("Number of files").fill("10");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(row(page, "Wedding photos")).toContainText("0 of 10 files");
  await page.getByRole("button", { name: "Close Wedding photos" }).click();
  await page.getByRole("button", { name: "Close request" }).click();
  await expect(row(page, "Wedding photos")).toHaveCount(0);
  await page.getByRole("button", { name: "Ended (1)" }).click();
  await expect(row(page, "Wedding photos")).toContainText("Closed");
});

test("reviewing what was sent", async ({ page }) => {
  await signIn(page);
  await expect(nav(page)).toContainText("2 to review");
  await nav(page).click();
  await page.getByRole("button", { name: "Review 2 for Signed contracts" }).click();
  const dialog = page.getByRole("dialog");
  const waiting = dialog.getByRole("region", { name: "Waiting for your review" });
  await expect(waiting.getByRole("listitem")).toHaveCount(2);
  await expect(waiting.getByRole("listitem").first()).toContainText("from Priya Nair, priya@example.com");
  await expect(dialog.getByRole("region", { name: "Added" }).getByRole("listitem")).toHaveCount(1);

  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Download scan 0012.pdf" }).click()]);
  expect(download.suggestedFilename()).toBe("scan 0012.pdf");
  await page.getByRole("button", { name: "Reject scan 0012.pdf" }).click();
  await page.getByRole("button", { name: "Reject", exact: true }).click();
  await expect(page.getByText("Rejected “scan 0012.pdf”")).toBeVisible();
  await page.getByRole("button", { name: "Accept agreement-signed.pdf" }).click();
  await expect(page.getByText("Added “agreement-signed.pdf” to Contracts")).toBeVisible();
  await expect(waiting).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(nav(page)).not.toContainText("to review");

  await page.getByRole("link", { name: "Files", exact: true }).click();
  await page.getByRole("button", { name: "Documents", exact: true }).click();
  await page.getByRole("button", { name: "Contracts", exact: true }).click();
  await expect(page.getByRole("button", { name: "agreement-signed.pdf", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "scan 0012.pdf", exact: true })).toHaveCount(0);
});

test("accepting when the folder is in the recycle bin", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "Actions for Documents" }).click();
  await page.getByRole("menuitem", { name: "Delete" }).click();
  await nav(page).click();
  await expect(row(page, "Signed contracts")).toContainText("Not working: the folder was deleted");
  await page.getByRole("button", { name: "Review 2 for Signed contracts" }).click();
  await page.getByRole("button", { name: "Accept all 2" }).click();
  await expect(page.getByText("recycle bin; restore it first")).toBeVisible();
  await expect(page.getByRole("region", { name: "Waiting for your review" }).getByRole("listitem")).toHaveCount(2);
});

test("others don’t see the request, and who can’t upload has no page for it", async ({ page }) => {
  await signIn(page, "maya@unidisk.local");
  await page.goto("./#/requests");
  await expect(page.getByText("Signed contracts")).toHaveCount(0);
  await expect(page.getByRole("button", { name: /^Review/ })).toHaveCount(0);
});

test("the requests page fits a phone", async ({ page }) => {
  await signIn(page);
  await page.setViewportSize({ width: 360, height: 740 });
  await page.getByRole("button", { name: "Open menu, 2 to review" }).click();
  await nav(page).click();
  await expect(row(page, "Signed contracts")).toBeVisible();
  const wide = () => page.evaluate(() => document.documentElement.scrollWidth > innerWidth);
  expect(await wide()).toBe(false);
  await page.getByRole("button", { name: "Review 2 for Signed contracts" }).click();
  await expect(page.getByRole("button", { name: "Accept scan 0012.pdf" })).toBeVisible();
  expect(await wide()).toBe(false);
});

test("files that wait take up space, and disconnecting their account says that they're lost", async ({ page }) => {
  await signIn(page);
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await expect(page.getByText(/^2 files sent for upload requests wait for review and take up/)).toBeVisible();
  await page.getByRole("link", { name: "Providers" }).click();
  await page.getByRole("button", { name: /^Disconnect / }).first().click();
  await expect(page.getByRole("dialog")).toContainText("2 files that were sent for upload requests and wait for review there will be lost");
  await page.getByRole("button", { name: "Disconnect", exact: true }).click();
  await expect(page.getByText("Account disconnected")).toBeVisible();
  await page.getByRole("link", { name: "Upload requests" }).click();
  await expect(row(page, "Signed contracts")).not.toContainText("review");
});

test("what waits for you is in My storage", async ({ page }) => {
  await signIn(page, "devbot@unidisk.local");
  await page.evaluate(() => { // the demo's request is the admin's
    for (const key of Object.keys(localStorage)) {
      const value = localStorage.getItem(key)!;
      localStorage.setItem(key, value.replaceAll('"created_by":"admin@unidisk.local"', '"created_by":"devbot@unidisk.local"'));
    }
  });
  await page.reload();
  await page.getByRole("link", { name: "My storage" }).click();
  await expect(page.getByText(/^2 files sent to you wait under Upload requests and take up/)).toBeVisible();
});
