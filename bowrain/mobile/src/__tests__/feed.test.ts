import type { FeedEntry } from "@neokapi/bowrain-client";

import {
  actorLabel,
  actorName,
  ageLabel,
  authorByline,
  authorOf,
  countLabel,
  dayLabel,
  deckLocaleOf,
  entryMeta,
  entrySentence,
  entryTitle,
  foldedSentence,
  proposedByline,
} from "../lib/feed";

function entry(over: Partial<FeedEntry>): FeedEntry {
  return {
    id: "a1",
    kind: "push",
    at: "2026-11-14T09:10:00Z",
    actor: { id: "u1", kind: "person", name: "Ada" },
    counts: {},
    link: { screen: "stream" },
    ...over,
  };
}

describe("who proposed what an entry approved", () => {
  const by = (...proposed_by: NonNullable<FeedEntry["proposed_by"]>) =>
    proposedByline(entry({ kind: "context_change", proposed_by }), "en");
  it("names them, and the reader as you", () => {
    expect(by()).toBeUndefined();
    expect(by({ id: "u2", name: "Bo" })).toBe("Proposed by Bo");
    expect(by({ id: "u2", name: "Bo", viewer: true })).toBe("Proposed by you");
    expect(by({ id: "u2", name: "Bo", viewer: true }, { id: "u3", name: "Cy" })).toBe(
      "Proposed by Bo and Cy",
    );
  });
  it("says that the owner approved their own work alone", () => {
    const alone = entry({ kind: "change_set", state: "approved", approved_alone: true });
    expect(proposedByline(alone, "en")).toBe("Approved alone, as the only reviewer");
  });
});

