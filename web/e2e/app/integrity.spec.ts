import { expect, test, type Page } from "@playwright/test";
import { json, openApp } from "./server";

// Files that are missing at their provider, or were changed there. The demo
// never has any.

const problem = (name: string, more: object) => ({
  status: "missing", account_id: 1, name, size_bytes: 2048, file_id: 5, old_version: false, in_trash: false,
  folder: "", owner: "ana@test.local", checked_at: "2026-12-30T10:00:00Z", ...more,
});

async function openPool(page: Page, integrity: () => object) {
  const seen = await openApp(page, [], {
    "GET /api/auth/me": (_, res) => json(res, 200, { id: 1, email: "me@test.local", role: "Admin", must_change_password: false,
      privileges: ["files.view", "files.all", "providers.manage"] }),
    "GET /api/stats": (_, res) => json(res, 200, { total_bytes: 10, used_bytes: 1, available_bytes: 9, account_count: 1,
      accounts: [{ id: 1, provider: "s3", display_name: "Backup bucket", status: "active", quota_bytes: 10, used_bytes: 1 }] }),
    "GET /api/integrity": (_, res) => {
      try {
        json(res, 200, { objects: 1200, checked: 800, checking: false, unreachable: [], ...integrity() });
      } catch {
        json(res, 500, { error: "down" });
      }
    },
    "POST /api/integrity/check": (_, res) => { res.writeHead(202); res.end(); },
  });
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await expect(page.getByRole("heading", { name: "Storage Pool" })).toBeVisible();
  return seen;
}

test("an admin sees which files are missing, and checks again", async ({ page }) => {
  let step = 0;
  const problems = [
    problem("contract.pdf", { folder: "Clients" }),
    problem("notes.txt", { status: "changed", old_version: true }),
    problem("scan.pdf", { file_id: null, owner: "" }),
  ];
  const seen = await openPool(page, () => {
    if (step === 0) return { affected: 3, problems };
    return step++ < 2 ? { affected: 3, problems, checking: true } : { affected: 0, problems: [] };
  });
  await expect(page.getByText("3 files are not as UniDisk stored them")).toBeVisible();
  await page.getByRole("button", { name: "Show" }).click();
  const rows = page.getByRole("list", { name: "Files with a problem" }).getByRole("listitem");
  await expect(rows).toHaveCount(3);
  await expect(rows.nth(0)).toContainText("contract.pdf");
  await expect(rows.nth(0)).toContainText("In Clients · ana@test.local · Backup bucket");
  await expect(rows.nth(0)).toContainText("Missing");
  await expect(rows.nth(1)).toContainText("(older version)");
  await expect(rows.nth(1)).toContainText("Changed");
  await expect(rows.nth(2)).toContainText("Waits for review");
  await expect(page.getByText("800 of 1,200 were checked so far")).toBeVisible();

  step = 1;
  await page.getByRole("button", { name: "Check again" }).click();
  await expect(page.getByRole("button", { name: "Checking…" })).toBeDisabled();
  await expect(page.getByText("Everything is back in place.")).toBeVisible();
  expect(seen.filter((r) => r.route === "POST /api/integrity/check")).toHaveLength(1);
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText("as UniDisk stored")).toHaveCount(0);
  await expect(page.getByText("Everything is back in place.")).toBeVisible();
});

test("nothing is said while all files are fine", async ({ page }) => {
  await openPool(page, () => ({ affected: 0, problems: [] }));
  await expect(page.getByText("Backup bucket").first()).toBeVisible();
  await expect(page.getByText("as UniDisk stored")).toHaveCount(0);
});

test("without access to all files there are no names", async ({ page }) => {
  await openPool(page, () => ({ affected: 1, problems: [] }));
  await expect(page.getByText("1 file is not as UniDisk stored it")).toBeVisible();
  await expect(page.getByText("Someone who can see all files can look up which.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Check again" })).toBeVisible();
});

test("a check says what's still wrong and which account it couldn't reach", async ({ page }) => {
  let unreachable = [1];
  await openPool(page, () => ({ affected: 1, problems: [problem("contract.pdf", {})], unreachable }));
  await page.getByRole("button", { name: "Show" }).click();
  await page.getByRole("button", { name: "Check again" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Couldn’t reach: Backup bucket." })).toBeVisible();
  unreachable = [];
  await page.getByRole("button", { name: "Check again" }).click();
  await expect(page.getByText("Checked. 1 file still has a problem.")).toBeVisible();
});

test("it says when the results can't be loaded", async ({ page }) => {
  await openPool(page, () => { throw new Error("down"); });
  await expect(page.getByText("Couldn’t load whether files are missing at a provider.")).toBeVisible();
});
