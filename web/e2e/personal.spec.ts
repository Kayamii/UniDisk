import { expect, test, type Page } from "@playwright/test";

// Recent files and favorites (UD-032), against the demo build.

async function signIn(page: Page, email = "admin@unidisk.local") {
  await page.goto("./");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
}
const nav = (page: Page, name: string) => page.getByRole("link", { name, exact: true }).click();
const row = (page: Page, name: string) => page.getByRole("row").filter({ has: page.getByRole("button", { name: `Actions for ${name}`, exact: true }) });
const star = (page: Page, name: string) => page.getByRole("button", { name: `Favorite ${name}`, exact: true });
const expectNames = (page: Page, names: string[]) =>
  expect.poll(() => page.getByRole("button", { name: /^Actions for/ }).evaluateAll((all) => all.map((b) => b.getAttribute("aria-label")!.slice(12)))).toEqual(names);
async function menu(page: Page, name: string, item: string) {
  await page.getByRole("button", { name: `Actions for ${name}`, exact: true }).click();
  await page.getByRole("menuitem", { name: item }).click();
}

test("recent lists what was opened, downloaded and uploaded, the latest first", async ({ page }) => {
  await signIn(page);
  await nav(page, "Recent");
  await expectNames(page, ["meeting-notes.md", "quarterly-report.pdf", "checksums.txt", "profile.png"]);
  await expect(page.getByText("Only you see this list")).toBeVisible();
  await expect(row(page, "meeting-notes.md")).toContainText("Opened");
  await expect(row(page, "meeting-notes.md")).toContainText("in Documents");
  // The admin's choice of whose files to list is for Files.
  await expect(page.getByRole("button", { name: "Recent", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "My files" })).toHaveCount(0);
  // Ordered by use, nothing else.
  await expect(page.getByRole("columnheader", { name: "Name" }).getByRole("button")).toHaveCount(0);

  await nav(page, "Files");
  await page.getByRole("table").getByRole("button", { name: /^README.md/ }).click();
  await expect(page.getByRole("dialog")).toContainText("Unified pool");
  await page.keyboard.press("Escape");
  await menu(page, "budget-2026.csv", "Download");
  await expect(page.getByRole("button", { name: "Actions for budget-2026.csv" })).toBeVisible();
  await nav(page, "Recent");
  await expectNames(page, ["budget-2026.csv", "README.md", "meeting-notes.md", "quarterly-report.pdf", "checksums.txt", "profile.png"]);
  await expect(row(page, "budget-2026.csv")).toContainText("Downloaded");

  // It follows what's done there.
  await menu(page, "meeting-notes.md", "Download");
  await expectNames(page, ["meeting-notes.md", "budget-2026.csv", "README.md", "quarterly-report.pdf", "checksums.txt", "profile.png"]);
  await expect(row(page, "meeting-notes.md")).toContainText("Downloaded");

  // From there to the folder it's in.
  await row(page, "meeting-notes.md").getByRole("button", { name: "in Documents" }).click();
  await expect(page.getByRole("button", { name: "Documents", exact: true })).toBeVisible();
  await expect(row(page, "invoice-0042.pdf")).toBeVisible();
});

test("a star makes a favorite, and undoes it", async ({ page }) => {
  await signIn(page);
  await expect(star(page, "quarterly-report.pdf")).toHaveAttribute("aria-pressed", "true");
  await expect(star(page, "Photos")).toHaveAttribute("aria-pressed", "false");
  await star(page, "Photos").click();
  await expect(star(page, "Photos")).toHaveAttribute("aria-pressed", "true");
  await menu(page, "quarterly-report.pdf", "Remove from favorites");
  await expect(star(page, "quarterly-report.pdf")).toHaveAttribute("aria-pressed", "false");
  await nav(page, "Favorites");
  await expectNames(page, ["Photos", "unidisk"]);
  await expect(row(page, "unidisk")).toContainText("in Projects");

  // Unmarked here, it stays until the page is opened again.
  await star(page, "unidisk").click();
  await expect(star(page, "unidisk")).toHaveAttribute("aria-pressed", "false");
  await star(page, "unidisk").click();
  await star(page, "Photos").click();
  await expect(star(page, "Photos")).toHaveAttribute("aria-pressed", "false");
  await expect.poll(() => page.evaluate(() =>
    JSON.parse(localStorage.getItem("unidisk_demo_state_v3")!).favorites.map((f: { file_id: number }) => f.file_id))).toEqual([60]); // saved
  await page.reload();
  await expectNames(page, ["unidisk"]);

  // A folder opens where it is.
  await page.getByRole("table").getByRole("button", { name: /^unidisk/ }).click();
  await expect(page.getByRole("button", { name: "Projects", exact: true })).toBeVisible();
  await expect(row(page, "docker-compose.yml")).toBeVisible();
});

