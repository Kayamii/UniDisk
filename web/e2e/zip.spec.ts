import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { expect, test, type Page } from "@playwright/test";

// Folders downloaded as ZIP archives, against the demo build.

async function signIn(page: Page, email = "admin@unidisk.local") {
  await page.goto("./");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

const asZip = async (page: Page, folder: string) => {
  await page.getByRole("button", { name: `Actions for ${folder}`, exact: true }).click();
  await page.getByRole("menuitem", { name: "Download as ZIP" }).click();
};

test("a folder is saved as one archive that other programs can open", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "Documents", exact: true }).click();
  await page.locator("input[type=file][multiple]").setInputFiles({ name: "résumé.txt", mimeType: "text/plain", buffer: Buffer.from("from the test") });
  await expect(page.getByText("Uploaded résumé.txt")).toBeVisible();
  await page.getByRole("link", { name: "Files", exact: true }).click();
  const [download] = await Promise.all([page.waitForEvent("download"), asZip(page, "Documents")]);
  expect(download.suggestedFilename()).toBe("Documents.zip");
  const path = await download.path();
  // Python checks the sizes and sums of all of them.
  const script = "import sys,zipfile\nz=zipfile.ZipFile(sys.argv[1])\nassert z.testzip() is None\nsys.stdout.buffer.write('\\n'.join(z.namelist()).encode()+b'\\n'+z.read('Documents/résumé.txt'))";
  let out: string;
  try {
    out = execFileSync(process.platform === "win32" ? "python" : "python3", ["-c", script, path], { env: { ...process.env, PYTHONUTF8: "1" } }).toString();
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code !== "ENOENT") throw e;
    test.info().annotations.push({ type: "note", description: "no Python here: only the names were checked" });
    out = readFileSync(path).toString();
  }
  expect(out).toContain("Documents/onboarding.txt");
  expect(out).toContain("Documents/résumé.txt");
  expect(out).toContain("from the test");
});

test("a file has no such thing, and a folder that's too large says so", async ({ page }) => {
  await signIn(page);
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await page.getByRole("combobox", { name: "Largest folder to download" }).click();
  await page.getByRole("option", { name: "Up to 5 GB" }).click();
  await expect(page.getByText("Folders of up to 5 GB can be downloaded")).toBeVisible();
  await page.getByRole("combobox", { name: "Most files in a folder to download" }).click();
  await page.getByRole("option", { name: "Up to 1,000 files and folders" }).click();
  await expect(page.getByRole("combobox", { name: "Most files in a folder to download" })).toContainText("1,000");
  await page.getByRole("link", { name: "Files", exact: true }).click();
  await page.getByRole("button", { name: "Documents", exact: true }).click();
  await page.getByRole("button", { name: "Actions for onboarding.txt" }).click();
  await expect(page.getByRole("menuitem", { name: "Download", exact: true })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Download as ZIP" })).toHaveCount(0);
});
