import { test, expect, type Page } from "./helpers/test";
import {
  authenticate,
  getOrCreateWorkspace,
  createEditorProject,
  getEditorProject,
  findItemName,
  uploadSeedFiles,
  deleteAllEditorProjects,
  waitForServer,
} from "./helpers/api-client";

const BASE_URL = process.env.BOWRAIN_URL || "http://localhost:8080";

/** Inject the auth token as an HttpOnly cookie via Playwright's cookie API. */
async function injectAuthCookie(page: Page, authToken: string) {
  const url = new URL(BASE_URL);
  await page.context().addCookies([
    {
      name: "bowrain_session",
      value: authToken,
      domain: url.hostname,
      path: "/api/",
      httpOnly: true,
      sameSite: "Lax" as const,
    },
  ]);
}

/** Open a page of Context: the rail opens the place, its row of tabs the page. */
async function openContextTab(page: Page, tab: string) {
  await page.getByTestId("nav-context").click();
  const item = page.getByTestId(`tab-${tab}`);
  await expect(item).toBeVisible({ timeout: 10000 });
  await item.click();
}

let token: string;
let wsSlug: string;
let projectId: string;

test.describe("Routing", () => {
  test.use({ viewport: { width: 1280, height: 800 } });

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

    const proj = await createEditorProject(token, wsSlug, "Routing Test Project", "en", ["fr"]);
    await uploadSeedFiles(token, wsSlug, proj.id, ["about-us.html"]);
    projectId = proj.id;
  });

  test("deep link to workspace dashboard loads correctly", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}`);

    // Dashboard should show the project
    await expect(page.getByText("Routing Test Project").first()).toBeVisible({ timeout: 10000 });

    // URL should be the workspace slug
    expect(page.url()).toContain(`/${wsSlug}`);
  });

  test("a project's linked address opens its documents", async ({ page }) => {
    await injectAuthCookie(page, token);
    // What kapi push prints, and what a pull request comment links to.
    for (const address of [`/p/${projectId}/s/main`, `/p/${projectId}`]) {
      await page.goto(`/${wsSlug}${address}`);
      await expect(page).toHaveURL(new RegExp(`/${wsSlug}/content\\?project=${projectId}$`), {
        timeout: 10000,
      });
      await expect(page.locator('[data-slot="documents"]')).toBeVisible({ timeout: 10000 });
      await expect(page.getByTestId("project-picker")).toHaveText("Routing Test Project");
    }
  });

  // A document's address ends in a file name, which the CDN and the server that
  // stands in for it here could take for a file of the app.
  test("a link to a document opens in a new page", async ({ context, page }) => {
    await injectAuthCookie(page, token);
    const fresh = await context.newPage();
    const answer = await fresh.goto(`/${wsSlug}/p/${projectId}/s/main/at/about-us.html`);
    expect(answer?.status()).toBe(200);
    await expect(fresh.locator("[data-passage-unit]").first()).toBeVisible({ timeout: 10000 });
  });

  test("reloading a document keeps the text the reader was at", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/p/${projectId}/s/main/at/about-us.html`);
    const text = page.locator("[data-passage-unit]").nth(1);
    await text.click({ position: { x: 4, y: 4 } });
    await expect(page).toHaveURL(/at\/about-us\.html\?block=/);
    const chosen = await page.locator("[data-passage-place]").getAttribute("data-passage-unit");
    const answer = await page.reload();
    expect(answer?.status()).toBe(200);
    await expect(page.locator("[data-passage-place]")).toHaveAttribute(
      "data-passage-unit",
      chosen!,
      { timeout: 10000 },
    );
  });

  test("the account address without a workspace opens the account page", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto("/settings");
    await expect(page).toHaveURL(/\/user-settings$/, { timeout: 10000 });
  });

  test("the picked project stays while the reader moves between places", async ({ page }) => {
    await injectAuthCookie(page, token);
    await createEditorProject(token, wsSlug, "Second Project", "en", ["fr"]);
    await page.goto(`/${wsSlug}`);

    await page.getByTestId("project-picker").click();
    await page.getByTestId(`pick-project-${projectId}`).click();
    await expect(page).toHaveURL(new RegExp(`\\?project=${projectId}$`), { timeout: 10000 });

    for (const place of ["review", "content", "context", "settings", "home"]) {
      await page.getByTestId(`nav-${place}`).click();
      await expect(page).toHaveURL(new RegExp(`[?&]project=${projectId}`), { timeout: 10000 });
    }

    // Documents belong to one project, so with all of them it asks which.
    await page.getByTestId("nav-content").click();
    await page.getByTestId("project-picker").click();
    await page.getByTestId("pick-all-projects").click();
    await expect(page).toHaveURL(new RegExp(`/${wsSlug}/content$`), { timeout: 10000 });
    await page.getByTestId(`choose-project-${projectId}`).click();
    await expect(page.locator('[data-slot="documents"]')).toBeVisible({ timeout: 10000 });
  });

  test("the Flows tab lists the built-in flows", async ({ page }) => {
    // The tab failed on every project because the server listed the one-step
    // built-ins with "edges": null and the flow cards iterate the edges.
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/settings/automations?project=${projectId}`);
    await page.getByRole("button", { name: "Flows", exact: true }).click();

    await expect(page.getByTestId("flow-list")).toBeVisible({ timeout: 10000 });
    // Two one-step built-ins (no edges) and one with edges.
    for (const id of ["pseudo-translate", "recycle", "translate"]) {
      await expect(page.getByTestId(`flow-item-${id}`)).toBeVisible();
    }
    expect(errors).toEqual([]);
  });

  test("deep link to the documents loads the file list", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/content?project=${projectId}`);

    await expect(page.locator('[data-slot="documents"]')).toBeVisible({ timeout: 10000 });
  });

  test("deep link to editor loads correctly", async ({ page }) => {
    await injectAuthCookie(page, token);
    // The route addresses the item by name, carried as the surface's trailing
    // splat — real path segments, so a nested name needs no encoding.
    const proj = await getEditorProject(token, wsSlug, projectId);
    const itemName = findItemName(proj, "about-us.html");
    await page.goto(`/${wsSlug}/p/${projectId}/s/main/translate/${itemName}`);

    // Editor should load (Visual/Table view switcher is always visible)
    await expect(page.getByTestId("view-switcher")).toBeVisible({ timeout: 30000 });

    // URL should contain the item name
    expect(page.url()).toContain(`/s/main/translate/${itemName}`);
  });

  test("deep link to content memory explorer loads correctly", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context/memory`);

    // content memory browser should be visible
    await expect(page.getByTestId("tm-browser")).toBeVisible({ timeout: 10000 });
  });

  test("deep link to the terms loads correctly", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context/terms`);
    await expect(page.getByRole("heading", { name: "Terms", level: 1 })).toBeVisible({
      timeout: 10000,
    });
  });

  test("deep link to settings loads correctly", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/settings`);

    await expect(page.getByTestId("settings-heading")).toBeVisible({ timeout: 10000 });
    expect(page.url()).toContain("/settings");
  });

  test("URL persists on page refresh", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/content?project=${projectId}&locale=fr`);
    await expect(page.locator('[data-slot="documents"]')).toBeVisible({ timeout: 10000 });

    await page.reload();

    await expect(page.locator('[data-slot="documents"]')).toBeVisible({ timeout: 10000 });
    await expect(page).toHaveURL(new RegExp(`/content\\?project=${projectId}&locale=fr$`));
  });

  test("sidebar navigation updates URL", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}`);
    await expect(page.getByTestId("nav-home")).toBeVisible({ timeout: 10000 });

    await openContextTab(page, "memory");
    await expect(page.getByTestId("tm-browser")).toBeVisible({ timeout: 10000 });
    expect(page.url()).toContain("/context/memory");

    // Navigate to settings via sidebar
    await page.getByTestId("nav-settings").click();
    await expect(page.getByTestId("settings-heading")).toBeVisible({ timeout: 10000 });
    expect(page.url()).toContain("/settings");

    // Navigate back to dashboard via sidebar
    await page.getByTestId("nav-home").click();
    await expect(page.getByText("Routing Test Project").first()).toBeVisible({ timeout: 10000 });
    // Dashboard route should be just the workspace slug
    expect(page.url()).toMatch(new RegExp(`/${wsSlug}/?$`));
  });

  test("browser back/forward navigation works", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}`);
    await expect(page.getByTestId("nav-home")).toBeVisible({ timeout: 10000 });

    // Navigate to content memory
    await openContextTab(page, "memory");
    await expect(page.getByTestId("tm-browser")).toBeVisible({ timeout: 10000 });

    // Navigate to settings
    await page.getByTestId("nav-settings").click();
    await expect(page.getByTestId("settings-heading")).toBeVisible({ timeout: 10000 });

    // Go back — should be on content memory
    await page.goBack();
    await expect(page.getByTestId("tm-browser")).toBeVisible({ timeout: 10000 });
    expect(page.url()).toContain("/context/memory");

    // Go back again: the place's first page, then the dashboard. The rail and
    // the row of tabs are two history entries.
    await page.goBack();
    await page.goBack();
    await expect(page.getByText("Routing Test Project").first()).toBeVisible({ timeout: 10000 });

    // Go forward: Context again.
    await page.goForward();
    await expect(page).toHaveURL(new RegExp(`/${wsSlug}/context`), { timeout: 10000 });
  });

  test("the tabs of Context are its pages", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}`);
    await expect(page.getByTestId("nav-home")).toBeVisible({ timeout: 10000 });

    await page.getByTestId("nav-context").click();
    for (const id of ["explorer", "terms", "rules", "voice", "memory"]) {
      await expect(page.getByTestId(`tab-${id}`)).toBeVisible({ timeout: 10000 });
    }

    await page.getByTestId("tab-terms").click();
    await expect(page).toHaveURL(new RegExp(`/${wsSlug}/context/terms`), { timeout: 10000 });
    await expect(page.getByTestId("tab-terms")).toHaveAttribute("aria-current", "page");
  });
});