test("favorites can be sorted and filtered, and found by searching", async ({ page }) => {
  await signIn(page);
  for (const name of ["README.md", "budget-2026.csv"]) await star(page, name).click();
  await expect(star(page, "budget-2026.csv")).toHaveAttribute("aria-pressed", "true");
  await nav(page, "Favorites");
  await expectNames(page, ["unidisk", "budget-2026.csv", "quarterly-report.pdf", "README.md"]);
  await page.getByRole("columnheader", { name: "Size" }).getByRole("button").click();
  await expectNames(page, ["unidisk", "quarterly-report.pdf", "budget-2026.csv", "README.md"]);
  await page.getByRole("combobox", { name: "Show" }).click();
  await page.getByRole("option", { name: "Images" }).click();
  await expect(page.getByText("No images among your favorites")).toBeVisible();
  await page.getByRole("textbox", { name: "Search files and folders" }).fill("quarterly");
  await expect(star(page, "quarterly-report.pdf")).toHaveAttribute("aria-pressed", "true");
});

test("each person has their own lists, of what they can still open", async ({ page }) => {
  await signIn(page, "maya@unidisk.local");
  await nav(page, "Favorites");
  await expect(page.getByText("No favorites yet")).toBeVisible();
  await nav(page, "Shared");
  await star(page, "quarterly-report.pdf").click(); // shared with Maya to view
  await expect(star(page, "quarterly-report.pdf")).toHaveAttribute("aria-pressed", "true");
  await page.getByRole("table").getByRole("button", { name: /^quarterly-report.pdf/ }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await nav(page, "Recent");
  await expectNames(page, ["quarterly-report.pdf"]);
  await page.getByRole("button", { name: "Sign out" }).click();

  // The owner stops sharing it.
  await signIn(page);
  await menu(page, "quarterly-report.pdf", "Share");
  await page.getByRole("dialog").getByRole("button", { name: /Stop sharing with maya/i }).click();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await page.getByRole("button", { name: "Sign out" }).click();
  await signIn(page, "maya@unidisk.local");
  await nav(page, "Recent");
  await expect(page.getByText("Nothing here yet")).toBeVisible();
  await nav(page, "Favorites");
  await expect(page.getByText("No favorites yet")).toBeVisible();
});

test("a change shows in the list opened right after it", async ({ page }) => {
  await signIn(page);
  await expect(star(page, "Photos")).toBeAttached();
  // Both in one go, before anything is saved.
  await page.evaluate(() => {
    document.querySelector<HTMLElement>('[aria-label="Favorite Photos"]')!.click();
    document.querySelector<HTMLElement>('[aria-label="Favorite quarterly-report.pdf"]')!.click();
    document.querySelector<HTMLElement>('a[href$="/favorites"]')!.click();
  });
  await expectNames(page, ["Photos", "unidisk"]);
  await expect(star(page, "Photos")).toHaveAttribute("aria-pressed", "true");
});

test("a typed address opens its own list", async ({ page }) => {
  await signIn(page);
  await page.goto("./#/shared");
  await expect(page.getByRole("button", { name: "Shared by me" })).toBeVisible();
  await page.goto("./#/recent");
  await expectNames(page, ["meeting-notes.md", "quarterly-report.pdf", "checksums.txt", "profile.png"]);
  await page.goto("./#/favorites");
  await expectNames(page, ["unidisk", "quarterly-report.pdf"]);
});

test("on a phone, the menu has the star and nothing overflows", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 800 });
  await signIn(page);
  await expect(star(page, "README.md")).toBeHidden();
  await menu(page, "README.md", "Add to favorites");
  await expect(star(page, "README.md")).toBeVisible();
  await page.getByRole("button", { name: /menu/i }).click();
  await nav(page, "Favorites");
  await expectNames(page, ["unidisk", "quarterly-report.pdf", "README.md"]);
  // Tiles only mark favorites: a button would cover the file's icon.
  await page.locator("button:has(svg.lucide-layout-grid)").click();
  await expect(page.getByTitle("Favorite", { exact: true })).toHaveCount(3);
  await expect(star(page, "README.md")).toBeHidden();
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
});
