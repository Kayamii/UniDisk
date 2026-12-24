import { expect, test, type Page } from "@playwright/test";

// UD-001 UI flows against the demo build. The demo seeds one indexed account
// ("Google Drive · personal") and one whose last scan failed ("Backblaze B2 ·
// cold"); see web/src/lib/demo/seed.ts.

const INDEXED = "Google Drive · personal";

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

/** Signs in as someone else, keeping the demo's state. */
async function switchUser(page: Page, email: string) {
  await page.getByRole("button", { name: "Sign out" }).click();
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

function row(page: Page, name: string) {
  return page.getByRole("row").filter({ has: page.getByRole("button", { name, exact: false }) });
}

test.describe("indexed content in the file manager", () => {
  test.beforeEach(async ({ page }) => signIn(page));

  test("shows the indexed account and navigates its folders read-only", async ({ page }) => {
    const accountRow = row(page, INDEXED);
    await expect(accountRow).toContainText("Google Drive · indexed");

    await accountRow.getByRole("button", { name: new RegExp(`^${INDEXED}`) }).click();
    await expect(page.getByText(/Indexed from Google Drive \(Google Drive · personal\) · read-only in UniDisk/)).toBeVisible();
    await expect(page.getByRole("button", { name: "Camera Uploads", exact: true })).toBeVisible(); // the list is in
    await expect(page.getByRole("button", { name: "Upload", exact: true })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "New folder" })).toHaveCount(0);

    await page.getByRole("button", { name: "Taxes", exact: true }).click();
    await page.getByRole("button", { name: "2025", exact: true }).click();
    const ret = row(page, "return.pdf");
    await expect(ret).toContainText("412 KB");

    // Breadcrumbs lead back up the tree.
    await page.getByRole("button", { name: "Taxes", exact: true }).click();
    await expect(page.getByRole("button", { name: "receipts.zip", exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Home" }).click();
    await expect(page.getByRole("button", { name: "Everyone’s files" })).toBeVisible();
    await expect(page.getByRole("button", { name: "New folder" })).toBeVisible();
  });

  test("offers only the operations an indexed item supports", async ({ page }) => {
    await page.getByRole("button", { name: new RegExp(`^${INDEXED}`) }).click();

    // A regular file: view, download and share — no rename or delete.
    await row(page, "trip-plan.md").getByRole("button").last().click();
    await expect(page.getByRole("menuitem", { name: "Download" })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: "Share" })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: "Rename" })).toHaveCount(0);
    await expect(page.getByRole("menuitem", { name: "Delete" })).toHaveCount(0);
    await page.getByRole("menuitem", { name: "View" }).click();
    await expect(page.getByText("Lisbon, May")).toBeVisible();
    await page.keyboard.press("Escape");

    // A Google Doc has no bytes to fetch: flagged, and it can only be shared.
    const doc = row(page, "Meeting notes");
    await expect(doc).toContainText("no downloadable content");
    await doc.getByRole("button").last().click();
    await expect(page.getByRole("menuitem")).toHaveText(["Share", "Add to favorites"]);
  });

  test("shows an empty indexed folder", async ({ page }) => {
    await page.getByRole("button", { name: new RegExp(`^${INDEXED}`) }).click();
    await page.getByRole("button", { name: "Old projects", exact: true }).click();
    await expect(page.getByText("This folder is empty in the provider too.")).toBeVisible();
  });

  test("search finds indexed files and says where they live", async ({ page }) => {
    await page.getByPlaceholder("Search files…").fill("IMG_2041");
    const hit = row(page, "IMG_2041.jpg");
    await expect(hit).toContainText("in Google Drive");
  });
});

