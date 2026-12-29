import * as fs from "fs";
import * as path from "path";
import { fileURLToPath } from "url";
import { test, expect, type Page } from "./helpers/test";
import {
  authenticate,
  getOrCreateWorkspace,
  createEditorProject,
  deleteAllEditorProjects,
  waitForServer,
} from "./helpers/api-client";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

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

interface ServedBlock {
  id: string;
  source?: string;
  targets?: Record<string, { text?: string; status?: string }>;
  target_revisions?: Record<string, string>;
}

/** The file's blocks as the server serves them. */
async function servedBlocks(): Promise<ServedBlock[]> {
  const resp = await fetch(
    `${BASE_URL}/api/v1/${wsSlug}/${projectId}/blocks/main?item=${encodeURIComponent(FILE_NAME)}`,
    { headers: { Authorization: `Bearer ${token}` } },
  );
  expect(resp.ok).toBe(true);
  return resp.json();
}

let token: string;
let wsSlug: string;
let projectId: string;

const FILE_NAME = "app-strings.json";
const BOGUS_FILE = "notes.xyz";
const FRENCH_TEXT = "Tableau de bord Acme";

/**
 * The launch smoke test (#867, epic 006 task 4c): ONE linear editor
 * happy path against the real Docker stack —
 *
 *   upload (incl. a bogus-extension file → per-file skip message, task 5)
 *   → the upload's run drafts the file → open the editor → edit a draft
 *   → approve it (review button, tasks 1-3)
 *   → RELOAD → review state persisted per locale → download the translated file.
 *
 * Flake hardening: single worker, web-first assertions only (no fixed
 * sleeps), and the approve step waits for the decision's change set to be
 * answered before reloading, so the persistence assertion can never race the
 * write. The save and the decision are change sets on the stream's changes
 * route, each naming the revision the editor showed.
 */
