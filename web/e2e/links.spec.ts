import { expect, test, type Page } from "@playwright/test";

// Public links with options, and the page for them (UD-060), against the demo.

const MAYA = "maya@unidisk.local";

async function signIn(page: Page, email = "admin@unidisk.local") {
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

const row = (page: Page, name: string) => page.getByRole("list", { name: "Links" }).getByRole("listitem").filter({ hasText: name });
const openLinks = (page: Page) => page.getByRole("link", { name: "Public links" }).click();

test.beforeEach(async ({ page }) => page.goto("./"));

test("a link to a folder with a password and a limit", async ({ page, context, browserName }) => {
  if (browserName === "chromium") await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await signIn(page);
  await page.getByRole("button", { name: "Actions for Documents" }).click();
  await page.getByRole("menuitem", { name: "Share" }).click();
  await expect(page.getByText("also what’s added later")).toBeVisible();
  await page.getByRole("button", { name: "Password, limit and note" }).click();

  // What's ticked has to be filled in.
  await page.getByRole("checkbox", { name: "Ask for a password" }).check();
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByRole("alert")).toHaveText("Enter a password, or untick it.");
  await page.getByLabel("Password", { exact: true }).fill("abc");
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByRole("alert")).toContainText("at least 4");
  await page.getByLabel("Password", { exact: true }).fill("open sesame");
  await page.getByRole("checkbox", { name: "Limit the downloads" }).check();
  await page.getByLabel("Number of downloads").fill("0");
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByRole("alert")).toContainText("from 1 to");
  await page.getByLabel("Number of downloads").fill("5");
  await page.getByLabel(/^Note/).fill("For the auditors");
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByText(/Works until .* · password · 0 of 5 downloads/)).toBeVisible();
  await expect(page.getByText("For the auditors")).toBeVisible();
  await page.getByRole("button", { name: "Done" }).click();

  await openLinks(page);
  await expect(row(page, "Documents")).toContainText("For the auditors");
  await expect(row(page, "Documents")).toContainText("Has a password");
  await page.getByRole("button", { name: "Copy the link to Documents" }).click();
  await expect(row(page, "Documents")).toContainText("Copied");
});

test("changing a link, and seeing how it was used", async ({ page }) => {
  await signIn(page);
  await openLinks(page);
  await expect(row(page, "quarterly-report.pdf")).toContainText("12 downloads");
  await page.getByRole("button", { name: "Change the link to quarterly-report.pdf" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("list", { name: /Uses/ })).toContainText("Visitor 3 downloaded quarterly-report.pdf");
  await dialog.getByRole("combobox", { name: "How long it works" }).click();
  await page.getByRole("option", { name: "Until I remove it" }).click();
  await dialog.getByRole("checkbox", { name: "Limit the downloads" }).check();
  await dialog.getByLabel("Number of downloads").fill("12");
  await dialog.getByRole("button", { name: "Save" }).click();

  // That's as many as there were: it's used up now.
  await expect(page.getByText("No working links")).toBeVisible();
  await page.getByRole("button", { name: "Ended (1)" }).click();
  await expect(row(page, "quarterly-report.pdf")).toContainText("All its downloads are used up · 12 of 12 downloads");
  await page.getByRole("button", { name: "Change the link to quarterly-report.pdf" }).click();
  await dialog.getByRole("checkbox", { name: "Limit the downloads" }).uncheck();
  await dialog.getByRole("button", { name: "Save" }).click();
  await page.getByRole("button", { name: "Working (1)" }).click();
  await expect(row(page, "quarterly-report.pdf")).toContainText("Never expires · 12 downloads");
});

test("revoking a link", async ({ page }) => {
  await signIn(page);
  await openLinks(page);
  await page.getByRole("button", { name: "Revoke the link to quarterly-report.pdf" }).click();
  await page.getByRole("button", { name: "Revoke link" }).click();
  await expect(page.getByText("No working links")).toBeVisible();
  await page.getByRole("button", { name: "Ended (1)" }).click();
  await expect(row(page, "quarterly-report.pdf")).toContainText("Revoked");
  await expect(row(page, "quarterly-report.pdf").getByRole("button")).toHaveCount(0);
});

test("admins see everyone’s links, others only their own", async ({ page }) => {
  await signIn(page, MAYA);
  await page.getByRole("button", { name: "Actions for quarterly-report.pdf" }).click();
  await page.getByRole("menuitem", { name: "Public link" }).click();
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByText(/Works until/)).toBeVisible();
  await page.getByRole("button", { name: "Done" }).click();
  await openLinks(page);
  await expect(page.getByRole("list", { name: "Links" }).getByRole("listitem")).toHaveCount(1); // not the admin's
  await expect(page.getByRole("button", { name: "Everyone’s" })).toHaveCount(0);

  await page.getByRole("button", { name: "Sign out" }).click();
  await signIn(page);
  await openLinks(page);
  await expect(page.getByRole("list", { name: "Links" }).getByRole("listitem")).toHaveCount(1);
  await page.getByRole("button", { name: "Everyone’s" }).click();
  await expect(row(page, `made by ${MAYA}`)).toBeVisible();
  await expect(row(page, "made by you")).toBeVisible();
});

test("the links page fits a phone", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 700 });
  await page.getByLabel("Email").fill("admin@unidisk.local");
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.getByRole("button", { name: "Open menu" }).click();
  await openLinks(page);
  await expect(page.getByRole("button", { name: "Revoke the link to quarterly-report.pdf" })).toBeInViewport();
  expect(await page.evaluate(() => document.querySelector("main")!.scrollWidth - document.querySelector("main")!.clientWidth)).toBe(0);
});

test("a link to a deleted file is listed without its name, and can be revoked", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "Actions for quarterly-report.pdf" }).click();
  await page.getByRole("menuitem", { name: "Delete" }).click();
  await expect(page.getByRole("button", { name: "quarterly-report.pdf", exact: true })).toHaveCount(0);
  await openLinks(page);
  await page.getByRole("button", { name: "Ended (1)" }).click();
  await expect(row(page, "Something you can’t open now")).toContainText("it was deleted");
  await page.getByRole("button", { name: "Revoke the link to Something you can’t open now" }).click();
  await page.getByRole("button", { name: "Revoke link" }).click();
  await expect(row(page, "Revoked")).toBeVisible();
});
