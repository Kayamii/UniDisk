import { expect, test, type Page } from "@playwright/test";

// Search with filters (UD-021) against the demo build.

async function signIn(page: Page, email?: string) {
  await page.goto("./");
  await page.evaluate(() => localStorage.clear());
  await page.goto("./");
  if (email) {
    await page.getByLabel("Email").fill(email);
    await page.getByLabel("Password").fill("demo");
  }
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

const box = (page: Page) => page.getByRole("textbox", { name: "Search files and folders" });
const filters = (page: Page) => page.getByRole("group", { name: "Search filters" });
const rows = (page: Page) => page.getByRole("row").filter({ has: page.getByRole("button", { name: /^Actions for/ }) });

async function choose(page: Page, filter: string, option: string) {
  await filters(page).getByRole("combobox", { name: filter }).click();
  await page.getByRole("option", { name: option, exact: true }).click();
}

test("finds files and folders, says where they are, and goes there", async ({ page }) => {
  await signIn(page);
  await box(page).fill("return");
  await expect(page.getByRole("status").filter({ hasText: "1 result for “return”" })).toBeVisible();
  await page.getByRole("button", { name: "in Google Drive · personal / Taxes / 2025" }).click();

  // The folder, with the way back up, and the search is over.
  await expect(box(page)).toHaveValue("");
  await expect(filters(page)).toHaveCount(0);
  await expect(page.getByText(/read-only in UniDisk/)).toBeVisible();
  await expect(page.getByRole("button", { name: "return.pdf", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Taxes", exact: true }).click();
  await expect(page.getByRole("button", { name: "receipts.zip", exact: true })).toBeVisible();

  // A folder that was found opens in its place.
  await box(page).fill("camera up");
  await page.getByRole("button", { name: /^Camera Uploads/ }).click();
  await expect(page.getByRole("button", { name: "IMG_2041.jpg", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Google Drive · personal", exact: true })).toBeVisible();
});

test("filters narrow a search, and work without a name", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "Search filters" }).click();
  await choose(page, "Type", "Archives");
  await expect(page.getByRole("button", { name: /^receipts\.zip/ })).toBeVisible();
  await expect(page.getByRole("button", { name: /^return\.pdf/ })).toHaveCount(0);

  await choose(page, "Type", "Any type");
  await choose(page, "Where", "Google Drive · personal");
  await choose(page, "Size", "Over 1 MB");
  await choose(page, "Order", "Largest first");
  await expect(rows(page).first()).toContainText("receipts.zip");
  await box(page).fill("img");
  await expect(rows(page)).toHaveCount(2);
  await expect(rows(page).first()).toContainText("IMG_2041.jpg"); // 3.1 MB, the other 2.8

  await box(page).fill("no such thing");
  await expect(page.getByText("No matching files")).toBeVisible();
  await box(page).fill("");
  await filters(page).getByRole("button", { name: "Clear filters" }).click();
  await expect(page.getByRole("button", { name: "Everyone’s files" })).toBeVisible();
});

test("a filter never applies unseen", async ({ page }) => {
  await signIn(page);
  await box(page).fill("img"); // the filters show up by themselves
  await choose(page, "Type", "Images");
  await page.getByRole("button", { name: "Clear search" }).click();
  await expect(filters(page).getByRole("combobox", { name: "Type" })).toContainText("Images");
  await expect(page.getByText(/^\d+ results$/)).toBeVisible();
  await page.getByRole("button", { name: "Search filters" }).click(); // closing it drops them
  await expect(filters(page)).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Everyone’s files" })).toBeVisible();
});

test("going to a result's place shows the list it's in", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "My files" }).click();
  await page.getByRole("link", { name: "Shared" }).click();
  await expect(page.getByRole("button", { name: "Shared with me" })).toBeVisible(); // else it types into the page before
  await box(page).fill("personal");
  await page.getByRole("button", { name: "in Home", exact: true }).first().click();
  await expect(page).toHaveURL(/#\/$/);
  await expect(page.getByRole("button", { name: /^Google Drive · personal/ })).toBeVisible(); // nobody's: not in My files
});

test("someone else's private folders stay out of it", async ({ page }) => {
  await signIn(page, "maya@unidisk.local");
  await box(page).fill("trip-plan");
  await expect(rows(page)).toHaveCount(1);
  // She doesn't manage accounts: places are providers, not account names.
  await filters(page).getByRole("combobox", { name: "Where" }).click();
  await expect(page.getByRole("option", { name: "Google Drive", exact: true })).toBeVisible();
  await expect(page.getByRole("option", { name: "Google Drive · archive" })).toHaveCount(0);

  // Only a folder inside a private one is shared with her: she finds what's in
  // it, under that folder's name, and not what's next to it or above.
  await page.evaluate(() => {
    const at = new Date().toISOString();
    const item = (id: number, parent_id: number | null, name: string, is_dir: boolean) => ({
      id, parent_id, name, is_dir, size_bytes: 1, mime_type: is_dir ? "inode/directory" : "text/plain", created_at: at, updated_at: at, owner_id: 1,
    });
    // Whatever is missing here, the demo fills in.
    localStorage.setItem("unidisk_demo_state_v3", JSON.stringify({
      session: "maya@unidisk.local",
      files: [item(9001, null, "Secret parent", true), item(9002, 9001, "Open folder", true),
        item(9003, 9002, "zebra open.txt", false), item(9004, 9001, "zebra hidden.txt", false)],
      shares: [{ file_id: 9002, kind: "user", id: 2, permission: "view", by: "admin@unidisk.local", at }],
    }));
  });
  await page.reload();
  await box(page).fill("zebra");
  await expect(rows(page)).toHaveCount(1);
  await expect(page.getByText("Secret parent")).toHaveCount(0);
  await page.getByRole("button", { name: "in Open folder", exact: true }).click();
  await expect(page).toHaveURL(/#\/shared$/);
  await expect(page.getByRole("button", { name: "Shared with me" }).last()).toBeVisible();
  await expect(page.getByRole("button", { name: "zebra open.txt", exact: true })).toBeVisible();
});
