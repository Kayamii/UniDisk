import { expect, test } from "@playwright/test";
import { releaseNotes } from "../src/lib/utils";

test("the sidebar says which version is running", async ({ page }) => {
  await page.goto("./");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("UniDisk demo", { exact: true })).toBeVisible();
});

test("only releases link to release notes", () => {
  expect(releaseNotes("1.4.0")).toBe("https://github.com/Kayamii/UniDisk/releases/tag/v1.4.0");
  expect(releaseNotes("1.4.0-rc.1")).toBe("https://github.com/Kayamii/UniDisk/releases/tag/v1.4.0-rc.1");
  for (const v of ["", "dev", "demo", "main-abc1234", "1.4.0-3-gabc1234"]) expect(releaseNotes(v)).toBeUndefined();
});
