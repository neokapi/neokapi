import { test, expect } from "../fixtures/test";
import type { BowrainAPI, ChangeSetImpactInfo } from "../helpers/api-client";

/**
 * The governance journey against the real stack: propose → reach → trial →
 * approve → merge, on content a real upload produced.
 *
 * Nothing here is seeded past the API. A file is uploaded and parsed into real
 * blocks, a concept is curated the ordinary way, and the ban travels the only
 * road a governed change has — a reviewed change-set. What Reach and Trial say
 * is then read back from the same endpoints the panels read.
 */

const TERM = "utilise";
const SUCCESSOR = "use";

/** Two sentences carrying the term, and one that does not. */
const CONTENT = JSON.stringify(
  {
    intro: `You can ${TERM} the API to fetch a quote.`,
    pricing: `Teams that ${TERM} the batch endpoint pay less.`,
    footer: "All prices exclude tax.",
  },
  null,
  2,
);

/**
 * The blast radius is walked when it is asked for, but the blocks it walks
 * arrive through the upload pipeline, so the first read can land before the
 * parse has stored anything. Poll until the walk has content to see.
 */
async function blastRadiusOverContent(
  api: BowrainAPI,
  wsSlug: string,
  changesetId: string,
): Promise<ChangeSetImpactInfo> {
  let impact: ChangeSetImpactInfo | undefined;
  await expect
    .poll(
      async () => {
        impact = await api.changesetBlastRadius(wsSlug, changesetId, true);
        return impact.total_blocks;
      },
      { timeout: 60_000, intervals: [1_000] },
    )
    .toBeGreaterThan(0);
  return impact!;
}

