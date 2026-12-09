import { test, expect, type Page } from "@playwright/test";
import {
  authenticate,
  deleteAllEditorProjects,
  getOrCreateWorkspace,
  waitForServer,
} from "./helpers/api-client";

const BASE_URL = process.env.BOWRAIN_URL || "http://localhost:8080";
const API = `${BASE_URL}/api/v1`;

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

/**
 * The two blank-slate front doors, against the real stack: the workspace landing
 * and the Context hub's landing. Both are the first screen a new workspace ever
 * shows, and both must offer a way in rather than a description of one.
 *
 * The workspace here is its own, kept empty on purpose — the shared `acme`
 * workspace the other specs seed has projects and an approved voice profile, so
 * neither empty state would render there.
 */
test.describe("Blank-workspace onboarding", () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test.beforeAll(async () => {
    await waitForServer();
    token = await authenticate();
    const ws = await getOrCreateWorkspace(token, "Blank Inc.", "blank-onboarding");
    wsSlug = ws.slug;
    // Re-runs reuse the workspace; a project left behind would declare a point
    // and take both empty states off the screen.
    await deleteAllEditorProjects(token, wsSlug);
  });

  test("the workspace landing offers the assistant prompt", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}`);

    await expect(page.getByTestId("empty-projects")).toBeVisible({
      timeout: 15000,
    });
    const prompt = page.getByTestId("starter-prompt");
    await expect(prompt).toBeVisible();
    await expect(prompt).toContainText("Install the kapi skill");
    await expect(prompt).toContainText("the Blank Inc. workspace");
    // The web shell folds its own origin in, so the prompt is runnable as-is.
    await expect(prompt).toContainText(BASE_URL);
  });

  test("/context lands on Profiles and offers both onboarding lanes", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context`);

    await expect(page).toHaveURL(new RegExp(`/${wsSlug}/context/profiles`), { timeout: 15000 });

    const lanes = page.getByTestId("context-onboarding");
    await expect(lanes).toBeVisible({ timeout: 15000 });

    // Lane one: the user's own assistant, with the prompt to hand it.
    await expect(lanes).toContainText("Build your brand starter pack with your AI");
    const prompt = lanes.getByTestId("starter-prompt");
    await expect(prompt).toContainText("Install the kapi skill");
    await expect(prompt).toContainText("the Blank Inc. workspace");

    // Lane two: the hosted scan, which this stack runs.
    await expect(page.getByTestId("context-onboarding-scan")).toBeVisible();
  });

  test("the hosted lane opens the scan intake", async ({ page }) => {
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context/profiles`);

    await page.getByTestId("context-onboarding-scan-btn").click();

    await expect(page).toHaveURL(new RegExp(`/${wsSlug}/context/scan`), { timeout: 15000 });
  });

  test("the copy button puts the prompt on the clipboard", async ({ page, context }) => {
    await context.grantPermissions(["clipboard-read", "clipboard-write"]);
    await injectAuthCookie(page, token);
    await page.goto(`/${wsSlug}/context/profiles`);

    await expect(page.getByTestId("context-onboarding")).toBeVisible({
      timeout: 15000,
    });
    await page.getByTestId("copy-starter-prompt").click();

    const clipboard = await page.evaluate(() => navigator.clipboard.readText());
    expect(clipboard).toContain("Install the kapi skill");
    expect(clipboard).toContain("the Blank Inc. workspace");
  });
});

/**
 * A workspace with no project holds no log for a voice profile or a term to be
 * recorded in, so approving a hosted scan there creates the first project.
 * It runs in a workspace of its own, made fresh on each run, so the blank
 * workspace above stays blank.
 */
test.describe("Scan approval in an empty workspace", () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test("approving creates the first project and the candidates land", async ({ page }) => {
    // The scan crosses the worker and the demo provider; give it headroom
    // without sleeping.
    test.setTimeout(180_000);
    await waitForServer();
    const authToken = await authenticate();
    const ws = await getOrCreateWorkspace(authToken, "Fresh Scan Inc.", `fresh-scan-${Date.now()}`);

    await injectAuthCookie(page, authToken);
    await page.goto(`/${ws.slug}/context/scan`);
    await expect(page.getByTestId("context-scan-input")).toBeVisible({ timeout: 15000 });
    await page
      .getByTestId("context-scan-input")
      .fill(
        "We're building Harbour for teams that care about voice. " +
          "Harbour keeps your copy plain. With Harbour, we ship and we don't shout.",
      );
    await page.getByTestId("context-scan-start").click();
    await expect(page).toHaveURL(/\/context\/scan\/[^/]+$/, { timeout: 15000 });

    const review = page.getByTestId("context-scan-review");
    await expect(review).toBeVisible({ timeout: 90000 });
    await expect(page.getByTestId("context-scan-first-project")).toBeVisible();
    await expect(
      page.getByTestId("context-scan-term-row").filter({ hasText: "Harbour" }).first(),
    ).toBeVisible();

    const approved = page.waitForResponse(
      (r) => r.url().includes("/approve") && r.request().method() === "POST",
    );
    await page.getByTestId("context-scan-approve").click();
    const resp = await approved;
    expect(resp.status(), await resp.text()).toBe(200);
    const body = (await resp.json()) as { project_created?: { id: string; name: string } };
    expect(body.project_created?.name).toBe("Fresh Scan Inc.");
    await expect(page).toHaveURL(/\/context\/voice\/[^/]+$/, { timeout: 30000 });

    const projects = (await (
      await fetch(`${API}/${ws.slug}/projects`, {
        headers: { Authorization: `Bearer ${authToken}` },
      })
    ).json()) as Array<{ id: string }>;
    expect(projects.map((p) => p.id)).toEqual([body.project_created?.id]);

    const concepts = await fetch(`${API}/${ws.slug}/concepts`, {
      headers: { Authorization: `Bearer ${authToken}` },
    });
    expect(concepts.ok).toBe(true);
    expect(JSON.stringify(await concepts.json())).toContain("Harbour");
  });
});
