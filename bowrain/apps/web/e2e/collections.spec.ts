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
    const proj = await createEditorProject(token, wsSlug, "Collections Project", "en", ["fr"]);
    projectId = proj.id;
    await uploadSeedFiles(token, wsSlug, projectId, ["about-us.html"]);
  });

  test("add one, put a file in it, rename it and delete it", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/content?project=${projectId}`);
    const rail = page.getByTestId("collection-rail");
    await expect(rail).toBeVisible({ timeout: 15000 });

    // The page opens on every item.
    await expect(page.getByTestId("collection-all")).toHaveAttribute("aria-current", "true");
    await expect(page.locator('[data-testid^="file-row-"]')).toHaveCount(1);

    await page.getByTestId("create-collection").click();
    await page.getByPlaceholder("e.g. Marketing, Documentation").fill("Emails");
    await page.getByRole("button", { name: "Create", exact: true }).click();
    const emails = rail.getByRole("button", { name: /^Emails/ });
    await emails.click();
    await expect(page).toHaveURL(/collection=/);
    await expect(page.locator('[data-testid^="file-row-"]')).toHaveCount(0);

    await page.locator('input[type="file"]').setInputFiles({
      name: "welcome.json",
      mimeType: "application/json",
      buffer: Buffer.from('{"subject":"Welcome aboard"}'),
    });
    await expect(page.locator('[data-testid^="file-row-"]')).toHaveCount(1);

    await rail.getByRole("button", { name: "Actions for Emails" }).click();
    await page.getByRole("menuitem", { name: "Edit" }).click();
    await page.getByPlaceholder("e.g. Marketing, Documentation").fill("Mail");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(rail.getByRole("button", { name: /^Mail/ })).toBeVisible();

    await page.getByTestId("collection-all").click();
    await expect(page).not.toHaveURL(/collection=/);
    await expect(page.locator('[data-testid^="file-row-"]')).toHaveCount(2);

    // Deleting a collection keeps its files in the project.
    await rail.getByRole("button", { name: "Actions for Mail" }).click();
    await page.getByRole("menuitem", { name: "Delete" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Delete" }).click();
    await expect(rail.getByRole("button", { name: /^Mail/ })).toHaveCount(0);
    await expect(page.locator('[data-testid^="file-row-"]')).toHaveCount(2);
  });
});
