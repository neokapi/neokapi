import { describe, expect, it } from "vite-plus/test";
import { render } from "@testing-library/react";
import type { FeedEntry } from "@neokapi/bowrain-client";

import { FeedCard } from "../project-feed/FeedCard";
import { entrySentence, proposedByLine } from "../project-feed/labels";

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
    expect(container.innerHTML).toBe("<p><b>Ada</b> pushed 40 blocks to main</p>");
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
    expect(container.innerHTML).toBe("<p><b>Ada</b> merged {actor}</p>");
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

  it("says what a context change put in force and what it proposed", () => {
    const said = (counts: Record<string, number>) =>
      entrySentence(entry({ kind: "context_change", counts }), "en");
    expect(said({ term_rule: 1, propose: 1 })).toBe("Ada proposed 1 term rule");
    expect(said({ term_rule: 1, keep: 1 })).toBe("Ada kept 1 term rule");
    expect(said({ term_rule: 3, keep: 1, propose: 2 })).toBe("Ada kept 1 term rule");
    expect(said({ term_rule: 1, attest: 1 })).toBe("Ada reviewed 1 term rule");
    expect(said({ term_rule: 1, renamed: 1 })).toBe("Ada changed the context");
  });

  it("names who proposed what the actor approved", () => {
    const by = (...proposed_by: FeedEntry["proposed_by"] & object) =>
      proposedByLine(entry({ kind: "context_change", proposed_by }), "en");
    expect(by()).toBeUndefined();
    expect(by({ id: "u2", name: "Bo" })).toBe("Proposed by Bo");
    expect(by({ id: "u2", name: "Bo", viewer: true })).toBe("Proposed by you");
    expect(by({ id: "u2", name: "Bo", viewer: true }, { id: "u3", name: "Cy" })).toBe(
      "Proposed by Bo and Cy",
    );
  });

  it("says that the owner approved their own work alone", () => {
    const alone = entry({ kind: "change_set", state: "approved", approved_alone: true });
    expect(proposedByLine(alone, "en")).toBe("Approved alone, as the only reviewer");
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

  it("names the proposer under an approval", () => {
    const proposed_by = [{ id: "u2", name: "Bo" }];
    expect(card({ counts: { term_rule: 1, keep: 1 }, proposed_by })).toContain("Proposed by Bo");
  });
});
