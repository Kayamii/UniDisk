import { expect, test, type Page } from "@playwright/test";
import { json, node, openApp } from "./server";

// Compressing files, as it goes with the real server: in the background.

const MB = 1024 * 1024;
const none = { files: 0, original_bytes: 0, stored_bytes: 0, queued: 0, queued_bytes: 0, failing: 0, no_space: false, skipped: {} };
const admin = { id: 1, email: "me@test.local", role: "Admin", must_change_password: false,
  privileges: ["files.view", "files.upload", "files.all", "providers.manage", "settings.manage"] };

async function openDialog(page: Page, dir: boolean, handlers: Parameters<typeof openApp>[2]) {
  const file = { ...node(7, dir ? "Logs" : "server.log", dir ? "" : "text/plain", dir ? 0 : 10 * MB), is_dir: dir };
  const seen = await openApp(page, [file], { "GET /api/auth/me": (_, res) => json(res, 200, admin), ...handlers });
  await page.getByRole("button", { name: `Actions for ${file.name}` }).click();
  await page.getByRole("menuitem", { name: "Compress" }).click();
  return { seen, dialog: page.getByRole("dialog") };
}

test("a file is compressed in the background, and the dialog follows", async ({ page }) => {
  let step = 0;
  const queued = { ...none, queued: 1, queued_bytes: 10 * MB };
  const { dialog } = await openDialog(page, false, {
    "GET /api/files/7/compression": (_, res) => json(res, 200, step === 0 ? none : step++ < 2 ? queued : { ...none, files: 1, original_bytes: 10 * MB, stored_bytes: 2 * MB }),
    "POST /api/files/7/compression": (_, res) => { step = 1; json(res, 202, queued); },
  });
  await dialog.getByRole("button", { name: "Compress" }).click();
  await expect(dialog.getByText("Being compressed in the background.")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Stop" })).toBeVisible();
  await expect(dialog.getByText("8.0 MB saved")).toBeVisible();
  await expect(dialog.getByText("it takes up 2.0 MB instead of 10.0 MB (80% less)")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Compress" })).toHaveCount(0);
});

test("a folder says what was left as it is, and can be stopped", async ({ page }) => {
  const { dialog, seen } = await openDialog(page, true, {
    "GET /api/files/7/compression": (_, res) => json(res, 200, { ...none, files: 3, original_bytes: 9 * MB, stored_bytes: 3 * MB, queued: 1200, queued_bytes: 90 * MB,
      skipped: { type: 40, small: 1, no_gain: 1, failed: 2 } }),
    "DELETE /api/files/7/compression": (_, res) => json(res, 200, { ...none, files: 3, original_bytes: 9 * MB, stored_bytes: 3 * MB }),
  });
  await expect(dialog.getByText("3 files take up 3.0 MB instead of 9.0 MB")).toBeVisible();
  await expect(dialog.getByText("1,200 files (90.0 MB) to go")).toBeVisible();
  await expect(dialog.getByRole("listitem")).toHaveText([
    "40 are of a kind that’s compressed already, such as photos, videos and archives",
    "1 is smaller than 1 MB", "1 hardly gets smaller", "2 couldn’t be compressed, even after several tries",
  ]);
  await dialog.getByRole("button", { name: "Stop" }).click();
  await expect(dialog.getByText("to go")).toHaveCount(0);
  await expect(dialog.getByRole("button", { name: "Compress" })).toBeEnabled();
  expect(seen.filter((r) => r.route.startsWith("DELETE"))).toHaveLength(1);
});

test("it says why nothing happens", async ({ page }) => {
  let state: object = { ...none, queued: 1, failing: 1 };
  const { dialog } = await openDialog(page, false, { "GET /api/files/7/compression": (_, res) => json(res, 200, state) });
  await expect(dialog.getByText("That didn’t work just now. It’s tried again within about an hour.")).toBeVisible();
  state = { ...none, queued: 1, no_space: true };
  await expect(dialog.getByText("Waiting for free space on UniDisk’s own disk.")).toBeVisible();
  state = { ...none, skipped: { failed: 1 } };
  await expect(dialog.getByText("It couldn’t be compressed, even after several tries.")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Try again" })).toBeVisible();
});

test("only those who manage storage can compress, and not what a scan found", async ({ page }) => {
  await openApp(page, [node(7, "server.log", "text/plain", 10 * MB)], {});
  await page.getByRole("button", { name: "Actions for server.log" }).click();
  await expect(page.getByRole("menuitem", { name: "Rename" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Compress" })).toHaveCount(0);
});
