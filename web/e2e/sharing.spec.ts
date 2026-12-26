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
  await menu(page, "Documents").click(); // the shared folder itself isn't theirs
  await expect(page.getByRole("menuitem")).toHaveText(["Add to favorites"]);
  await page.keyboard.press("Escape");
  await item(page, "Documents").click();
  await expect(page.getByText("You can add things here")).toBeVisible();
  // Inside a folder nothing is asked: it follows the folder.
  await page.locator("input[type=file]").setInputFiles([file("from-devbot.txt")]);
  await expect(page.getByText("Uploaded from-devbot.txt")).toBeVisible();
  await menu(page, "from-devbot.txt").click();
  await expect(page.getByRole("menuitem")).toHaveText(["View", "Download", "Public link", "Add to favorites", "Rename", "Move to…"]);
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
  await expect(page.getByRole("menuitem")).toHaveText(["View", "Download", "Public link", "Add to favorites"]);
});

test("the share dialog never looks more private than the item is", async ({ page }) => {
  await signIn(page);
  const dialog = page.getByRole("dialog");
  await item(page, "Photos Shared").click();
  await expect(page.getByText("Open to everyone. So is anything added here.")).toBeVisible();
  await openShare(page, "profile.png");
  // Everyone gets it through the folder: said on their row, and not a choice.
  const everyone = dialog.getByRole("listitem").filter({ hasText: "Everyone else" });
  await expect(everyone).toContainText("Through the folder “Photos”");
  await expect(everyone).toContainText("Can view");
  await expect(dialog.getByText("Can’t open")).toHaveCount(0);
  await expect(page.getByRole("combobox", { name: "What everyone can do" })).toHaveCount(0);
  await page.getByRole("button", { name: "Done" }).click();

  // More can be given on top of what a folder above gives, and taken back.
  await page.getByRole("button", { name: "New folder" }).click();
  await page.getByLabel("Folder name").fill("Drop");
  await page.getByRole("button", { name: "Create folder" }).click();
  await openShare(page, "Drop");
  const level = page.getByRole("combobox", { name: "What everyone can do" });
  await expect(level).toHaveText("Can view");
  await level.click();
  await expect(page.getByRole("option")).toHaveText(["Can view", "Can edit"]);
  await page.getByRole("option", { name: "Can edit" }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
  await expect(level).toHaveText("Can edit");
  await level.click();
  await page.getByRole("option", { name: "Can view" }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
  await expect(level).toHaveText("Can view");
});

test("a share made on an item stays visible and removable under a shared folder", async ({ page }) => {
  await signIn(page);
  await item(page, "Projects Shared").click(); // the Uploader role can edit it
  await page.getByRole("button", { name: "New folder" }).click();
  await page.getByLabel("Folder name").fill("Inner");
  await page.getByRole("button", { name: "Create folder" }).click();
  await page.locator("input[type=file]").setInputFiles([file("plan.txt")]);
  await openShare(page, "plan.txt");
  const dialog = page.getByRole("dialog");
  // Editing the folder means being able to change this file too.
  const role = dialog.getByRole("listitem").filter({ hasText: "Uploader" });
  await expect(role).toContainText("Can edit");
  await expect(role.getByRole("button")).toHaveCount(0);
  await page.getByRole("combobox", { name: "Share with people or roles" }).fill("maya");
  await page.getByRole("option", { name: MAYA }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Done" }).click();

  // Now the folder is shared with maya as well: the file's own share remains.
  await page.getByRole("link", { name: "Files" }).click();
  await openShare(page, "Projects");
  await page.getByRole("combobox", { name: "Share with people or roles" }).fill("maya");
  await page.getByRole("option", { name: MAYA }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Done" }).click();
  await item(page, "Projects Shared").click();
  await openShare(page, "plan.txt");
  const maya = dialog.getByRole("listitem").filter({ hasText: MAYA });
  await expect(maya).toContainText("Shared here, and through the folder “Projects”");
  await maya.getByRole("button", { name: `Remove the share made here for ${MAYA}` }).click();
  await expect(maya).toContainText("Through the folder “Projects”");
  await expect(maya.getByRole("button")).toHaveCount(0);
});

test("quick changes in a row are all saved", async ({ page }) => {
  await signIn(page);
  await openShare(page, "Documents");
  for (const [q, name] of [["maya", MAYA], ["devbot", DEVBOT]]) {
    await page.getByRole("combobox", { name: "Share with people or roles" }).fill(q);
    await page.getByRole("option", { name }).click();
  }
  await page.getByRole("button", { name: `Stop sharing with ${MAYA}` }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Done" }).click();
  await openShare(page, "Documents");
  await expect(page.getByRole("button", { name: `Stop sharing with ${DEVBOT}` })).toBeVisible();
  await expect(page.getByRole("button", { name: `Stop sharing with ${MAYA}` })).toHaveCount(0);
});

test("the keyboard: nobody is picked by accident, Esc closes one thing at a time", async ({ page }) => {
  await signIn(page);
  await openShare(page, "Documents");
  const search = page.getByRole("combobox", { name: "Share with people or roles" });
  await search.click();
  await expect(page.getByRole("option", { name: "Viewer" })).toBeVisible();
  await search.press("Enter"); // nothing typed, nothing chosen
  await expect(page.getByRole("button", { name: /Stop sharing/ })).toHaveCount(0);
  await search.press("Escape");
  await expect(page.getByRole("option")).toHaveCount(0);
  await expect(page.getByRole("dialog")).toBeVisible();
  await search.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
});

test("uploads carry on past a failure and while looking elsewhere", async ({ page }) => {
  await signIn(page);
  await item(page, "Documents").click();
  await page.locator("input[type=file]").setInputFiles([file("one.txt")]);
  await expect(page.getByText("Uploaded one.txt")).toBeVisible();
  await page.locator("input[type=file]").setInputFiles([file("one.txt"), file("two.txt"), file("three.txt")]);
  await page.getByRole("link", { name: "Shared" }).click(); // another page
  await expect(page.getByText("Uploaded 2 files")).toBeVisible();
  await expect(page.getByText("Couldn’t upload one.txt")).toBeVisible();
  await page.getByRole("link", { name: "Files" }).click();
  await item(page, "Documents").click();
  await expect(item(page, "two.txt")).toBeVisible();
  await expect(item(page, "three.txt")).toBeVisible();
});

test("a new folder for a role, then found under Shared by me", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "New folder" }).click();
  await page.getByLabel("Folder name").fill("Team drop");
  await page.getByRole("radio", { name: /Specific people/ }).check();
  await page.getByRole("option", { name: "Uploader" }).click();
  await page.getByRole("checkbox", { name: /add, rename, move and delete/ }).check();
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

test("an owner sees and removes links others made to their file", async ({ page }) => {
  await signIn(page, DEVBOT);
  await page.getByRole("link", { name: "Shared" }).click();
  await item(page, "Photos").click();
  await menu(page, "profile.png").click();
  await page.getByRole("menuitem", { name: "Public link" }).click();
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByText(/Works until/)).toBeVisible();
  await page.getByRole("button", { name: "Done" }).click();

  await switchUser(page, "admin@unidisk.local");
  await item(page, "Photos Shared").click();
  await openShare(page, "profile.png");
  await expect(page.getByText(`made by ${DEVBOT}`)).toBeVisible();
  await page.getByRole("button", { name: "Remove this link" }).click();
  await expect(page.getByText(/made by/)).toHaveCount(0);
});

test("a link that stopped with its maker’s access is still shown to the owner", async ({ page }) => {
  await signIn(page, MAYA);
  await menu(page, "quarterly-report.pdf").click();
  await page.getByRole("menuitem", { name: "Public link" }).click();
  await page.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByText(/Works until/)).toBeVisible();
  await page.getByRole("button", { name: "Done" }).click();

  await switchUser(page, "admin@unidisk.local");
  await page.getByRole("link", { name: "Files" }).click();
  await openShare(page, "quarterly-report.pdf");
  await expect(page.getByText(`made by ${MAYA}`)).toBeVisible();
  await expect(page.getByText(/^Not working/)).toHaveCount(0);
  await page.getByRole("button", { name: `Stop sharing with ${MAYA}` }).click();
  await expect(page.getByText(/^Not working/)).toBeVisible(); // without reopening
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