describe("feed card sentences", () => {
  it("says what the actor did, with language names", () => {
    expect(
      entrySentence(
        entry({
          kind: "recipe_change",
          diff: { targets: { before: ["nb"], after: ["nb", "ja", "ko"] } },
          counts: { targets_added: 2 },
        }),
        "en",
      ),
    ).toBe("Ada added Japanese and Korean");
    expect(
      entrySentence(
        entry({
          kind: "context_change",
          actor: { id: "u1", kind: "agent", name: "claude-code" },
          counts: { term_rule: 6, add: 6 },
        }),
        "en",
      ),
    ).toBe("claude-code proposed 6 term rules");
    const context = (counts: Record<string, number>) =>
      entrySentence(entry({ kind: "context_change", counts }), "en");
    expect(context({ term_rule: 1, propose: 1 })).toBe("Ada proposed 1 term rule");
    expect(context({ term_rule: 3, keep: 1, propose: 2 })).toBe("Ada kept 1 term rule");
    expect(context({ term_rule: 1, renamed: 1 })).toBe("Ada changed the context");
    expect(countLabel({ key: "propose", n: 2 }, "en")).toBe("2 waiting for review");
    expect(
      entrySentence(
        entry({
          kind: "convergence_activity",
          state: "converged",
          locales: ["nb", "de", "fr"],
          counts: { produced: 40 },
        }),
        "en",
      ),
    ).toBe("Ada drafted 40 translations in 3 languages");
    expect(
      entrySentence(
        entry({
          kind: "review_summary",
          locales: ["nb"],
          counts: { approved: 120, bulk_approved: 1000, rejected: 14 },
        }),
        "en",
      ),
    ).toBe("Ada reviewed 1,134 translations in Norwegian Bokmål");
    expect(
      entrySentence(
        entry({
          kind: "review_summary",
          locales: ["en"],
          counts: { source_accepted: 2, source_declined: 1 },
        }),
        "en",
      ),
    ).toBe("Ada accepted 2 source approvals and declined 1 source approval in English");
    expect(
      entrySentence(entry({ kind: "change_set", state: "merged", name: "Checkout terms" }), "en"),
    ).toBe("Ada merged Checkout terms");
  });

  it("says a push that stored nothing sent source approvals for review", () => {
    expect(entrySentence(entry({ counts: { source_proposed: 2 } }), "en")).toBe(
      "Ada sent 2 source approvals for review",
    );
    expect(entrySentence(entry({ counts: {} }), "en")).toBe("Ada synced the repository");
  });

  it("words a parked run from why it stopped", () => {
    const parked = (stall_reason?: string) =>
      entrySentence(
        entry({
          kind: "convergence_activity",
          state: "parked",
          stall_reason,
          locales: ["nb"],
          counts: { produced: 34231 },
        }),
        "en",
      );
    expect(parked()).toBe("Ada drafted 34,231 translations in Norwegian Bokmål for review");
    expect(parked("no_progress")).toBe(
      "Ada drafted 34,231 translations in Norwegian Bokmål for review",
    );
    expect(parked("needs_credits")).toBe("Ada stopped because the workspace is out of AI credits");
    expect(parked("checks_failing")).toBe(
      "Ada drafted 34,231 translations in Norwegian Bokmål, and some fail checks",
    );
    expect(parked("quota_exceeded")).toBe(
      "Ada stopped because the workspace reached its monthly AI usage limit",
    );
    expect(parked("provider_quota")).toBe("Ada stopped because the AI provider's quota ran out");
    expect(parked("needs_ai_key")).toBe(
      "Ada stopped because the workspace's AI provider refused the request",
    );
    expect(parked("no_target_locales")).toBe(
      "Ada stopped because the project has no target languages",
    );
    expect(parked("needs_person")).toBe("Ada left some files for a person to translate");
    expect(parked("ai_unavailable")).toBe("Ada stopped because the AI service is unavailable");
    expect(parked("something_new")).toBe("Ada stopped before finishing");
  });

  it("names the reader's own entries in the second person", () => {
    const own = entry({
      actor: { id: "u1", kind: "person", name: "Ada", viewer: true },
      counts: { blocks: 12 },
      stream: "main",
    });
    expect(actorName(own)).toBe("You");
    expect(entrySentence(own, "en")).toBe("You pushed 12 texts to main");
    expect(entryMeta(own, "en")).toMatch(/^You/);
    const waiting = entry({
      kind: "convergence_activity",
      actor: { id: "u1", kind: "person", name: "Ada", viewer: true },
      state: "parked",
      counts: { produced: 0 },
    });
    expect(entrySentence(waiting, "en")).toBe("You have translations waiting for review");
    expect(actorName(entry({ actor: { id: "u2", kind: "person", name: "Bo" } }))).toBe("Bo");
  });

  it("names the convergence loop as Bowrain", () => {
    expect(actorName(entry({ actor: { id: "", kind: "tool", name: "convergence" } }))).toBe(
      "Bowrain",
    );
  });

  it("names the member an agent worked for as the author, and the agent as co-author", () => {
    const agent = entry({
      actor: { id: "agent/claude", kind: "agent", name: "Claude" },
      on_behalf_of: { id: "u2", name: "Bea" },
    });
    expect(actorName(agent)).toBe("Bea");
    expect(actorLabel(agent)).toBe("Bea");
    expect(authorOf(agent)).toMatchObject({ id: "u2", kind: "person", name: "Bea" });
    expect(authorByline(agent)).toBe("Co-authored by Claude");

    const mine = entry({
      actor: { id: "agent/claude", kind: "agent", name: "Claude" },
      on_behalf_of: { id: "u1", name: "Ada", viewer: true },
    });
    expect(actorName(mine)).toBe("You");

    const unnamed = entry({
      actor: { id: "agent/x", kind: "agent" },
      on_behalf_of: { id: "u2", name: "Bea" },
    });
    expect(authorByline(unnamed)).toBe("Co-authored by an agent");
  });

  it("keeps a tool as the actor, run for its member", () => {
    const tool = entry({
      actor: { id: "u1", kind: "tool", name: "dogfood-sync" },
      on_behalf_of: { id: "u1", name: "Asgeir" },
    });
    expect(authorByline(tool)).toBe("for Asgeir");
    expect(authorOf(tool).kind).toBe("tool");
  });

  it("names a tool by its name in words, apart from the member who issued it", () => {
    const tool = entry({
      actor: { id: "u1", kind: "tool", name: "dogfood-sync" },
      on_behalf_of: { id: "u1", name: "Asgeir" },
    });
    expect(actorName(tool)).toBe("Dogfood sync");
  });

  it("names one collection and counts more", () => {
    const added = (n: number) =>
      entrySentence(
        entry({
          kind: "recipe_change",
          diff: {
            collections: Array.from({ length: n }, (_, i) => ({
              name: `c${i}`,
              change: "added",
              after: {},
            })),
          },
        }),
        "en",
      );
    expect(added(1)).toBe("Ada added the c0 collection");
    expect(added(2)).toBe("Ada added 2 collections");
    expect(added(20)).toBe("Ada added 20 collections");
  });

  it("says how many times a folded card's actor acted", () => {
    const run = entry({ kind: "convergence_activity", counts: { produced: 3 } });
    expect(foldedSentence({ key: "k", entries: [run, run, run] }, "en")).toBe("Ada ran 3 times");
    const push = entry({ counts: { blocks: 600 } });
    expect(foldedSentence({ key: "k", entries: [push, push] }, "en")).toBe(
      "Ada pushed 2 times, 1,200 texts",
    );
  });

  it("says the last step of a change whose steps are one card", () => {
    const step = (state: string) => entry({ kind: "change_set", state });
    const steps = [step("merged"), step("approved"), step("submitted")];
    expect(foldedSentence({ key: "k", entries: steps }, "en")).toBe(entrySentence(steps[0], "en"));
  });

  it("words a review of one kind with its verb, and in one sentence with its language", () => {
    const review = (counts: FeedEntry["counts"], text_count?: number) =>
      entrySentence(entry({ kind: "review_summary", locales: ["nb"], counts, text_count }), "en");
    expect(review({ approved: 3, bulk_approved: 2 })).toBe(
      "Ada approved 5 translations in Norwegian Bokmål",
    );
    expect(review({ rejected: 1 })).toBe("Ada rejected 1 translation in Norwegian Bokmål");
    expect(review({ edited: 2 })).toBe("Ada changed 2 texts in Norwegian Bokmål");
    expect(review({ edited: 1, approved: 1 }, 1)).toBe(
      "Ada reviewed 1 translation in Norwegian Bokmål",
    );
    expect(review({ approved: 2, source_accepted: 1 })).toBe(
      "Ada reviewed 2 translations and decided on 1 source approval in Norwegian Bokmål",
    );
  });

  it("selects on the reader where English verbs agree", () => {
    const mine = entry({
      kind: "convergence_activity",
      actor: { id: "u1", kind: "person", name: "Ada", viewer: true },
      state: "parked",
      stall_reason: "source_not_ready",
    });
    expect(entrySentence(mine, "en")).toBe("You are waiting for the source text to be reviewed");
    expect(entrySentence({ ...mine, actor: { id: "u2", kind: "person", name: "Bo" } }, "en")).toBe(
      "Bo is waiting for the source text to be reviewed",
    );
  });

  it("draws a server-sent name as text, never as a token", () => {
    expect(
      entrySentence(entry({ kind: "change_set", state: "merged", name: "{actor}" }), "en"),
    ).toBe("Ada merged {actor}");
    expect(entrySentence(entry({ counts: { blocks: 2 }, stream: "{count}" }), "en")).toBe(
      "Ada pushed 2 texts to {count}",
    );
  });

  it("states a compact age", () => {
    const now = new Date(2026, 10, 14, 15, 0);
    expect(ageLabel(new Date(now.getTime() - 2 * 3_600_000).toISOString(), "en", now)).toBe("2h");
  });
});

