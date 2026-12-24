import { expect, test, type Page } from "@playwright/test";

// Sorting and filtering a folder (UD-031), against the demo build.

async function signIn(page: Page) {
  await page.goto("./");
  await page.getByLabel("Email").fill("admin@unidisk.local");
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}
async function open(page: Page, folder: string) {
  await page.getByRole("table").getByRole("button", { name: new RegExp(`^${folder}`) }).click();
}
async function choose(page: Page, label: string, option: string) {
  await page.getByRole("combobox", { name: label }).click();
  await page.getByRole("option", { name: option, exact: true }).click();
}
const title = (page: Page, name: string) => page.getByRole("columnheader", { name });
/** The names listed, in order. */
const listed = (page: Page) => page.getByRole("row").getByRole("button", { name: /^Actions for/ });
const expectNames = (page: Page, names: string[]) =>
  expect.poll(async () => (await listed(page).evaluateAll((all) => all.map((b) => b.getAttribute("aria-label")!.slice(12))))).toEqual(names);

test("clicking a column's title sorts by it, then turns it round", async ({ page }) => {
  await signIn(page);
  await open(page, "Documents");
  await expectNames(page, ["Contracts", "invoice-0042.pdf", "meeting-notes.md", "onboarding.txt"]);
  await expect(title(page, "Name")).toHaveAttribute("aria-sort", "ascending");
  await title(page, "Size").getByRole("button").click();
  await expectNames(page, ["Contracts", "invoice-0042.pdf", "meeting-notes.md", "onboarding.txt"]);
  await expect(title(page, "Size")).toHaveAttribute("aria-sort", "descending");
  await expect(title(page, "Name")).not.toHaveAttribute("aria-sort");
  await title(page, "Size").getByRole("button").click();
  await expectNames(page, ["Contracts", "onboarding.txt", "meeting-notes.md", "invoice-0042.pdf"]);
  await title(page, "Modified").getByRole("button").click();
  await expectNames(page, ["Contracts", "meeting-notes.md", "invoice-0042.pdf", "onboarding.txt"]);
  await expect(page.getByRole("combobox", { name: "Order" })).toHaveText("Newest first");

  // It's kept: in other folders, and after a reload.
  await page.reload();
  await expect(title(page, "Modified")).toHaveAttribute("aria-sort", "descending");
  await open(page, "Photos");
  await expectNames(page, ["profile.png", "sunset-timelapse.mp4", "team-offsite.png", "iceland-2025.jpg"]);
  await choose(page, "Order", "Type");
  await expectNames(page, ["iceland-2025.jpg", "profile.png", "team-offsite.png", "sunset-timelapse.mp4"]);
});

test("a folder can show one type, until another folder is opened", async ({ page }) => {
  await signIn(page);
  await page.getByLabel("Select README.md").check();
  await choose(page, "Show", "Folders");
  await expect(listed(page).first()).toBeVisible();
  await expect(page.getByLabel("Select README.md")).toHaveCount(0);
  await choose(page, "Show", "Any type");
  await expect(page.getByLabel("Select README.md")).not.toBeChecked(); // nothing hidden stays selected
  await choose(page, "Show", "Folders");
  await expect(page.getByLabel("Select README.md")).toHaveCount(0);
  await open(page, "Photos");
  await expect(page.getByRole("combobox", { name: "Show" })).toHaveText("Any type");
  await choose(page, "Show", "Videos");
  await expectNames(page, ["sunset-timelapse.mp4"]);
  await choose(page, "Show", "Archives");
  await expect(page.getByText("No archives in this folder")).toBeVisible();
  await page.getByRole("button", { name: "Show everything" }).click();
  await expect(listed(page)).toHaveCount(4);
  await page.getByRole("button", { name: "Home", exact: true }).click(); // everything again there too
  await expect(page.getByLabel("Select README.md")).toHaveCount(1);
});

test("a folder is never called empty before its answer is in", async ({ page }) => {
  await signIn(page);
  await open(page, "Photos");
  await choose(page, "Show", "Archives");
  await expect(page.getByText("No archives in this folder")).toBeVisible();
  // Everything that shows up from here on, however briefly.
  await page.evaluate(() => {
    const w = window as unknown as { seen: string; menus: number };
    w.seen = "";
    w.menus = 9;
    new MutationObserver(() => {
      w.seen += document.querySelector("main")!.textContent;
      w.menus = Math.min(w.menus, document.querySelectorAll('[role="group"][aria-label="This folder"]').length);
    }).observe(document.body, { childList: true, subtree: true, characterData: true });
  });
  await choose(page, "Show", "Images");
  await expect(listed(page)).toHaveCount(3);
  await choose(page, "Show", "Archives");
  await expect(page.getByText("No archives in this folder")).toBeVisible();
  await page.getByRole("button", { name: "Show everything" }).click();
  await expect(listed(page)).toHaveCount(4);
  const { seen, menus } = await page.evaluate(() => {
    const w = window as unknown as { seen: string; menus: number };
    return { seen: w.seen, menus: w.menus };
  });
  expect(seen).toContain("No archives in this folder");
  expect(seen).not.toContain("No images in this folder");
  expect(seen).not.toMatch(/folder is empty|No any type/i);
  expect(menus).toBe(1);
});

test("search results sort by their titles too, apart from folders", async ({ page }) => {
  await signIn(page);
  await page.getByRole("textbox", { name: "Search files and folders" }).fill("db-");
  await expectNames(page, ["db-2026-08-14.sql.gz", "db-2026-08-13.sql.gz", "db-2026-08-12.sql.gz"]);
  await title(page, "Size").getByRole("button").click();
  await expectNames(page, ["db-2026-08-14.sql.gz", "db-2026-08-12.sql.gz", "db-2026-08-13.sql.gz"]);
  await expect(page.getByRole("combobox", { name: "Order" })).toHaveText("Largest first");
  await page.getByRole("button", { name: "Clear search" }).click();
  await expect(title(page, "Name")).toHaveAttribute("aria-sort", "ascending");
  // What's shared is listed by when it was shared: nothing to choose there.
  await page.getByRole("link", { name: "Shared" }).click();
  await expect(title(page, "Name")).toBeVisible();
  await expect(title(page, "Name").getByRole("button")).toHaveCount(0);
  await expect(page.getByRole("combobox", { name: "Order" })).toHaveCount(0);
});

test("on a phone, the menus are there and nothing overflows", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 800 });
  await page.goto("./");
  await page.getByLabel("Email").fill("admin@unidisk.local");
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await choose(page, "Order", "Name, Z to A");
  await expect(listed(page).first()).toHaveAccessibleName("Actions for Release builds");
  expect((await page.getByRole("textbox", { name: "Search files and folders" }).boundingBox())!.width).toBeGreaterThan(250);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
});
