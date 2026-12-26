import { expect, test, type Page } from "@playwright/test";

// Uploading over existing files, and older versions, against the demo build.

async function signIn(page: Page, email = "admin@unidisk.local") {
  await page.goto("./");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

const file = (name: string, text: string) => ({ name, mimeType: "text/plain", buffer: Buffer.from(text) });
const pick = (page: Page, ...files: ReturnType<typeof file>[]) => page.locator("input[type=file][multiple]").setInputFiles(files);
const open = (page: Page, folder: string) => page.getByRole("button", { name: folder, exact: true }).click();
const row = (page: Page, name: string) => page.getByRole("row").filter({ hasText: name });
const versions = (page: Page) => page.getByRole("list", { name: "Versions" }).getByRole("listitem");

async function history(page: Page, name: string) {
  await page.getByRole("button", { name: `Actions for ${name}` }).click();
  await page.getByRole("menuitem", { name: "Version history" }).click();
  await expect(page.getByText("Current version", { exact: true })).toBeVisible();
}

/** What a click downloads. */
async function saved(page: Page, click: () => Promise<void>) {
  const [download] = await Promise.all([page.waitForEvent("download"), click()]);
  const chunks: Buffer[] = [];
  for await (const c of await download.createReadStream()) chunks.push(c as Buffer);
  return Buffer.concat(chunks).toString();
}

test("replacing a file keeps the old one as a version, which can be restored", async ({ page }) => {
  await signIn(page);
  await open(page, "Documents");
  await pick(page, file("onboarding.txt", "second"));
  await expect(page.getByRole("dialog")).toContainText("“onboarding.txt” already exists here");
  await page.getByRole("button", { name: /^Replace/ }).click();
  await expect(page.getByText("Uploaded a new version of onboarding.txt")).toBeVisible();
  await expect(row(page, "onboarding.txt")).toHaveCount(1);
  await expect(row(page, "onboarding.txt")).toContainText("6 B");

  await history(page, "onboarding.txt");
  await expect(versions(page)).toHaveCount(2);
  await expect(versions(page).nth(1)).toContainText("by you");
  expect(await saved(page, () => page.getByRole("button", { name: /^Download the version/ }).click())).toContain("Welcome!");

  await page.getByRole("button", { name: /^Restore the version/ }).click();
  await expect(page.getByText(/“onboarding.txt” is back to the version of/)).toBeVisible();
  await expect(versions(page)).toHaveCount(2); // the one it replaced is kept
  await expect(versions(page).nth(0)).toContainText("2.0 KB");
  await expect(versions(page).nth(1)).toContainText("6 B");
  expect(await saved(page, () => page.getByRole("button", { name: /^Download the version/ }).click())).toBe("second");
  await page.keyboard.press("Escape");
  await expect(row(page, "onboarding.txt")).toContainText("2.0 KB");
});

test("both can be kept", async ({ page }) => {
  await signIn(page);
  await open(page, "Documents");
  for (const name of ["onboarding (2).txt", "onboarding (3).txt"]) {
    await pick(page, file("onboarding.txt", "mine"));
    await page.getByRole("button", { name: /^Keep both/ }).click();
    await expect(row(page, name)).toBeVisible();
  }
  await expect(row(page, "onboarding.txt")).toContainText("2.0 KB");
});

test("one choice goes for all files, and the others are uploaded either way", async ({ page }) => {
  await signIn(page);
  await open(page, "Documents");
  const files = [file("onboarding.txt", "a"), file("meeting-notes.md", "b"), file("new.txt", "c")];
  await pick(page, ...files);
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("2 of 3 files already exist here");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toHaveCount(0);

  await pick(page, ...files);
  await dialog.getByRole("button", { name: /^Skip these files/ }).click();
  await expect(page.getByText("Uploaded new.txt")).toBeVisible();
  await expect(row(page, "new.txt")).toHaveCount(1);
  await expect(row(page, "onboarding.txt")).toContainText("2.0 KB");

  await pick(page, ...files);
  await expect(dialog).toContainText("3 files already exist here");
  await expect(dialog.getByRole("button", { name: /^Skip/ })).toHaveCount(0); // nothing would be left
  await dialog.getByRole("button", { name: /^Replace/ }).click();
  await expect(page.getByText("Uploaded 3 files")).toBeVisible();
  await expect(row(page, "onboarding.txt")).toContainText("1 B");
});

test("a folder's name can't be replaced by a file", async ({ page }) => {
  await signIn(page);
  await open(page, "Documents");
  await pick(page, file("Contracts", "x"));
  await expect(page.getByRole("dialog")).toContainText("already exists here");
  await expect(page.getByRole("button", { name: /^Replace/ })).toHaveCount(0);
  await page.getByRole("button", { name: /^Keep both/ }).click();
  await expect(row(page, "Contracts (2)")).toBeVisible();
});

test("at the top level, replacing doesn't ask who can see it, and a new file does", async ({ page }) => {
  await signIn(page);
  await pick(page, file("README.md", "new"));
  await page.getByRole("button", { name: /^Replace/ }).click();
  await expect(page.getByText("Uploaded a new version of README.md")).toBeVisible();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  await pick(page, file("README.md", "newer"), file("other.txt", "x"));
  await page.getByRole("button", { name: /^Replace/ }).click();
  const dialog = page.getByRole("dialog");
  // Only about the new one: the other stays shared as it is.
  await expect(dialog).toContainText("Upload 1 file");
  await expect(dialog).not.toContainText("README.md");
  await dialog.getByRole("button", { name: "Upload" }).click();
  await expect(page.getByText("Uploaded other.txt")).toBeVisible();
  await expect(row(page, "README.md")).toHaveCount(1);
  await expect(row(page, "README.md")).toContainText("5 B");
});

test("a new version can be uploaded from the history, whatever its name", async ({ page }) => {
  await signIn(page);
  await history(page, "quarterly-report.pdf");
  await expect(versions(page)).toHaveCount(3);
  await page.getByLabel("New version").setInputFiles([file("final-final.pdf", "report")]);
  await expect(page.getByText("Uploaded a new version of quarterly-report.pdf")).toBeVisible();
  await expect(versions(page)).toHaveCount(4);
  await expect(versions(page).nth(0)).toContainText("6 B");
  await page.keyboard.press("Escape");
  await expect(row(page, "final-final.pdf")).toHaveCount(0);
});

test("a version can be deleted for good", async ({ page }) => {
  await signIn(page);
  await history(page, "quarterly-report.pdf");
  await page.getByRole("button", { name: /^Delete the version/ }).first().click();
  await page.getByRole("button", { name: "Delete version" }).click();
  await expect(page.getByText("Version deleted")).toBeVisible();
  await expect(versions(page)).toHaveCount(2);
});

test("editors can restore versions but not delete them, nor see who made them", async ({ page }) => {
  await signIn(page, "devbot@unidisk.local");
  await page.getByRole("link", { name: "Shared", exact: true }).click();
  await open(page, "Projects");
  await history(page, "roadmap.md");
  await expect(versions(page)).toHaveCount(2);
  await expect(versions(page).nth(0)).not.toContainText("by ");
  await expect(versions(page).nth(1)).toContainText("by you");
  await expect(page.getByRole("button", { name: /^Restore the version/ })).toBeVisible();
  await expect(page.getByRole("button", { name: /^Delete the version/ })).toHaveCount(0);
});

test("those who can only view a file aren't offered its versions", async ({ page }) => {
  await signIn(page, "maya@unidisk.local");
  await page.getByRole("link", { name: "Shared", exact: true }).click();
  await page.getByRole("button", { name: "Actions for quarterly-report.pdf" }).click();
  await expect(page.getByRole("menuitem", { name: "Download" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Version history" })).toHaveCount(0);
});

test("keeping fewer versions asks first, and deletes the rest", async ({ page }) => {
  await signIn(page);
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await expect(page.getByText("3 older versions of files take up 4.1 MB more.")).toBeVisible();
  const keep = page.getByLabel("Older versions kept of each file");
  const choose = async (name: string) => {
    await keep.click();
    await page.getByRole("option", { name }).click();
  };
  await choose("The last 20 versions"); // more: nothing to ask
  await expect(page.getByText("The last 20 versions of each file are kept")).toBeVisible();
  await choose("The last version");
  await page.getByRole("button", { name: "Cancel" }).click();
  await expect(keep).toContainText("The last 20 versions");
  await choose("The last version");
  await page.getByRole("button", { name: "Keep fewer" }).click();
  await expect(keep).toContainText("The last version");

  await page.getByRole("link", { name: "Files", exact: true }).click();
  await history(page, "quarterly-report.pdf");
  await expect(versions(page)).toHaveCount(2);
  await expect(page.getByRole("dialog")).toContainText("the last version");
});

test("a file deleted for good takes its versions along", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "Actions for quarterly-report.pdf" }).click();
  await page.getByRole("menuitem", { name: "Delete" }).click();
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await expect(page.getByText("3 older versions of files")).toBeVisible(); // still there to restore
  await page.getByRole("link", { name: "Recycle bin", exact: true }).click();
  await page.getByRole("button", { name: "Delete quarterly-report.pdf for good" }).click();
  await page.getByRole("dialog").getByRole("button", { name: /^Delete/ }).click();
  await expect(row(page, "quarterly-report.pdf")).toHaveCount(0);
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await expect(page.getByText("1 older version of files takes up")).toBeVisible();
});

test("files picked just before leaving the page aren't silently dropped", async ({ page }) => {
  await signIn(page);
  const pickAndLeave = () => page.evaluate(() => {
    const data = new DataTransfer();
    data.items.add(new File(["x"], "onboarding.txt"));
    data.items.add(new File(["x"], "fresh.txt"));
    const input = document.querySelector<HTMLInputElement>("input[type=file]")!;
    input.files = data.files;
    input.dispatchEvent(new Event("change", { bubbles: true }));
    location.hash = "#/pool";
  });
  await pickAndLeave();
  await expect(page.getByText("Nothing was uploaded")).toBeVisible();

  await page.getByRole("link", { name: "Files", exact: true }).click();
  await open(page, "Documents");
  await expect(row(page, "onboarding.txt")).toBeVisible();
  await pickAndLeave();
  await expect(page.getByText("Uploaded fresh.txt")).toBeVisible();
  await expect(page.getByText("Couldn’t upload onboarding.txt")).toBeVisible();
});

test("files dropped while others are being checked aren't silently dropped", async ({ page }) => {
  await signIn(page);
  await open(page, "Documents");
  await expect(row(page, "onboarding.txt")).toBeVisible();
  await page.evaluate(() => {
    for (const name of ["first.txt", "second.txt"]) {
      const dataTransfer = new DataTransfer();
      dataTransfer.items.add(new File(["x"], name));
      document.querySelector("table")!.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer }));
    }
  });
  await expect(page.getByText("These files weren’t added")).toBeVisible();
  await expect(page.getByText("Uploaded first.txt")).toBeVisible();
});

test("both dialogs fit on a phone", async ({ page }) => {
  await signIn(page);
  await page.setViewportSize({ width: 360, height: 640 });
  const fits = async () => {
    const box = (await page.getByRole("dialog").boundingBox())!;
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(360);
    expect(box.y).toBeGreaterThanOrEqual(0);
    expect(box.y + box.height).toBeLessThanOrEqual(640);
    expect(await page.getByRole("dialog").evaluate((d) => d.scrollWidth - d.clientWidth)).toBeLessThanOrEqual(0);
  };
  await history(page, "quarterly-report.pdf");
  await fits();
  await page.keyboard.press("Escape");
  await pick(page, file("quarterly-report.pdf", "x"), file("a-very-long-file-name-that-does-not-fit-on-one-line-of-a-phone.txt", "x"));
  await expect(page.getByRole("button", { name: /^Skip this file/ })).toBeVisible();
  await fits();
});