test.describe("Editor happy path", () => {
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

    const proj = await createEditorProject(token, wsSlug, "Editor Happy Path", "en", ["fr", "de"]);
    projectId = proj.id;
  });

  test("upload → draft → edit → approve → reload persists review → download", async ({ page }) => {
    // The full loop crosses upload, editor, review round-trip, and download;
    // give it headroom over the default 60s without ever sleeping.
    test.setTimeout(120_000);

    await injectAuthCookie(page, token);

    // ── 1. Upload a good JSON file + a bogus-extension file via the UI ──────
    // The list of documents takes them, from its button or from a drop.
    await page.goto(`/${wsSlug}/content?project=${projectId}`);
    await expect(page.locator('[data-slot="documents"]')).toBeVisible({ timeout: 15000 });

    const seedFile = path.resolve(__dirname, "../../../e2e/shared/seed-files", FILE_NAME);
    await page.locator('input[type="file"]').setInputFiles([
      {
        name: FILE_NAME,
        mimeType: "application/json",
        buffer: fs.readFileSync(seedFile),
      },
      {
        name: BOGUS_FILE,
        mimeType: "application/octet-stream",
        buffer: Buffer.from("not a localizable format"),
      },
    ]);

    // Task 5: the server names the skipped file and why; the UI surfaces it.
    const skippedAlert = page.getByTestId("upload-skipped-alert");
    await expect(skippedAlert).toBeVisible({ timeout: 15000 });
    await expect(skippedAlert).toContainText(BOGUS_FILE);
    await expect(skippedAlert).toContainText("unsupported file type");

    // The JSON imported; the bogus file did not become a project item.
    await expect(page.locator(`[data-document="${FILE_NAME}"]`)).toBeVisible({ timeout: 15000 });
    await expect(page.locator(`[data-document="${BOGUS_FILE}"]`)).toHaveCount(0);

    // The upload starts a run, which drafts every text in both languages.
    const languages = ["fr", "de"];
    await expect
      .poll(
        async () => {
          const blocks = await servedBlocks();
          return (
            blocks.length > 0 && blocks.every((b) => languages.every((l) => b.targets?.[l]?.text))
          );
        },
        { timeout: 60_000 },
      )
      .toBe(true);
    const drafted = await servedBlocks();

    // ── 2. Open the editor (Visual view is the default) ─────────────────────
    // A document's menu opens the preview, and the editor is a click from
    // there. Navigating straight to the translate URL skips the preview, which
    // is why the routing and layout specs never touch it.
    await page
      .locator(`[data-document="${FILE_NAME}"]`)
      .locator('[data-slot="document-actions"]')
      .click();
    await page.getByRole("menuitem", { name: "Preview" }).click();
    await page.getByTestId("file-preview-translate").click();
    await expect(page.getByTestId("view-switcher")).toBeVisible({ timeout: 30000 });
    await expect(page.getByTestId("visual-editor-card")).toBeVisible({ timeout: 30000 });

    // ── 3. Replace the draft of the first block (locale fr = default) ───────
    await page.getByTestId("edit-btn").click();
    const targetEditor = page.getByTestId("unified-target-editor");
    await expect(targetEditor).toBeVisible();
    const editable = targetEditor.locator('[contenteditable="true"]');
    await editable.click();
    await expect(editable).toBeFocused();
    await editable.press("ControlOrMeta+a");
    await editable.pressSequentially(FRENCH_TEXT);
    // The typed text must be in the editor document before saving.
    await expect(editable).toHaveText(FRENCH_TEXT);

    // Saving sends a change set on the revision the editor showed, persists
    // the target and auto-advances to the next block.
    const savedTarget = page.waitForResponse(
      (r) => r.url().endsWith("/streams/main/changes") && r.request().method() === "POST" && r.ok(),
    );
    await page.getByTestId("unified-save").click();
    const saveRequest = (await savedTarget).request().postDataJSON() as {
      ops: { op: string; at: { doc: string; block: string; edition?: string }; if_match: string }[];
    };
    const [save] = saveRequest.ops;
    expect(save).toMatchObject({ op: "set_content", at: { doc: FILE_NAME, edition: "fr" } });
    const draft = drafted.find((b) => b.id === save.at.block);
    expect(draft?.target_revisions?.fr).toMatch(/^r:/);
    expect(save.if_match).toBe(draft?.target_revisions?.fr);

    // ── 4. Approve the edited block (review button, per-locale status) ──────
    // Save advanced the card to block 2 — step back to the block we edited.
    await page.getByTestId("prev-block-btn").click();
    await expect(page.getByTestId("target-display")).toContainText(FRENCH_TEXT);

    // Approve/Reject live in the card's Review mode (Translate|Enrich|Review).
    await page.getByRole("tab", { name: "Review" }).click();
    const reviewed = page.waitForResponse(
      (r) => r.url().endsWith("/streams/main/changes") && r.request().method() === "POST" && r.ok(),
    );
    await page.getByTestId("approve-btn").click();
    const decision = (await reviewed).request().postDataJSON() as {
      ops: { op: string; outcome?: string }[];
    };
    expect(decision.ops[0]).toMatchObject({ op: "decide", outcome: "establish" });
    await expect(page.getByTestId("progress-text")).toContainText("1 approved");

    // ── 5. RELOAD — the review decision must survive a full page reload ─────
    await page.reload();
    await expect(page.getByTestId("view-switcher")).toBeVisible({ timeout: 30000 });
    await expect(page.getByTestId("visual-editor-card")).toBeVisible({ timeout: 30000 });

    // Server returned per-locale Edition.Status for fr: the progress breakdown
    // counts it and the (still-selected-first) block's card shows the badge.
    await expect(page.getByTestId("progress-text")).toContainText("1 approved");
    await expect(page.getByTestId("target-display")).toContainText(FRENCH_TEXT);
    await expect(
      page.getByTestId("visual-editor-card").getByText("Approved", { exact: true }),
    ).toBeVisible();

    // ── 6. Download ──────────────────────────────────────────────────────────
    // The server keeps no file, so the person gives the original again. The
    // approved text is written into it, and the drafts stay out.
    const before = (await servedBlocks()).find((b) => b.targets?.fr?.text === FRENCH_TEXT);
    await page.getByRole("button", { name: "Download translation" }).click();
    await expect(page.getByText(/^1 of \d+ blocks translated$/)).toBeVisible();
    const downloading = page.waitForEvent("download");
    await page.locator('[data-slot="original-file"]').setInputFiles(seedFile);
    const download = await downloading;
    expect(download.suggestedFilename()).toBe("app-strings.fr.json");
    const original = fs.readFileSync(seedFile, "utf8");
    expect(before?.source).toBeTruthy();
    expect(fs.readFileSync(await download.path(), "utf8")).toBe(
      original.replace(JSON.stringify(before?.source), JSON.stringify(FRENCH_TEXT)),
    );
    await page.getByRole("button", { name: "Done" }).click();

    // The served block carries the edited fr target with per-locale established
    // status, and the OTHER target locale (de) is untouched by the fr review
    // (task 3).
    const edited = (await servedBlocks()).find((b) => b.targets?.fr?.text === FRENCH_TEXT);
    expect(edited, "the edited block must be in the merged payload").toBeTruthy();
    expect(edited?.targets?.fr?.status).toBe("established");
    // Task 3 is that review status is per locale: approving fr must not carry
    // over to de, which the run drafted.
    expect(edited?.targets?.de?.status).toBe("draft");
  });
});
