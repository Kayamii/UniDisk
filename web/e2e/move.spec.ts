import { expect, test, type Page } from "@playwright/test";

// Moving files and folders (UD-030), against the demo build. In the seed,
// Photos is shared with everyone and Projects (edit) with devbot's role.

async function signIn(page: Page, email = "admin@unidisk.local") {
  await page.goto("./");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("demo");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Sign out")).toBeVisible();
}

const item = (page: Page, name: string) => page.getByRole("table").getByRole("button", { name, exact: true });
const row = (page: Page, name: string) => page.getByRole("row").filter({ has: page.getByRole("button", { name, exact: true }) });
const dialog = (page: Page) => page.getByRole("dialog");
const crumb = (page: Page, name: string) => page.getByRole("main").getByRole("button", { name, exact: true });

async function openMove(page: Page, name: string) {
  await page.getByRole("button", { name: `Actions for ${name}` }).click();
  await page.getByRole("menuitem", { name: "Move to…" }).click();
}

test("moving a file with the dialog, and going to see it", async ({ page }) => {
  await signIn(page);
  await openMove(page, "budget-2026.csv");
  await expect(dialog(page)).toContainText("in this folder now");
  await expect(dialog(page).getByRole("button", { name: "Move here" })).toBeDisabled();
  await dialog(page).getByRole("button", { name: "Documents" }).click();
  await dialog(page).getByRole("button", { name: "Contracts" }).click();
  await expect(dialog(page)).toContainText("No folders in here.");
  await dialog(page).getByRole("button", { name: "Move here" }).click();
  await expect(dialog(page)).toHaveCount(0);
  await expect(item(page, "budget-2026.csv")).toHaveCount(0);
  await page.getByRole("button", { name: "Show" }).click();
  await expect(item(page, "budget-2026.csv")).toBeVisible();
  await expect(item(page, "msa-signed.pdf")).toBeVisible();
  await expect(crumb(page, "Documents")).toBeVisible();
});

test("a folder can't go into itself, and a taken name is explained", async ({ page }) => {
  await signIn(page);
  await openMove(page, "Documents");
  await expect(dialog(page).getByRole("button", { name: "Documents" })).toBeDisabled();
  await page.keyboard.press("Escape");

  await page.locator("input[type=file]").setInputFiles([{ name: "invoice-0042.pdf", mimeType: "application/pdf", buffer: Buffer.from("x") }]);
  await dialog(page).getByRole("button", { name: "Upload" }).click();
  await expect(item(page, "invoice-0042.pdf")).toBeVisible();
  await openMove(page, "invoice-0042.pdf");
  await dialog(page).getByRole("button", { name: "Documents" }).click();
  await expect(dialog(page)).toContainText("\"invoice-0042.pdf\" already exists in that folder");
  await expect(dialog(page).getByRole("button", { name: "Move here" })).toBeDisabled();
});

test("dragging several items into a shared folder asks first", async ({ page }) => {
  await signIn(page);
  await page.getByLabel("Select README.md").check();
  await item(page, "budget-2026.csv").click({ modifiers: ["ControlOrMeta"] });
  await expect(page.getByText("2 selected")).toBeVisible();

  await row(page, "README.md").dragTo(row(page, "Photos Shared"));
  await expect(dialog(page)).toContainText("Everyone will be able to open them.");
  await dialog(page).getByRole("button", { name: "Cancel" }).click();
  await expect(item(page, "README.md")).toBeVisible();

  await row(page, "README.md").dragTo(row(page, "Photos Shared"));
  await dialog(page).getByRole("button", { name: "Move 2 items" }).click();
  await expect(page.getByText("Moved 2 items to Photos")).toBeVisible();
  await expect(item(page, "README.md")).toHaveCount(0);
  await expect(item(page, "budget-2026.csv")).toHaveCount(0);
  await expect(page.getByText("2 selected")).toHaveCount(0);
});

test("dragging into a private folder and back up to Home", async ({ page }) => {
  await signIn(page);
  await row(page, "README.md").dragTo(row(page, "Documents"));
  await expect(page.getByText("Moved “README.md” to Documents")).toBeVisible();
  await item(page, "Documents").click();
  await row(page, "README.md").dragTo(crumb(page, "Home"));
  await expect(page.getByText("Moved “README.md” to Home")).toBeVisible();
  await expect(item(page, "README.md")).toHaveCount(0);
  await crumb(page, "Home").click();
  await expect(item(page, "README.md")).toBeVisible();
  // Indexed content stays where its provider has it.
  await expect(page.getByLabel(/^Select .*Google Drive/)).toHaveCount(0);
});

