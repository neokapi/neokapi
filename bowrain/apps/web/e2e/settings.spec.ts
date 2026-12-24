import { test, expect, type Page } from "./helpers/test";
import {
  authenticate,
  getOrCreateWorkspace,
  createEditorProject,
  deleteAllEditorProjects,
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
let wsName: string;
let projectId: string;

test.describe("Settings", () => {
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
    wsName = ws.name;
    await deleteAllEditorProjects(token, wsSlug);
    const proj = await createEditorProject(token, wsSlug, "Travel guide", "en", ["fr"]);
    projectId = proj.id;
    // With one project in the workspace, a page about one project opens on it.
    await createEditorProject(token, wsSlug, "Second project", "en", ["fr"]);
  });

  test.beforeEach(async ({ page }) => injectAuthCookie(page, token));

  // Settings follow the picker, so each heading says whose settings it shows.
  test("a heading names the workspace or the picked project", async ({ page }) => {
    const heading = page.getByRole("heading", { level: 1 });
    await page.goto(`/${wsSlug}/settings/people?project=${projectId}`);
    await expect(heading).toHaveText("Travel guide · People", { timeout: 15000 });
    await page.getByTestId("tab-billing").click();
    await expect(heading).toHaveText(`${wsName} · Billing`);
    await page.getByTestId("tab-people").click();
    await page.getByTestId("workspace-settings").click();
    await expect(heading).toHaveText(`${wsName} · People`);
    await expect(page).toHaveURL(new RegExp(`/${wsSlug}/settings/people$`));
  });

  test("automations without a project lists the projects", async ({ page }) => {
    const heading = page.getByRole("heading", { level: 1 });
    await page.goto(`/${wsSlug}/settings/automations`);
    await expect(heading).toHaveText(`${wsName} · Automations`, { timeout: 15000 });
    await page.getByTestId(`choose-project-${projectId}`).click();
    await expect(heading).toHaveText("Travel guide · Automations");
    // The workspace has no automations page of its own to go back to.
    await page.getByTestId("workspace-settings").click();
    await expect(heading).toHaveText(`${wsName} · General`);
  });

  test("the people of a workspace have names", async ({ page }) => {
    await page.goto(`/${wsSlug}/settings/people`);
    const members = page.getByTestId("workspace-members").getByRole("listitem");
    await expect(members.first()).toBeVisible({ timeout: 15000 });
    await expect(members.filter({ hasText: "Owner" })).not.toHaveCount(0);

    await page.getByRole("button", { name: "Read the audit log" }).click();
    await expect(page.getByRole("heading", { level: 1 })).toHaveText(`${wsName} · Audit log`);
    await page.goBack();
    await expect(members.first()).toBeVisible();
  });

  test("a project is renamed, archived and restored", async ({ page }) => {
    const heading = page.getByRole("heading", { level: 1 });
    await page.goto(`/${wsSlug}/settings?project=${projectId}`);
    await page.getByRole("button", { name: "Edit project" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByRole("textbox").first().fill("City guide");
    await dialog.getByRole("button", { name: /^Save/ }).click();
    await expect(heading).toHaveText("City guide · General");
    await expect(page.getByTestId("project-picker")).toHaveText("City guide");

    await page.getByRole("button", { name: "Archive project" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Archive" }).click();
    await expect(page).toHaveURL(new RegExp(`/${wsSlug}/?$`));
    await expect(page.getByTestId(`project-card-${projectId}`)).toHaveCount(0);

    await page.getByTestId("nav-settings").click();
    // The archive holds at least this project, and the button says how many.
    await page.getByRole("button", { name: /^See \d+ projects?$/ }).click();
    await expect(heading).toHaveText(`${wsName} · Archived projects`);
    const row = page.getByTestId(`archived-${projectId}`);
    await expect(row).toContainText("City guide");
    await row.getByRole("button", { name: "Restore" }).click();
    await expect(row).toHaveCount(0);
    await page.getByTestId("nav-home").click();
    await expect(page.getByTestId(`project-card-${projectId}`)).toBeVisible();
  });
});
