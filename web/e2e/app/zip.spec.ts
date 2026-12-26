import { expect, test } from "@playwright/test";
import { json, node, openApp } from "./server";

// Folder downloads with the real client: the browser saves them by itself.

const folder = { ...node(4, "Trip", "inode/directory", 0), is_dir: true };

test("the browser saves the archive from an address of its own", async ({ page }) => {
  const seen = await openApp(page, [folder], {
    "POST /api/files/4/zip": (_, res) => json(res, 201, { url: "/api/zip/secret", files: 1, size_bytes: 3 }),
    "GET /api/zip/secret": (_, res) => {
      res.writeHead(200, { "Content-Type": "application/zip", "Content-Disposition": "attachment; filename*=UTF-8''Trip.zip" });
      res.end("zip");
    },
  });
  await page.getByRole("button", { name: "Actions for Trip" }).click();
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("menuitem", { name: "Download as ZIP" }).click()]);
  expect(download.suggestedFilename()).toBe("Trip.zip");
  await expect(page.getByText("Downloading Trip.zip")).toBeVisible();
  expect(seen.map((r) => r.route)).toContain("POST /api/files/4/zip");
});

test("a folder that's too large says why, and nothing is saved", async ({ page }) => {
  await openApp(page, [folder], {
    "POST /api/files/4/zip": (_, res) => json(res, 413, { error: "this folder holds more than 20 GB; download its folders one by one" }),
  });
  let saved = 0;
  page.on("download", () => { saved++; });
  await page.getByRole("button", { name: "Actions for Trip" }).click();
  await page.getByRole("menuitem", { name: "Download as ZIP" }).click();
  await expect(page.getByText("this folder holds more than 20 GB")).toBeVisible();
  expect(saved).toBe(0);
});