test.describe("Governance chrome", () => {
  let wsSlug: string;
  let projectId: string;
  let conceptId: string;
  let successorId: string;

  test.beforeAll(async ({ api }) => {
    const suffix = Date.now().toString(36);
    const ws = await api.getOrCreateWorkspace("E2E Chrome", `e2e-chrome-${suffix}`);
    wsSlug = ws.slug;

    const project = await api.createProject(wsSlug, "Pricing Site", "en", ["nb"]);
    projectId = project.id;
    // A new project drafts what arrives. This one waits, so that what the walk
    // counts does not depend on how far a run has come.
    await api.setConvergePolicy(wsSlug, projectId, "manual");
    // Real content through the real parse — the walk has nothing to see
    // otherwise, and a blast radius over nothing proves nothing.
    await api.uploadFile(wsSlug, projectId, "pricing.json", CONTENT);

    // Two concepts: the one to ban, and the one it should give way to. The
    // successor is what turns the ban from an annotation into an instruction to
    // rewrite the source, which is the distinction Reach exists to price.
    const banned = await api.addConcept(wsSlug, {
      domain: "product",
      definition: "A word we no longer write.",
      terms: [{ text: TERM, locale: "en", status: "admitted" }],
    });
    conceptId = banned.id;
    const successor = await api.addConcept(wsSlug, {
      domain: "product",
      definition: "What we write instead.",
      terms: [{ text: SUCCESSOR, locale: "en", status: "admitted" }],
    });
    successorId = successor.id;
  });

  test("a term ban is proposed, priced, tried, approved, and merged", async ({ api }) => {
    // ── Propose ──────────────────────────────────────────────────────────
    const cs = await api.createChangeset(wsSlug, `Retire "${TERM}"`, "It reads as jargon.");
    expect(cs.status).toBe("draft");

    // The ban itself, plus the guidance that names its successor.
    await api.addChangesetOp(wsSlug, cs.id, "term.status", {
      concept_id: conceptId,
      locale: "en",
      text: TERM,
      from: "admitted",
      to: "forbidden",
    });
    await api.addChangesetOp(wsSlug, cs.id, "relation.add", {
      relation: {
        id: `r-${cs.id}`,
        source_id: conceptId,
        target_id: successorId,
        relation_type: "USE_INSTEAD",
      },
    });

    // ── Reach ────────────────────────────────────────────────────────────
    const impact = await blastRadiusOverContent(api, wsSlug, cs.id);
    expect(impact.affected_blocks, "the two blocks carrying the term").toBe(2);
    expect(impact.new_violations).toBe(2);

    const reach = impact.reach;
    expect(reach, "the blast radius carries the cost split").toBeTruthy();
    expect(
      reach!.transform.blocks,
      "a ban that names a successor is an instruction to rewrite the source",
    ).toBe(2);
    expect(reach!.annotate.blocks, "and nothing here is merely flagged").toBe(0);
    expect(reach!.transform.blocks + reach!.annotate.blocks).toBe(impact.affected_blocks);
    expect(reach!.transform.projects).toBe(1);
    expect(reach!.transform_projects.map((p) => p.project_id)).toEqual([projectId]);
    // The project waits, so nothing is translated and nothing is invalidated.
    expect(reach!.transform.targets).toBe(0);
    expect(reach!.transform.collections).toBeGreaterThan(0);

    // ── Trial ────────────────────────────────────────────────────────────
    // The findings diff names the rule, not just a count. It answers before a
    // pilot exists, so a reviewer can look before binding anything.
    const trial = await api.trialFindings(wsSlug, cs.id, projectId, "main");
    expect(trial.stream).toBe("main");
    expect(trial.changed_blocks).toBe(2);
    expect(trial.raised_total).toBe(2);
    expect(trial.cleared_total).toBe(0);
    expect(trial.raised.map((f) => f.rule)).toEqual([TERM, TERM]);
    expect(trial.raised[0].kind).toBe("term");
    expect(trial.raised[0].replacement).toBe(SUCCESSOR);
    expect(trial.terms_computed, "the terms half is applied for the report").toBe(true);

    // Binding a pilot must not change what the workspace's own checks see: the
    // shadow belongs to its stream. The trial on main reads the same after.
    await api.startPilot(wsSlug, cs.id, projectId, "main");
    const afterPilot = await api.trialFindings(wsSlug, cs.id, projectId, "main");
    expect(afterPilot.raised_total).toBe(trial.raised_total);

    // ── Send ─────────────────────────────────────────────────────────────
    const detail = await api.getChangeset(wsSlug, cs.id);
    expect(detail.governed, "a forbidden transition is governed").toBe(true);
    expect(
      detail.solo_review,
      "the only member holding manage_voice is the author, so nobody else approves it",
    ).toBe(true);

    const submitted = await api.submitChangeset(wsSlug, cs.id);
    expect(submitted.status, "the owner decides alone by sending it").toBe("merged");

    // ── The ledger ───────────────────────────────────────────────────────
    const final = await api.getChangeset(wsSlug, cs.id);
    expect(final.status).toBe("merged");
    expect(final.merged_at).toBeTruthy();
    expect(final.reviews?.[0]?.verdict).toBe("approve");
    expect(final.reviews?.[0]?.basis).toBe("solo_owner");

    // And the decision reached the feed, which is the readable half of the
    // ledger the audit chain also carries.
    await expect
      .poll(
        async () => {
          const entries = await api.listFeed(wsSlug, "change_set");
          return entries.some((e) => e.state === "merged" && e.link.id === cs.id);
        },
        { timeout: 30_000, intervals: [1_000] },
      )
      .toBe(true);
  });

  test("Review says what a change does and which text it affects", async ({
    api,
    authenticatedPage: page,
  }) => {
    const cs = await api.createChangeset(wsSlug, `Soften "${TERM}" again`, "A second proposal.");
    await api.addChangesetOp(wsSlug, cs.id, "term.status", {
      concept_id: conceptId,
      locale: "en",
      text: TERM,
      from: "forbidden",
      to: "admitted",
    });
    await blastRadiusOverContent(api, wsSlug, cs.id);

    await page.goto(`/${wsSlug}/review?item=change:${cs.id}`);
    const change = page.locator('[data-slot="review-change"]');
    await expect(change.getByRole("heading", { name: "What it changes" })).toBeVisible({
      timeout: 30_000,
    });
    await expect(change.locator('[data-slot="review-change-line"]')).toContainText(TERM);

    // The affected text is shown in its document, with where it stands among
    // the others.
    await expect(change.getByRole("heading", { name: "Where it applies" })).toBeVisible();
    const look = change.getByRole("button", { name: "Find the blocks it affects" });
    if (await look.isVisible()) await look.click();
    await expect(change.locator("[data-passage-place]")).toContainText(TERM, { timeout: 30_000 });
    await expect(change.getByRole("status").filter({ hasText: "1 of 2" })).toBeVisible();
  });

  test("an owner who works alone decides an edit of a term by sending it", async ({
    api,
    authenticatedPage: page,
  }) => {
    const word = "leverage";
    const { id } = await api.addConcept(wsSlug, {
      domain: "product",
      definition: "A word we may stop writing.",
      terms: [{ text: word, locale: "en", status: "admitted" }],
    });
    await page.goto(`/${wsSlug}/context/terms/${id}`);
    const title = page.getByRole("heading", { level: 2, name: word });
    await expect(title).toContainText("Admitted");

    await page.getByRole("button", { name: "Edit" }).click();
    await page.getByRole("combobox", { name: `Status for ${word}` }).click();
    await page.getByRole("option", { name: "Forbidden" }).click();
    const sent = page.waitForResponse((r) => r.url().endsWith("/submit") && r.ok());
    await page.getByRole("button", { name: "Send for review" }).click();
    const changesetId = new URL((await sent).url()).pathname.split("/").at(-2)!;

    // Nobody else may approve it, so the term changes where the owner reads it.
    await expect(title).toContainText("Forbidden");
    expect(new URL(page.url()).pathname).toBe(`/${wsSlug}/context/terms/${id}`);

    // The ledger holds who decided it, and on what ground.
    const detail = await api.getChangeset(wsSlug, changesetId);
    expect(detail.status).toBe("merged");
    expect(detail.governed).toBe(true);
    expect(detail.reviews).toHaveLength(1);
    expect(detail.reviews![0]).toMatchObject({
      reviewer: detail.created_by,
      verdict: "approve",
      basis: "solo_owner",
    });
  });

  test("an edit another member may approve goes from the term to its change in Review", async ({
    api,
    apiFor,
    newPerson,
    authenticatedPage: page,
  }) => {
    const invite = await api.createInvite(wsSlug, "admin");
    await apiFor(await newPerson()).acceptInvite(invite.code);

    await page.goto(`/${wsSlug}/context/terms/${conceptId}`);
    await page.getByRole("button", { name: "Edit" }).click({ timeout: 30_000 });
    await page.getByRole("combobox", { name: `Status for ${TERM}` }).click();
    await page.getByRole("option", { name: "Admitted" }).click();

    // The server refuses the edit as governed, and the page offers the review.
    await page.getByRole("button", { name: "Send for review" }).click();
    await page.waitForURL(/\/review\?.*item=change/);
    const changesetId = new URL(page.url()).searchParams.get("item")!.replace("change:", "");
    const detail = await api.getChangeset(wsSlug, changesetId);
    expect(detail.status).toBe("in_review");
    expect(detail.governed).toBe(true);
    expect(detail.solo_review).toBe(false);
    expect(detail.reviews ?? []).toHaveLength(0);

    // The counts are stored when the change is submitted. The affected text is
    // measured when a reviewer asks for it.
    await expect
      .poll(async () => (await api.changesetBlastRadius(wsSlug, changesetId)).stored, {
        timeout: 30_000,
      })
      .toBe(true);
    await page.reload();
    await expect(page.locator("[data-passage-place]")).toContainText(TERM, { timeout: 30_000 });
  });
});
