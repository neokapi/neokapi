import { test, expect, type Page } from "./helpers/test";
import {
  authenticate,
  getOrCreateWorkspace,
  createEditorProject,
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

let token: string;
let wsSlug: string;
let projectId: string;

/**
 * The context explorer against the real stack.
 *
 * Everything here is served by the running server over a real workspace with a
 * real project: the profiles the push declared, the vocabulary the workspace
 * holds, the dashboard's per-locale rollup. Nothing is stubbed — the point of
 * this spec is that the same component set kapi renders against one project
 * answers here with the dimensions free.
 */
test.describe("Context explorer", () => {
  test.use({ viewport: { width: 1440, height: 900 } });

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

    const proj = await createEditorProject(token, wsSlug, "Explorer Test Project", "en", ["fr"]);
    await uploadSeedFiles(token, wsSlug, proj.id, ["about-us.html"]);
    projectId = proj.id;
  });

  test("Context opens on Explore", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}`);

    await page.getByTestId("nav-context").click();
    await expect(page.getByTestId("tab-explorer")).toHaveAttribute("aria-current", "page", {
      timeout: 10000,
    });
    await expect(page).toHaveURL(new RegExp(`/${wsSlug}/context/explorer`), { timeout: 10000 });
    await expect(page.getByTestId("context-explorer")).toBeVisible({ timeout: 10000 });
  });

  test("the three panes stand over one point", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context/explorer`);

    await expect(page.getByTestId("governs-pane")).toBeVisible({ timeout: 15000 });
    await expect(page.getByTestId("lives-pane")).toBeVisible();
    await expect(page.getByTestId("relates-pane")).toBeVisible();

    // The workspace is the mount's pinned rung, and it addresses the point.
    await expect(page.getByTestId("context-ladder")).toContainText(wsSlug);
    await expect(page.getByTestId("context-address")).toHaveText(`context://`);
  });

  test("the relations pane answers at workspace reach", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context/explorer`);

    const relates = page.getByTestId("relates-pane");
    await expect(relates).toBeVisible({ timeout: 15000 });
    await expect(relates).toHaveAttribute("data-reach", "workspace");
    await expect(relates).toContainText("across the workspace");
  });

  test("picking a project moves the point, and all projects moves it back", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context/explorer`);

    const bar = page.getByTestId("scope-filter-bar");
    await expect(bar).toBeVisible({ timeout: 15000 });
    // The picker over the page is the one control for the project.
    await expect(bar.getByLabel("Project")).toHaveCount(0);
    await page.getByTestId("project-picker").click();
    await page.getByTestId(`pick-project-${projectId}`).click();

    // The tuple is the URL, so the point can be linked to.
    await expect(page).toHaveURL(new RegExp(`project=${projectId}`), { timeout: 10000 });
    await expect(page.getByTestId("context-address")).toContainText(projectId);
    await expect(page.getByTestId("context-ladder")).toContainText(projectId);

    await page.getByTestId("project-picker").click();
    await page.getByTestId("pick-all-projects").click();
    await expect(page.getByTestId("context-address")).toHaveText("context://", { timeout: 10000 });
  });

  test("a point survives a reload", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context/explorer?project=${projectId}`);

    await expect(page.getByTestId("context-explorer")).toBeVisible({ timeout: 15000 });
    await page.reload();
    await expect(page.getByTestId("context-address")).toContainText(projectId, { timeout: 15000 });
  });

  test("the page stays in place while the map loads", async ({ page }) => {
    await injectAuthCookie(page, token);
    // Each of these answers waits until the test lets it through.
    const waitingFor = async (url: RegExp) => {
      const waiting: (() => void)[] = [];
      await page.route(url, async (route) => {
        await new Promise<void>((resolve) => waiting.push(resolve));
        await route.continue();
      });
      return waiting;
    };
    const projects = await waitingFor(/\/projects$/);
    const maps = await waitingFor(/\/context\/map\b/);
    const search = page.getByTestId("search-panel");
    const top = async () => Math.round((await search.boundingBox())!.y);
    const tiles = page.getByTestId("map-tile");

    await page.goto(`/${wsSlug}/context/explorer?project=${projectId}`);
    await expect(search).toBeVisible({ timeout: 15000 });
    await page.evaluate(() => document.fonts.ready);
    const before = await top();

    // The project is known, and the first request for the map goes out.
    while (projects.length > 0) projects.pop()!();
    await expect.poll(() => maps.length).toBe(1);
    await expect(page.getByRole("navigation", { name: "Trail" })).toBeVisible();
    expect(await top()).toBe(before);

    // The first answer has the axes. Its own tiles are not the ones the map opens on.
    maps[0]();
    await expect(page.getByTestId("axis-chip").first()).toBeVisible();
    await expect.poll(() => maps.length).toBe(2);
    await expect(tiles).toHaveCount(0);
    expect(await top()).toBe(before);

    maps[1]();
    await expect(tiles.first()).toBeVisible();
    expect(await top()).toBe(before);
  });

  test("search groups its answer by kind rather than blending it", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context/explorer`);

    const panel = page.getByTestId("search-panel");
    await expect(panel).toBeVisible({ timeout: 15000 });
    await panel.getByTestId("search-input").fill("the");
    await panel.getByRole("button", { name: "Search", exact: true }).click();

    await expect(page.getByTestId("search-results")).toBeVisible({ timeout: 15000 });
    // Zero groups is a legitimate answer on an empty workspace; what must never
    // happen is one blended list, so every group that renders carries its kind.
    for (const group of await page.getByTestId("search-group").all()) {
      await expect(group).toHaveAttribute("data-kind", /terms|precedent|content|profiles/);
    }
  });

  test("Focus walks from the project map to a block's page", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context/explorer?project=${projectId}&view=focus`);

    // No node: the project map is the page. It groups the files by the first
    // axis that splits them, and a project of one file splits on none, so the
    // map holds a tile per file and a tap opens that file's page.
    const tile = page.getByTestId("map-tile").filter({ hasText: "about-us.html" });
    await expect(tile).toBeVisible({ timeout: 15000 });
    await tile.click();
    await expect(page).toHaveURL(/node=document/, { timeout: 10000 });

    // A file's page lists its blocks.

    const row = page.locator('[data-relation="holds"] [data-testid="shelf-row"]').first();
    await expect(row).toBeVisible({ timeout: 15000 });
    await row.click();
    await expect(page).toHaveURL(/node=block/, { timeout: 10000 });

    // The block's page: its card, its shelves, the map docked with its place outlined.
    await expect(page.getByTestId("node-card")).toBeVisible({ timeout: 15000 });
    for (const relation of ["uses_term", "same_document", "sits_at"]) {
      await expect(page.locator(`[data-relation="${relation}"]`)).toBeVisible();
    }
    await expect(page.getByText("More like this")).toBeVisible();
    await expect(page.locator('[data-testid="map-tile"][aria-current="location"]')).toBeVisible();

    // The trail climbs back to the file.
    await page.getByRole("navigation", { name: "Trail" }).getByText("about-us.html").click();
    await expect(page).toHaveURL(/node=document/, { timeout: 10000 });
  });
});
