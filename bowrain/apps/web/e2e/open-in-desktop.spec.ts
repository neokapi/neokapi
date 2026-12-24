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

/**
 * Records the bowrain: links the page navigates to, and stops them before the
 * operating system is asked to open them. Call it before the click that opens
 * one. Returns a function that reads the links recorded so far.
 */
async function interceptDeepLinks(page: Page) {
  const links = await page.evaluateHandle(() => {
    const seen: string[] = [];
    window.navigation.addEventListener("navigate", (event) => {
      if (!event.destination.url.startsWith("bowrain:")) return;
      seen.push(event.destination.url);
      event.preventDefault();
    });
    return seen;
  });
  return () => links.evaluate((seen) => [...seen]);
}

let token: string;
let wsSlug: string;
let projectId: string;

test.describe("Open in Desktop", () => {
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

    // Create a project to open.
    const proj = await createEditorProject(token, wsSlug, "Desktop Test Project", "en", ["fr"]);
    await uploadSeedFiles(token, wsSlug, proj.id, ["about-us.html"]);
    projectId = proj.id;
  });

  test("shows Open in Desktop banner on project view", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/content?project=${projectId}`);

    // The "Open in Bowrain Desktop" banner should appear in server mode.
    await expect(page.getByTestId("open-in-desktop-banner")).toBeVisible({
      timeout: 10000,
    });
    await expect(page.getByTestId("open-in-desktop-btn")).toBeVisible();
  });

  test("generates correct deep link URL", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/content?project=${projectId}`);

    const btn = page.getByTestId("open-in-desktop-btn");
    await expect(btn).toBeVisible({ timeout: 10000 });

    // The link is in no attribute, so read it where the banner opens it.
    const openedLinks = await interceptDeepLinks(page);
    await btn.click();
    expect(await openedLinks()).toEqual([
      `bowrain:${new URL(BASE_URL).origin}/${wsSlug}/content?project=${projectId}`,
    ]);
  });

  test("dismiss banner persists across navigation", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/content?project=${projectId}`);

    // Banner should be visible.
    await expect(page.getByTestId("open-in-desktop-banner")).toBeVisible({
      timeout: 10000,
    });

    // Dismiss the banner.
    await page.getByTestId("dismiss-open-in-desktop").click();

    // Banner should disappear.
    await expect(page.getByTestId("open-in-desktop-banner")).not.toBeVisible();

    // Verify localStorage was set.
    const dismissed = await page.evaluate(() =>
      localStorage.getItem("bowrain-open-in-desktop-dismissed"),
    );
    expect(dismissed).toBe("true");

    // Navigate to the workspace and back — banner should stay dismissed.
    await page.goto(`/${wsSlug}`);
    await expect(page.getByText("Desktop Test Project").first()).toBeVisible({ timeout: 10000 });
    await page.goto(`/${wsSlug}/content?project=${projectId}`);
    await expect(page.locator('[data-slot="documents"]')).toBeVisible({ timeout: 10000 });

    // Banner should still be hidden.
    await expect(page.getByTestId("open-in-desktop-banner")).not.toBeVisible();
  });

  test("shows download fallback when app not installed", async ({ page }) => {
    await injectAuthCookie(page, token);

    // Clear any dismissed state and open the documents.
    await page.goto(`/${wsSlug}/content?project=${projectId}`);
    await page.evaluate(() => localStorage.removeItem("bowrain-open-in-desktop-dismissed"));
    await page.reload();

    await expect(page.getByTestId("open-in-desktop-btn")).toBeVisible({
      timeout: 10000,
    });

    // Stop the bowrain: link before the operating system sees it.
    const openedLinks = await interceptDeepLinks(page);

    await page.getByTestId("open-in-desktop-btn").click();
    expect(await openedLinks()).toHaveLength(1);

    // After ~1.5s without window blur, the fallback should appear.
    await expect(page.getByTestId("editor-desktop-not-found")).toBeVisible({
      timeout: 5000,
    });
    await expect(page.getByTestId("editor-desktop-download-link")).toBeVisible();
    await expect(page.getByTestId("editor-desktop-download-link")).toHaveAttribute(
      "href",
      "https://bowrain.dev/download",
    );
  });
});
