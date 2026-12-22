import { expect, test, type Page } from "@playwright/test";

// Sharing, as people use it (UD-013), against the demo build. The demo seeds
// an admin, maya (Viewer) and devbot (Uploader); see web/src/lib/demo/seed.ts.

const MAYA = "maya@unidisk.local";
const DEVBOT = "devbot@unidisk.local";

async function signIn(page: Page, email = "admin@unidisk.local") {
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

async function switchUser(page: Page, email: string) {
  await page.getByRole("button", { name: "Sign out" }).click();
  await signIn(page, email);
}

const file = (name: string) => ({ name, mimeType: "text/plain", buffer: Buffer.from("hello") });
const item = (page: Page, name: string) => page.getByRole("button", { name, exact: true });
const menu = (page: Page, name: string) => page.getByRole("button", { name: `Actions for ${name}` });

async function openShare(page: Page, name: string) {
  await menu(page, name).click();
  await page.getByRole("menuitem", { name: "Share" }).click();
  await expect(page.getByRole("heading", { name: "Who can open it" })).toBeVisible();
}

test.beforeEach(async ({ page }) => page.goto("./"));

test("an upload is private unless the uploader says otherwise", async ({ page }) => {
  await signIn(page, DEVBOT);
  await page.locator("input[type=file]").setInputFiles([file("secret.txt")]);
  await expect(page.getByRole("radio", { name: /Only me/ })).toBeChecked();
  await page.keyboard.press("Enter"); // the default is enough
  await expect(page.getByText("Uploaded secret.txt")).toBeVisible();

  await page.locator("input[type=file]").setInputFiles([file("hello-all.txt")]);
  await page.getByRole("radio", { name: /Everyone/ }).check();
  await page.getByRole("dialog").getByRole("button", { name: "Upload" }).click();
  await expect(page.getByText("Uploaded hello-all.txt")).toBeVisible();

  await switchUser(page, MAYA);
  await expect(item(page, "hello-all.txt")).toBeVisible();
  await expect(item(page, "secret.txt")).toHaveCount(0);

  // Admins see it all, and whose it is.
  await switchUser(page, "admin@unidisk.local");
  await page.getByRole("link", { name: "Files" }).click();
  await expect(page.getByRole("row").filter({ has: item(page, "secret.txt") })).toContainText(DEVBOT);
  await page.getByRole("button", { name: "My files" }).click();
  await expect(item(page, "README.md")).toBeVisible();
  await expect(item(page, "secret.txt")).toHaveCount(0);
});

test("uploading for specific people, with the suggestions still open", async ({ page }) => {
  await signIn(page);
  await page.locator("input[type=file]").setInputFiles([file("for-maya.txt")]);
  const dialog = page.getByRole("dialog");
  await page.getByRole("radio", { name: /Specific people/ }).check();
  await expect(dialog.getByRole("button", { name: "Upload" })).toBeDisabled(); // nobody chosen yet
  const search = page.getByRole("combobox", { name: "Add people or roles" });
  await search.fill("maya");
  await expect(page.getByRole("option", { name: MAYA })).toBeVisible();
  await search.press("Enter");
  await expect(page.getByRole("button", { name: `Remove ${MAYA}` })).toBeVisible();
  // Closing the list resizes the dialog; the press must still land.
  await search.fill("up");
  await expect(page.getByRole("option", { name: "Uploader" })).toBeVisible();
  const box = (await dialog.getByRole("button", { name: "Upload" }).boundingBox())!;
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.waitForTimeout(120);
  await page.mouse.up();
  await expect(page.getByText("Uploaded for-maya.txt")).toBeVisible();

  await switchUser(page, MAYA);
  await expect(item(page, "for-maya.txt")).toBeVisible();
});

test("sharing a folder: add someone, let them edit, stop", async ({ page }) => {
  await signIn(page);
  await openShare(page, "Documents");
  await page.getByRole("combobox", { name: "Share with people or roles" }).fill("devbot");
  await page.getByRole("option", { name: DEVBOT }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
  await page.getByRole("combobox", { name: `What ${DEVBOT} can do` }).click();
  await page.getByRole("option", { name: "Can edit" }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Done" }).click();
  await expect(page.getByRole("row").filter({ has: menu(page, "Documents") })).toContainText("Shared");

  await switchUser(page, DEVBOT);
  await page.getByRole("link", { name: "Shared" }).click();
  await expect(page.getByRole("row").filter({ hasText: "Documents" })).toContainText("you can edit");
  await expect(menu(page, "Documents")).toHaveCount(0); // the shared folder itself isn't theirs
  await item(page, "Documents").click();
  await expect(page.getByText("You can add things here")).toBeVisible();
  // Inside a folder nothing is asked: it follows the folder.
  await page.locator("input[type=file]").setInputFiles([file("from-devbot.txt")]);
  await expect(page.getByText("Uploaded from-devbot.txt")).toBeVisible();
  await menu(page, "from-devbot.txt").click();
  await expect(page.getByRole("menuitem")).toHaveText(["View", "Download", "Public link", "Rename"]);
  await page.keyboard.press("Escape");

  await switchUser(page, "admin@unidisk.local");
  await openShare(page, "Documents");
  await page.getByRole("button", { name: `Stop sharing with ${DEVBOT}` }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Done" }).click();
  await switchUser(page, DEVBOT);
  await page.getByRole("link", { name: "Shared" }).click();
  await expect(item(page, "Projects")).toBeVisible();
  await expect(item(page, "Documents")).toHaveCount(0);
});

test("a view-only folder offers nothing that would fail", async ({ page }) => {
  await signIn(page, DEVBOT);
  await page.getByRole("link", { name: "Shared" }).click();
  await item(page, "Photos").click();
  await expect(page.getByText("Shared with you to view.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Upload" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "New folder" })).toHaveCount(0);
  await menu(page, "profile.png").click();
  await expect(page.getByRole("menuitem")).toHaveText(["View", "Download", "Public link"]);
});

test("the share dialog says when a folder above already shares an item", async ({ page }) => {
  await signIn(page);
  await item(page, "Photos Shared").click();
  await expect(page.getByText("Anything added here can be opened by the people it’s shared with.")).toBeVisible();
  await openShare(page, "profile.png");
  await expect(page.getByText(/Also open to everyone, because it’s inside the shared folder “Photos”/)).toBeVisible();
});

test("a new folder for a role, then found under Shared by me", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "New folder" }).click();
  await page.getByLabel("Folder name").fill("Team drop");
  await page.getByRole("radio", { name: /Specific people/ }).check();
  await page.getByRole("option", { name: "Uploader" }).click();
  await page.getByRole("checkbox", { name: /add, rename and delete/ }).check();
  await page.getByRole("button", { name: "Create folder" }).click();
  await expect(page.getByText("Folder created")).toBeVisible();
  await page.getByRole("link", { name: "Shared" }).click();
  await page.getByRole("button", { name: "Shared by me" }).click();
  await expect(page.getByRole("row").filter({ has: item(page, "Team drop") })).toContainText("Uploader");
});

test("public links are made and removed in the same dialog", async ({ page }) => {
  await signIn(page);
  await openShare(page, "budget-2026.csv");
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByText(/Works until/)).toBeVisible();
  await page.getByRole("button", { name: "Remove this link" }).click();
  await expect(page.getByText(/Works until/)).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Create link" })).toBeVisible();
});

test("the admin chooses what new files start as", async ({ page }) => {
  await signIn(page);
  await page.getByRole("link", { name: "Storage Pool" }).click();
  await page.getByRole("button", { name: "Everyone", exact: true }).click();
  await expect(page.getByText("New files start visible to everyone")).toBeVisible();
  await page.getByRole("link", { name: "Files" }).click();
  await expect(item(page, "README.md")).toBeVisible();
  await page.locator("input[type=file]").setInputFiles([file("open.txt")]);
  await expect(page.getByRole("radio", { name: /Everyone/ })).toBeChecked();
});