test("selecting a range, all, and nothing", async ({ page }) => {
  await signIn(page);
  await page.getByLabel("Select Backups").check();
  await page.getByLabel("Select Photos").click({ modifiers: ["Shift"] });
  await expect(page.getByText("3 selected")).toBeVisible(); // Backups, Documents, Photos
  await page.keyboard.press("Escape");
  await expect(page.getByText(/\d selected/)).toHaveCount(0);
  await page.getByLabel("Select all").check();
  await expect(page.getByText(/\d selected/)).toBeVisible();
  await item(page, "Documents").click(); // another folder starts afresh
  await expect(page.getByText(/\d selected/)).toHaveCount(0);
});

test("someone who may edit a shared folder moves things only inside it", async ({ page }) => {
  await signIn(page, "devbot@unidisk.local");
  await page.getByRole("link", { name: "Shared" }).click();
  await item(page, "Projects").click();
  await openMove(page, "roadmap.md");
  await expect(dialog(page).getByRole("button", { name: "Home" })).toHaveCount(0);
  await dialog(page).getByRole("button", { name: "unidisk" }).click();
  await dialog(page).getByRole("button", { name: "Move here" }).click();
  await expect(page.getByText("Moved “roadmap.md” to unidisk")).toBeVisible();
  await page.getByRole("button", { name: "Show" }).click();
  await expect(item(page, "roadmap.md")).toBeVisible();
});

test("putting your own file in someone else's folder says it becomes theirs", async ({ page }) => {
  await signIn(page, "devbot@unidisk.local");
  await page.locator("input[type=file]").setInputFiles([{ name: "mine.txt", mimeType: "text/plain", buffer: Buffer.from("x") }]);
  await dialog(page).getByRole("button", { name: "Upload" }).click();
  await openMove(page, "mine.txt");
  await dialog(page).getByRole("button", { name: "Shared with me" }).click();
  await expect(dialog(page).getByRole("button", { name: "Move here" })).toBeDisabled();
  await dialog(page).getByRole("button", { name: "Projects" }).click();
  await expect(dialog(page)).toContainText("What you move there becomes theirs.");
  await dialog(page).getByRole("button", { name: "Move here" }).click();
  await page.getByRole("button", { name: "Show" }).click();
  await expect(item(page, "mine.txt")).toBeVisible();
  await expect(page.getByText("Shared with you. You can add things here")).toBeVisible();
});

// What a move changes is said wherever it starts from.
const results = async (page: Page, q: string) => {
  await page.getByRole("textbox", { name: "Search files and folders" }).fill(q);
  await expect(page.getByRole("status").filter({ hasText: /result/ })).toContainText(`“${q}”`);
};

test("from search: who loses access is said, in the dialog and before a drop", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 1600 }); // both rows on screen, for the drag
  await signIn(page);
  await results(page, "ro"); // roadmap.md, in Projects, and the folder Projects itself
  await openMove(page, "roadmap.md");
  await expect(dialog(page)).toContainText("The Uploader role will no longer give access to it.");
  await page.keyboard.press("Escape");
  await results(page, "o"); // also finds Documents
  await row(page, "roadmap.md Shared").dragTo(row(page, "Documents"));
  await expect(dialog(page)).toContainText("The Uploader role will no longer give access to it.");
});

test("an admin is told when something changes hands", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "My files" }).click();
  await openMove(page, "README.md");
  await dialog(page).getByRole("button", { name: "Release builds" }).click();
  await expect(dialog(page)).toContainText("It will belong to devbot@unidisk.local.");
  await page.keyboard.press("Escape");
  await results(page, "checksums");
  await openMove(page, "checksums.txt");
  await dialog(page).getByRole("button", { name: "Documents" }).click();
  await expect(dialog(page)).toContainText("It will belong to you.");
  await expect(dialog(page)).toContainText("devbot@unidisk.local will no longer be able to open it.");
  await expect(dialog(page)).not.toContainText("Admin role"); // opens everything anyway
});

test("of a mixed selection, what's yours is said to change hands", async ({ page }) => {
  await signIn(page, "devbot@unidisk.local");
  await results(page, "s");
  await page.getByLabel("Select checksums.txt").check(); // their own
  await page.getByLabel("Select notes.txt").check(); // in Projects, which they may edit
  await page.getByRole("button", { name: "Move to…" }).click();
  await dialog(page).getByRole("button", { name: "Projects" }).click();
  await expect(dialog(page)).toContainText("What’s yours among them becomes theirs.");
});

test("an editor is told when a folder is open to other people", async ({ page }) => {
  await signIn(page);
  await item(page, "Projects Shared").click();
  await page.getByRole("button", { name: "Actions for unidisk" }).click();
  await page.getByRole("menuitem", { name: "Share" }).click();
  await page.getByRole("combobox", { name: "What everyone can do" }).click();
  await page.getByRole("option", { name: "Can view" }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Sign out" }).click();
  await signIn(page, "devbot@unidisk.local");
  await page.getByRole("link", { name: "Shared" }).click();
  await item(page, "Projects").click();
  await openMove(page, "roadmap.md");
  await dialog(page).getByRole("button", { name: "unidisk" }).click();
  await expect(dialog(page)).toContainText("will follow the sharing of “unidisk”");
});
