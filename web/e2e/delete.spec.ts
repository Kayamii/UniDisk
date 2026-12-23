import { expect, test } from "@playwright/test";

// Deleting from the file manager, against the demo build.

test("deleting a folder says what goes, and reports when it's done", async ({ page }) => {
  await page.goto("./");
  await page.getByLabel("Email").fill("admin@unidisk.local");
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();

  const folder = page.getByRole("button", { name: "Backups", exact: true });
  await expect(folder).toBeVisible();
  await page.getByRole("button", { name: "Actions for Backups" }).click();
  await page.getByRole("menuitem", { name: "Delete" }).click();
  const dialog = page.getByRole("alertdialog").or(page.getByRole("dialog"));
  await expect(dialog).toContainText("everything inside it, also from the storage provider");
  await dialog.getByRole("button", { name: "Delete" }).click();
  await expect(page.getByText("Deleted Backups")).toBeVisible();
  await expect(folder).toHaveCount(0);
});
