import { expect, test, type Page } from "@playwright/test";

// Deleting, the recycle bin and restoring, against the demo build.

async function signIn(page: Page, email = "admin@unidisk.local") {
  await page.goto("./");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

async function remove(page: Page, name: string) {
  await page.getByRole("button", { name: `Actions for ${name}` }).click();
  await page.getByRole("menuitem", { name: "Delete" }).click();
}

const openBin = (page: Page) => page.getByRole("link", { name: "Recycle bin", exact: true }).click();
const row = (page: Page, name: string) => page.getByRole("row").filter({ hasText: name });

test("a deleted folder can be brought back at once", async ({ page }) => {
  await signIn(page);
  const folder = page.getByRole("button", { name: "Backups", exact: true });
  await expect(folder).toBeVisible();
  await remove(page, "Backups");
  await expect(page.getByText("Moved “Backups” to the recycle bin")).toBeVisible();
  await expect(page.getByRole("dialog")).toHaveCount(0); // nothing to confirm: it can be undone
  await expect(folder).toHaveCount(0);

  await page.getByRole("button", { name: "Undo" }).click();
  await expect(page.getByText("“Backups” is back")).toBeVisible();
  await folder.click();
  await expect(page.getByText("db-2026-08-14.sql.gz")).toBeVisible();
});

test("a deleted file isn't found any more, and goes back to its folder", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "Documents", exact: true }).click();
  await remove(page, "invoice-0042.pdf");
  await expect(page.getByText("Moved “invoice-0042.pdf” to the recycle bin")).toBeVisible();
  await page.getByLabel("Search files and folders").fill("invoice-0042");
  await expect(page.getByText("No matching files")).toBeVisible();

  await openBin(page);
  const item = row(page, "invoice-0042.pdf");
  await expect(item).toContainText("Goes back to Documents");
  await expect(item).toContainText("by you");
  await expect(item).toContainText("in 30 days");
  await item.getByRole("button", { name: "Restore invoice-0042.pdf" }).click();
  await expect(page.getByText("Restored “invoice-0042.pdf” to Documents")).toBeVisible();
  await expect(item).toHaveCount(0);

  await page.getByRole("link", { name: "Files", exact: true }).click();
  await page.getByRole("button", { name: "Documents", exact: true }).click();
  await expect(row(page, "invoice-0042.pdf")).toBeVisible();
});

test("undo works from the recycle bin too", async ({ page }) => {
  await signIn(page);
  await remove(page, "Backups");
  await openBin(page);
  await expect(row(page, "Backups")).toBeVisible();
  await page.getByRole("button", { name: "Undo" }).click();
  await expect(page.getByText("“Backups” is back")).toBeVisible();
  await expect(row(page, "Backups")).toHaveCount(0);
});

test("a taken name gets a new one", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "Documents", exact: true }).click();
  await remove(page, "Contracts");
  await expect(page.getByText("Moved “Contracts” to the recycle bin")).toBeVisible();
  await page.getByRole("button", { name: "New folder" }).click();
  await page.getByRole("dialog").getByRole("textbox").fill("Contracts");
  await page.getByRole("dialog").getByRole("button", { name: /Create/ }).click();
  await expect(page.getByText("Folder created")).toBeVisible();
  await openBin(page);
  await page.getByRole("button", { name: "Restore Contracts" }).click();
  await expect(page.getByText("It’s called “Contracts (restored)” now")).toBeVisible();
});

test("deleting for good and emptying the bin ask first", async ({ page }) => {
  await signIn(page);
  await openBin(page);
  await expect(page.getByText("can be restored for 30 days")).toBeVisible();
  await page.getByRole("button", { name: "Delete budget-draft.xlsx for good" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("can’t be undone");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(row(page, "budget-draft.xlsx")).toBeVisible();
  await page.getByRole("button", { name: "Delete budget-draft.xlsx for good" }).click();
  await dialog.getByRole("button", { name: "Delete for good" }).click();
  await expect(row(page, "budget-draft.xlsx")).toHaveCount(0);

  // devbot's file was deleted by the admin: it isn't the admin's to lose.
  await page.getByRole("button", { name: "Empty recycle bin" }).click();
  await expect(dialog).toContainText("3 files");
  await dialog.getByRole("button", { name: "Empty it" }).click();
  await expect(page.getByText("The recycle bin is empty", { exact: true }).first()).toBeVisible();
  await expect(row(page, "Old website")).toHaveCount(0);
  await page.getByRole("button", { name: "Everyone’s" }).click();
  await expect(row(page, "unidisk-windows-old.zip")).toContainText("belongs to devbot@unidisk.local");
});

test("with the bin off, deleting asks first and is permanent", async ({ page }) => {
  await signIn(page);
  await page.getByRole("link", { name: "Storage Pool" }).click();
  const setting = page.getByRole("combobox", { name: "Keep deleted items for" });
  await expect(setting).toHaveText("Keep for 30 days");
  await setting.click();
  await page.getByRole("option", { name: "Off" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("permanent for everyone");
  await dialog.getByRole("button", { name: "Turn off" }).click();
  await expect(setting).toHaveText("Off: delete right away");

  await page.getByRole("link", { name: "Files", exact: true }).click();
  const folder = page.getByRole("button", { name: "Backups", exact: true });
  await expect(folder).toBeVisible();
  await remove(page, "Backups");
  await expect(dialog).toContainText("everything inside it for good, also from the storage provider");
  await dialog.getByRole("button", { name: "Delete" }).click();
  await expect(page.getByText("Deleted Backups")).toBeVisible();
  await expect(folder).toHaveCount(0);
  await openBin(page);
  await expect(page.getByText("The recycle bin is off")).toBeVisible();
  await expect(row(page, "Old website")).toBeVisible(); // kept until its date
  await expect(row(page, "Backups")).toHaveCount(0);
});

test("storage pages tell what the bin takes up", async ({ page }) => {
  await signIn(page);
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await expect(page.getByText(/Another 5 files .* also take up space/)).toBeVisible();
  await page.getByRole("link", { name: "the recycle bin", exact: true }).click();
  await expect(page.getByRole("button", { name: "Everyone’s" })).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByRole("row")).toHaveCount(4);
});

test("who may not delete has no recycle bin", async ({ page }) => {
  await signIn(page, "maya@unidisk.local");
  await expect(page.getByRole("link", { name: "Shared", exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "Recycle bin", exact: true })).toHaveCount(0);
  await page.goto("./#/trash");
  await expect(page.getByRole("heading", { name: "Recycle bin" })).toHaveCount(0);
});