test.describe("scans on the Providers page", () => {
  test.beforeEach(async ({ page }) => {
    await signIn(page);
    await page.getByRole("link", { name: "Providers" }).click();
  });

  test("starts a scan, shows progress, then the result", async ({ page }) => {
    const card = page.locator("div.rounded-xl, div[class*=card]").filter({ hasText: "OneDrive · work" }).first();
    await card.getByRole("button", { name: "Scan" }).click();
    await expect(card.getByRole("status")).toContainText(/Indexing…|Waiting to index…/);
    await expect(card.getByRole("status")).toContainText("Indexed 10 items", { timeout: 15_000 });
    await expect(card.getByRole("button", { name: "Rescan" })).toBeEnabled();

    await page.getByRole("link", { name: "Files" }).click();
    await expect(page.getByRole("button", { name: /^OneDrive · work/ })).toBeVisible();
  });

  test("stops a scan", async ({ page }) => {
    const card = page.locator("div[class*=card]").filter({ hasText: "OneDrive · work" }).first();
    await card.getByRole("button", { name: "Scan" }).click();
    await expect(card.getByRole("status")).toContainText(/Indexing… [1-9] items/);
    await card.getByRole("button", { name: "Stop" }).click();
    await expect(card.getByRole("status")).toContainText(/Indexing stopped after [1-9] items/);
    await expect(card.getByRole("button", { name: "Stop" })).toHaveCount(0);

    // What was indexed stays, and the next scan adds the rest.
    await page.getByRole("link", { name: "Files" }).click();
    await page.getByRole("button", { name: /^OneDrive · work/ }).click();
    await expect(page.getByRole("button", { name: "Camera Uploads", exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "trip-plan.md", exact: true })).toHaveCount(0);
    await page.getByRole("link", { name: "Providers" }).click();
    await card.getByRole("button", { name: "Rescan" }).click();
    await expect(card.getByRole("status")).toContainText(/Indexed 10 items · [1-9] new/, { timeout: 15_000 });
    await page.getByRole("link", { name: "Files" }).click();
    await page.getByRole("button", { name: /^OneDrive · work/ }).click();
    await expect(page.getByRole("button", { name: "trip-plan.md", exact: true })).toHaveCount(1);
    await expect(page.getByRole("button", { name: "Camera Uploads", exact: true })).toHaveCount(1);
  });

  test("sets how often an account is rescanned", async ({ page }) => {
    // Seeded: rescanned daily, with changes in the last scan.
    const seeded = page.locator("div[class*=card]").filter({ hasText: INDEXED }).first();
    await expect(seeded).toContainText(/2 new, 1 changed · 1 h ago · next in 23 h/);

    // Never scanned: setting an interval starts the first scan.
    const card = page.locator("div[class*=card]").filter({ hasText: "OneDrive · work" }).first();
    const interval = card.getByRole("combobox", { name: "Auto-rescan of OneDrive · work" });
    await expect(interval).toContainText("Off");
    await interval.click();
    await page.getByRole("option", { name: "Every 6 hours" }).click();
    await expect(interval).toContainText("Every 6 hours");
    await expect(card).toContainText(/Indexed 10 items · just now · next in 6 h/, { timeout: 15_000 });

    await page.reload();
    await expect(interval).toContainText("Every 6 hours");
    await interval.click();
    await page.getByRole("option", { name: "Off" }).click();
    await expect(card).not.toContainText("next in");
  });

  test("shows a failed scan", async ({ page }) => {
    const card = page.locator("div[class*=card]").filter({ hasText: "Backblaze B2 · cold" }).first();
    await expect(card.getByRole("status")).toContainText(
      "Indexing failed: the provider is rate-limiting requests; try again later");
    await expect(card.getByRole("button", { name: "Rescan" })).toBeEnabled();
  });

  test("offers no scan for an account that needs reconnection", async ({ page }) => {
    // The account loses its authorization. (The API's 409 for this case is
    // covered by the backend tests and the server end-to-end run.)
    // The demo store fills anything missing from a saved state with its
    // seed, so a minimal state with just this account is enough.
    await page.evaluate(() => {
      localStorage.setItem("unidisk_demo_state_v3", JSON.stringify({
        session: "admin@unidisk.local",
        accounts: [{
          id: 4, provider: "dropbox", display_name: "Dropbox · shared", status: "error",
          quota_bytes: 2 * 1024 ** 3, used_bytes: 0, priority: 0, created_at: new Date().toISOString(),
        }],
      }));
    });
    // The demo backend keeps state in memory; reload so it reads the change.
    await page.reload();
    const card = page.locator("div[class*=card]").filter({ hasText: "Dropbox · shared" }).first();
    await expect(card).toContainText("needs reconnection");
    await expect(card.getByRole("button", { name: /Scan|Rescan/ })).toHaveCount(0);
  });
});

test("a viewer sees indexed files but cannot manage scans", async ({ page }) => {
  await signIn(page, "maya@unidisk.local");
  await expect(page.getByRole("link", { name: "Providers" })).toHaveCount(0);
  // Someone who can't upload starts where their files are.
  await expect(page).toHaveURL(/#\/shared$/);
  await page.getByRole("button", { name: new RegExp(`^${INDEXED}`) }).click();
  await row(page, "trip-plan.md").getByRole("button").last().click();
  await expect(page.getByRole("menuitem", { name: "Download" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Delete" })).toHaveCount(0);

  // Once an admin stops sharing it, it's gone for them, by search too.
  await signIn(page);
  await page.getByRole("button", { name: `Actions for ${INDEXED}` }).click();
  await page.getByRole("menuitem", { name: "Share" }).click();
  await page.getByRole("combobox", { name: "What everyone can do" }).click();
  await expect(page.getByRole("option", { name: "Can edit" })).toHaveCount(0); // indexed: view only
  await page.getByRole("option", { name: "Can’t open" }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Done" }).click();
  await switchUser(page, "maya@unidisk.local");
  await expect(page.getByRole("button", { name: /^Photos/ })).toBeVisible();
  await expect(page.getByRole("button", { name: INDEXED })).toHaveCount(0);
  await page.getByPlaceholder("Search files…").fill("trip-plan");
  await expect(page.getByText("No matching files")).toBeVisible();

  await page.goto("./#/providers");
  await expect(page.getByRole("heading", { name: "Providers" })).toHaveCount(0);
});
