import { describe, expect, it } from "vite-plus/test";
import { render } from "@testing-library/react";
import type { FeedEntry } from "@neokapi/bowrain-client";

import { FeedCard } from "../project-feed/FeedCard";
import { entrySentence, suggestedByLine } from "../project-feed/labels";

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

describe("feed sentences", () => {
  it("draws the actor node inside the sentence", () => {
    const { container } = render(
      <p>{entrySentence(entry({ counts: { blocks: 40 }, stream: "main" }), "en", <b>Ada</b>)}</p>,
    );
    expect(container.innerHTML).toBe("<p><b>Ada</b> pushed 40 blocks</p>");
  });

  it("draws a server-sent name as text, never as the actor's token", () => {
    const { container } = render(
      <p>
        {entrySentence(
          entry({ kind: "change_set", state: "merged", name: "{actor}" }),
          "en",
          <b>Ada</b>,
        )}
      </p>,
    );
    expect(container.innerHTML).toBe("<p><b>Ada</b> put “{actor}” into effect</p>");
    expect(container.querySelectorAll("b")).toHaveLength(1);
  });

  it("is a string when no actor node is given, for a label", () => {
    expect(
      entrySentence(
        entry({ kind: "review_summary", locales: ["nb"], counts: { rejected: 2 } }),
        "en",
      ),
    ).toBe("Ada rejected 2 translations in Norwegian Bokmål");
  });

  it("words a run beside the files of a first import by what it drafted", () => {
    const said = (over: Partial<FeedEntry>) =>
      entrySentence(
        entry({
          kind: "convergence_activity",
          state: "parked",
          stall_reason: "first_import",
          ...over,
        }),
        "en",
      );
    expect(said({ locales: ["fr", "de"], counts: { produced: 6 } })).toBe(
      "Ada drafted 6 translations in 2 languages",
    );
    expect(said({})).toBe("Ada left out the files of the first import");
  });

  it("calls a test language that, as the sentence needs it", () => {
    const said = (over: Partial<FeedEntry>) => entrySentence(entry(over), "en");
    expect(said({ kind: "review_summary", locales: ["qps"], counts: { approved: 2 } })).toBe(
      "Ada approved 2 translations in a test language",
    );
    expect(said({ kind: "convergence_activity", locales: ["qps"], counts: { produced: 1 } })).toBe(
      "Ada drafted 1 translation in a test language",
    );
    expect(
      said({ kind: "recipe_change", diff: { targets: { before: [], after: ["fr", "qps"] } } }),
    ).toBe("Ada added French and a test language");
    expect(said({ kind: "coverage_milestone", locales: ["qps"], counts: { percent: 90 } })).toBe(
      "Test language reached 90%",
    );
  });

  it("says what a context change put in force and what it suggested", () => {
    const said = (counts: Record<string, number>) =>
      entrySentence(entry({ kind: "context_change", counts }), "en");
    expect(said({ term_rule: 1, propose: 1 })).toBe("Ada suggested 1 term rule");
    expect(said({ term_rule: 1, keep: 1 })).toBe("Ada kept 1 term rule");
    expect(said({ term_rule: 3, keep: 1, propose: 2 })).toBe("Ada kept 1 term rule");
    expect(said({ term_rule: 1, attest: 1 })).toBe("Ada reviewed 1 term rule");
    expect(said({ term_rule: 1, renamed: 1 })).toBe("Ada changed the context");
  });

  it("says every step of a suggested change in plain words", () => {
    const said = (state: string, name?: string) =>
      entrySentence(entry({ kind: "change_set", state, name }), "en");
    expect(said("submitted")).toBe("Ada suggested a change");
    expect(said("created", "Checkout")).toBe("Ada suggested “Checkout”");
    expect(said("approved")).toBe("Ada approved a change");
    expect(said("rejected")).toBe("Ada rejected a change");
    expect(said("merged")).toBe("Ada put a change into effect");
    expect(said("abandoned")).toBe("Ada withdrew a change");
    expect(said("returned")).toBe("A change waits for approval again");
  });

  it("names who suggested what the actor approved", () => {
    const by = (...proposed_by: FeedEntry["proposed_by"] & object) =>
      suggestedByLine(entry({ kind: "context_change", proposed_by }), "en");
    expect(by()).toBeUndefined();
    expect(by({ id: "u2", name: "Bo" })).toBe("Suggested by Bo");
    expect(by({ id: "u2", name: "Bo", viewer: true })).toBe("Suggested by you");
    expect(by({ id: "u2", name: "Bo", viewer: true }, { id: "u3", name: "Cy" })).toBe(
      "Suggested by Bo and Cy",
    );
  });

  it("says that the owner approved their own work alone", () => {
    const alone = entry({ kind: "change_set", state: "approved", approved_alone: true });
    expect(suggestedByLine(alone, "en")).toBe("Approved alone, as the only reviewer");
  });

  it("says whose item was kept when no other person reviewed it", () => {
    const kept = (review_basis: FeedEntry["review_basis"]) =>
      suggestedByLine(entry({ kind: "context_change", review_basis }), "en");
    expect(kept("self_warned")).toBe("Written by the same person");
    expect(kept("unknown_author")).toBe("The author is not known");
  });
});

describe("a context change's card", () => {
  const card = (over: Partial<FeedEntry>) =>
    render(<FeedCard card={{ key: "c1", entries: [entry({ kind: "context_change", ...over })] }} />)
      .container.textContent;

  it("shows what waits beside what is in force", () => {
    expect(card({ counts: { term_rule: 3, keep: 1, propose: 2 } })).toContain(
      "2 waiting for review",
    );
    expect(card({ counts: { term_rule: 2, propose: 2 } })).not.toContain("waiting for review");
  });

  it("names who suggested it under an approval", () => {
    const proposed_by = [{ id: "u2", name: "Bo" }];
    expect(card({ counts: { term_rule: 1, keep: 1 }, proposed_by })).toContain("Suggested by Bo");
  });
});
