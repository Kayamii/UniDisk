import { expect, test } from "@playwright/test";

test("the sidebar says which version is running", async ({ page }) => {
  await page.goto("./");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("UniDisk demo", { exact: true })).toBeVisible();
});
