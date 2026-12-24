import { test, expect, type Page } from "./helpers/test";
import {
  authenticate,
  getOrCreateWorkspace,
  createEditorProject,
  deleteAllEditorProjects,
  uploadSeedFiles,
  waitForServer,
} from "./helpers/api-client";

const BASE_URL = process.env.BOWRAIN_URL || "http://localhost:8080";

/** Inject the auth token as an HttpOnly cookie via Playwright's cookie API. */
async function injectAuthCookie(page: Page, authToken: string) {
  await page.context().addCookies([
    {
      name: "bowrain_session",
      value: authToken,
      domain: new URL(BASE_URL).hostname,
      path: "/api/",
      httpOnly: true,
      sameSite: "Lax" as const,
    },
  ]);
}

let token: string;
let wsSlug: string;
let projectId: string;

test.describe("Collections of a project", () => {
  test.use({ viewport: { width: 1280, height: 900 } });

  test.beforeAll(async () => {
    await waitForServer();
    token = await authenticate();
    const ws = await getOrCreateWorkspace(
      token,
      process.env.BOWRAIN_WORKSPACE_NAME || "Acme Inc.",
      process.env.BOWRAIN_WORKSPACE || "acme",
    );
    wsSlug = ws.slug;
    await deleteAllEditorProjects(token, wsSlug);
    const proj = await createEditorProject(token, wsSlug, "Collections Project", "en", [
      "fr",
      "de",
    ]);
    projectId = proj.id;
    await uploadSeedFiles(token, wsSlug, projectId, ["about-us.html"]);
  });

  test("add one, put a file in it, rename it and delete it", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/content?project=${projectId}`);
    const documents = page.locator('[data-slot="document"]');
    const picker = page.getByRole("combobox", { name: "Collection" });
    // The page opens on every document.
    await expect(documents).toHaveCount(1, { timeout: 15000 });
    await expect(picker).toHaveText("All collections");

    await picker.click();
    await page.getByRole("button", { name: "New collection" }).click();
    await page.getByPlaceholder("e.g. Marketing, Documentation").fill("Emails");
    await page.getByRole("button", { name: "Create", exact: true }).click();
    await picker.click();
    await page.getByRole("option", { name: /^Emails/ }).click();
    await expect(page).toHaveURL(/collection=/);
    await expect(documents).toHaveCount(0);

    await page.locator('input[type="file"]').setInputFiles({
      name: "welcome.json",
      mimeType: "application/json",
      buffer: Buffer.from('{"subject":"Welcome aboard"}'),
    });
    await expect(documents).toHaveCount(1);

    await page.getByRole("button", { name: "Change the collection Emails" }).click();
    await page.getByRole("menuitem", { name: "Edit" }).click();
    await page.getByPlaceholder("e.g. Marketing, Documentation").fill("Mail");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(picker).toHaveText("Mail");

    await picker.click();
    await page.getByRole("option", { name: "All collections" }).click();
    await expect(page).not.toHaveURL(/collection=/);
    await expect(documents).toHaveCount(2);

    // Deleting a collection keeps its files in the project.
    await picker.click();
    await page.getByRole("option", { name: /^Mail/ }).click();
    await expect(documents).toHaveCount(1);
    await page.getByRole("button", { name: "Change the collection Mail" }).click();
    await page.getByRole("menuitem", { name: "Delete" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Delete" }).click();
    await expect(picker).toHaveText("All collections");
    await expect(documents).toHaveCount(2);
    await picker.click();
    await expect(page.getByRole("option", { name: /^Mail/ })).toHaveCount(0);
  });

  test("a language picked in the list opens the document in it", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/content?project=${projectId}`);
    await page.getByRole("combobox", { name: "Language" }).click();
    await page.getByRole("option", { name: /French/ }).click();
    await expect(page).toHaveURL(/locale=fr/);
    await page.locator('[data-document="about-us.html"] [data-slot="document-open"]').click();
    await expect(page).toHaveURL(/\/at\/about-us\.html\?edition=fr/);
    await page.goBack();
    await expect(page).toHaveURL(/locale=fr/);
  });
});