describe("feed rows", () => {
  it("names the kind and its object on the primary line", () => {
    expect(entryTitle(entry({ stream: "main" }), "en")).toBe("Push · main");
    expect(entryTitle(entry({ kind: "convergence_activity", state: "converged" }), "en")).toBe(
      "Run · converged",
    );
    expect(
      entryTitle(
        entry({ kind: "convergence_activity", state: "parked", stall_reason: "quota_exceeded" }),
        "en",
      ),
    ).toBe("Run · stopped");
    expect(
      entryTitle(
        entry({ kind: "convergence_activity", state: "parked", stall_reason: "needs_person" }),
        "en",
      ),
    ).toBe("Run · needs a person");
    expect(entryTitle(entry({ kind: "convergence_activity", state: "parked" }), "en")).toBe(
      "Run · waiting for review",
    );
    expect(entryTitle(entry({ kind: "review_summary", locales: ["fr"] }), "en")).toBe(
      "Review · French",
    );
    expect(
      entryTitle(
        entry({ kind: "coverage_milestone", locales: ["fr"], counts: { percent: 90 } }),
        "en",
      ),
    ).toBe("French · 90%");
  });

  it("keeps the meta line to the actor, one count and the time", () => {
    const meta = entryMeta(entry({ counts: { files: 3, blocks: 40 } }), "en");
    const parts = meta.split(" · ");
    expect(parts).toHaveLength(3);
    expect(parts.slice(0, 2)).toEqual(["Ada", "40 blocks"]);
    expect(
      entryMeta(entry({ kind: "context_change", counts: { term_rule: 1, add: 1 } }), "en"),
    ).toContain("1 term rule");
  });

  it("opens the review deck for a review summary and a milestone", () => {
    expect(deckLocaleOf(entry({ link: { screen: "review_deck", locale: "nb" } }))).toBe("nb");
    expect(deckLocaleOf(entry({ link: { screen: "run", id: "r1" } }))).toBeUndefined();
  });

  it("heads days as Today, Yesterday, then the date", () => {
    expect(dayLabel(0, new Date(), "en")).toBe("Today");
    expect(dayLabel(1, new Date(), "en")).toBe("Yesterday");
    expect(dayLabel(5, new Date(2026, 10, 9), "en")).toContain("November");
  });
});
