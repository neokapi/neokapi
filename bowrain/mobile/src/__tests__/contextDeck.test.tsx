import type { ContextCard as Card } from "@neokapi/bowrain-client";
import { act, fireEvent, render, screen, within } from "@testing-library/react-native";
import { Dimensions } from "react-native";

import { ContextCard } from "../components/ContextCard";
import { SinceCard, Summary } from "../components/ContextSession";
import { contextWhereLabels } from "../lib/labels";
import {
  contextCardId,
  contextCopyKind,
  contextDecision,
  contextDeckView,
  keepRefusedReason,
  keepRefusedShown,
  mergeContextPages,
  reachShare,
  refusalCode,
  sessionThrough,
  sinceHasNews,
  widestReach,
} from "../lib/contextDeck";
import { keptBeforeText } from "../lib/labels";

const rule: Card = {
  item: { kind: "op", id: "0a1" },
  kind: "term_rule",
  revision: "0a1",
  status: "suggested",
  term: { term: "translation memory", replacement: "content memory", forms: ["TM"] },
  language: "en",
  flags: ["fails"],
  where: { level: "project", coordinates: { product: "kapi" } },
  author: { kind: "agent", name: "claude-code", session: "0ab4e399ffff", agent_authored: true },
  own_work: false,
  basis: "agent_authored",
  actions: ["keep", "reject", "later"],
};

const concept: Card = {
  item: { kind: "concept", id: "c1" },
  kind: "concept",
  revision: "r3",
  terms: [
    { text: "content memory", locale: "en", status: "preferred" },
    { text: "innhaldsminne", locale: "nb", status: "preferred" },
  ],
  language: "en",
  where: { level: "workspace" },
  author: { kind: "person", name: "Asgeir", agent_authored: false },
  own_work: true,
  actions: ["reject", "later"],
};

const note: Card = {
  item: { kind: "op", id: "0a2" },
  kind: "note",
  revision: "0a3",
  status: "established",
  text: "Help pages address a reader who is stuck.",
  where: { level: "project" },
  author: { kind: "person", name: "Asgeir", host: "claude-code", agent_authored: true },
  review: {
    id: "0a9",
    by: { kind: "person", name: "Bea" },
    at: "2026-11-01T00:00:00Z",
    revision: "0a2",
    basis: "peer",
  },
  own_work: false,
  actions: ["keep", "reject", "later"],
};

describe("the context deck view", () => {
  it("names a card by its item and revision", () => {
    expect(contextCardId(rule)).toBe("op::0a1@0a1");
    expect(contextCardId({ ...rule, revision: "0b2" })).not.toBe(contextCardId(rule));
  });

  it("merges pages once each, and moves cards put off to the end", () => {
    const cards = mergeContextPages([
      [rule, concept],
      [concept, note],
    ]);
    expect(cards.map((c) => c.kind)).toEqual(["term_rule", "concept", "note"]);
    const view = contextDeckView(cards, new Set([contextCardId(note)]), [contextCardId(rule)]);
    expect(view.map((c) => c.kind)).toEqual(["concept", "term_rule"]);
  });

  it("reads the refusal code a decision came back with", () => {
    expect(refusalCode({ body: { code: "stale" } })).toBe("stale");
    expect(refusalCode(new Error("network"))).toBe("failed");
  });
});

describe("why a card offers no keep", () => {
  it("reads the server's reason", () => {
    expect(keepRefusedReason({ ...concept, keep_refused: "unknown_author", own_work: false })).toBe(
      "unknown_author",
    );
    expect(keepRefusedReason({ ...concept, keep_refused: "contested" })).toBe("contested");
    expect(keepRefusedReason({ ...concept, keep_refused: "no_permission" })).toBe("no_permission");
  });

  it("falls back to the reader's own work from a server that sends no reason", () => {
    expect(keepRefusedReason(concept)).toBe("own_work");
    expect(keepRefusedReason({ ...concept, own_work: false })).toBeUndefined();
  });

  it("says nothing for a card that offers a keep", () => {
    expect(keepRefusedReason(rule)).toBeUndefined();
    expect(keepRefusedReason(undefined)).toBeUndefined();
  });

  it("shows a refusal about who wrote the card in its body, and a permission refusal only on the button", () => {
    expect(keepRefusedShown({ ...concept, keep_refused: "unknown_author" })).toBe(true);
    expect(keepRefusedShown({ ...concept, keep_refused: "no_permission", own_work: false })).toBe(
      false,
    );
  });
});

describe("a context decision", () => {
  it("sends the base revision a concept card was dealt at", () => {
    const candidate: Card = {
      ...concept,
      base_revision: "b7",
      actions: ["keep", "reject", "later"],
    };
    expect(contextDecision(candidate, "reject")).toEqual({
      item: candidate.item,
      revision: "r3",
      base_revision: "b7",
      action: "reject",
      text: undefined,
    });
  });

  it("sends back what a card showed of the waiting change it approves", () => {
    const waiting: Card = {
      ...concept,
      approval: {
        waiting: ["op1"],
        changes: [{ kind: "term", id: "c1", locale: "en", text: "waitword", after: "{}" }],
        digest: "d1",
      },
    };
    expect(contextDecision(waiting, "keep").approval).toEqual({ waiting: ["op1"], digest: "d1" });
    expect(contextDecision(concept, "keep").approval).toBeUndefined();
  });

  it("sends the forms the card showed with a keep alone", () => {
    const forms = { word_forms: [{ word: "client", form: "clients" }], exact: true };
    expect(contextDecision(rule, "keep", undefined, forms)).toMatchObject(forms);
    expect(contextDecision(rule, "keep")).not.toHaveProperty("word_forms");
    expect(contextDecision(rule, "reject", undefined, forms)).not.toHaveProperty("word_forms");
  });

  it("sends the reviewer's wording only when it differs from the proposal", () => {
    const tr: Card = {
      ...concept,
      kind: "term_translation",
      translation: { term: "content memory", proposed: "innhaldsminne", locale: "nb" },
    };
    expect(contextDecision(tr, "keep", { text: "innhaldsminne" }).text).toBeUndefined();
    expect(contextDecision(tr, "keep", { text: "innhaldsminnet" }).text).toBe("innhaldsminnet");
  });
});

describe("where a change applies", () => {
  const at = (part: Card["where"]["in"]) =>
    contextWhereLabels({ level: "project", coordinates: { channel: "a" }, in: part });

  it("names the collections, and the files in one the rule only partly covers", () => {
    expect(
      at({
        kind: "part",
        groups: [
          { name: "Website" },
          { name: "Online Store", files: ["error-messages.properties"] },
          { name: ".", files: ["a.md", "b.md", "c.md"], more_files: 2 },
          { name: "." },
        ],
      }),
    ).toEqual([
      "Website",
      "error-messages.properties in Online Store",
      "a.md, b.md, c.md and 2 more files in the project’s root folder",
      "The project’s root folder",
    ]);
    expect(at({ kind: "project" })).toEqual(["This project"]);
    expect(at({ kind: "nowhere" })).toEqual(["No file of this project"]);
  });

  it("says what a voice rule reads, and how long a rule applies", () => {
    expect(contextWhereLabels({ level: "project", coordinates: { text: "prose" } })).toEqual([
      "This project",
      "text: prose",
    ]);
    const until = contextWhereLabels({ level: "workspace", valid_to: "2027-06-30T12:00:00Z" });
    expect(until).toHaveLength(2);
    expect(until[1]).toMatch(/^until .*2027/);
  });
});

describe("ContextCard", () => {
  it("shows a term rule with who wrote it", async () => {
    await render(<ContextCard card={rule} />);
    expect(screen.getByTestId("context-kind")).toHaveTextContent("Term rule");
    expect(screen.getByTestId("context-status")).toHaveTextContent("Suggested");
    expect(screen.getByTestId("context-use")).toHaveTextContent("content memory");
    expect(screen.getByTestId("context-avoid")).toHaveTextContent("translation memory, TM");
    expect(screen.getByTestId("context-where")).toHaveTextContent("This project · product: kapi");
    expect(screen.getByTestId("context-author")).toHaveTextContent(/claude-code/);
    expect(screen.getByTestId("context-author")).toHaveTextContent(/Agent · Session 0ab4e399/);
  });

  it("shows a word to write, a word to avoid, and a rule stated in a sentence", async () => {
    const view = await render(
      <ContextCard card={{ ...rule, term: { term: "", replacement: "encryption" } }} />,
    );
    expect(screen.getByTestId("context-use")).toHaveTextContent("encryption");
    expect(screen.queryByTestId("context-avoid")).toBeNull();
    await view.rerender(<ContextCard card={{ ...rule, term: { term: "widgetron" } }} />);
    expect(screen.queryByTestId("context-use")).toBeNull();
    expect(screen.getByText("Avoid")).toBeOnTheScreen();
    expect(screen.getByTestId("context-avoid")).toHaveTextContent("widgetron");
    await view.rerender(
      <ContextCard card={{ ...rule, term: undefined, text: "In nb, accept logg på." }} />,
    );
    expect(screen.getByText("In nb, accept logg på.")).toBeOnTheScreen();
  });

  it("shows a concept's terms, source first, and says who keeps a person's own item", async () => {
    await render(<ContextCard card={concept} />);
    const terms = screen.getAllByTestId("context-term");
    expect(terms).toHaveLength(2);
    expect(terms[0]).toHaveTextContent(/content memory/);
    expect(screen.getByText("You wrote this, so another person keeps it.")).toBeTruthy();
  });

  it("says why nobody can keep a concept no record names an author for", async () => {
    await render(
      <ContextCard
        card={{
          ...concept,
          author: { kind: "person", agent_authored: false },
          own_work: false,
          keep_refused: "unknown_author",
        }}
      />,
    );
    expect(screen.getByTestId("context-keep-refused")).toHaveTextContent(
      "The author is not on record, so nobody can keep this.",
    );
    expect(screen.queryByText("You wrote this, so another person keeps it.")).toBeNull();
  });

  it("keeps the reason in the foot of the card, which stays in view", async () => {
    const window = Dimensions.get("window");
    await act(async () => Dimensions.set({ window: { ...window, fontScale: 1 } }));
    try {
      await render(<ContextCard card={concept} />);
      const foot = within(screen.getByTestId("context-foot"));
      expect(foot.getByTestId("context-keep-refused")).toBeTruthy();
      expect(foot.getByTestId("context-author")).toBeTruthy();
    } finally {
      await act(async () => Dimensions.set({ window }));
    }
  });

  it("shows a peer who self-reviewed the agent's work before they decide it", async () => {
    await render(
      <ContextCard
        card={{
          ...concept,
          author: { kind: "agent", name: "Claude", on_behalf_of: "Asgeir", agent_authored: true },
          own_work: false,
          basis: "agent_authored",
          actions: ["keep", "reject", "later"],
          self_review: { by: "Asgeir", at: "2026-12-10T02:00:00Z" },
        }}
      />,
    );
    expect(screen.getByTestId("context-self-review")).toHaveTextContent("Self-reviewed by Asgeir");
  });

  it("shows no self-review on a card nobody self-reviewed", async () => {
    await render(<ContextCard card={concept} />);
    expect(screen.queryByTestId("context-self-review")).toBeNull();
  });

  it("names the member an agent wrote a concept for, and shows no refusal when keep is offered", async () => {
    await render(
      <ContextCard
        card={{
          ...concept,
          author: { kind: "agent", name: "Claude", on_behalf_of: "Asgeir", agent_authored: true },
          own_work: false,
          basis: "agent_authored",
          actions: ["keep", "reject", "later"],
        }}
      />,
    );
    expect(screen.getByTestId("context-author")).toHaveTextContent(/Asgeir.*Co-authored by Claude/);
    expect(screen.queryByTestId("context-keep-refused")).toBeNull();
  });

  it("reads a tool's work as run for the member, never as a co-authorship", async () => {
    await render(
      <ContextCard
        card={{
          ...concept,
          author: {
            kind: "tool",
            name: "dogfood-sync",
            on_behalf_of: "Asgeir",
            agent_authored: true,
          },
          own_work: false,
          basis: "agent_authored",
          actions: ["keep", "reject", "later"],
        }}
      />,
    );
    const author = screen.getByTestId("context-author");
    expect(author).toHaveTextContent(/Asgeir.*Run by dogfood-sync for Asgeir/);
    expect(author).not.toHaveTextContent("Co-authored");
  });

  it("labels a proposed term and shows how many blocks use it, by collection", async () => {
    const candidate: Card = {
      item: { kind: "concept", id: "c9" },
      kind: "concept",
      revision: "u1",
      terms: [{ text: "Dashpanel", locale: "en", status: "proposed" }],
      text: "The panel listing a project's files.",
      language: "en",
      where: { level: "project", coordinates: { product: "bowrain" } },
      author: { kind: "tool", name: "context-scan", agent_authored: true },
      own_work: false,
      basis: "agent_authored",
      actions: ["keep", "reject", "later"],
      proposed: true,
      reach: {
        blocks: 1204,
        collections: [
          { name: "bowrain-app", blocks: 1200 },
          { name: "", blocks: 4 },
        ],
      },
    };
    await render(<ContextCard card={candidate} />);
    expect(screen.getByTestId("context-kind")).toHaveTextContent("Proposed term");
    expect(screen.getByTestId("context-reach")).toHaveTextContent(/Used in 1,204 blocks/);
    const cols = screen.getAllByTestId("context-reach-collection");
    expect(cols[0]).toHaveTextContent("bowrain-app: 1,200");
    expect(cols[1]).toHaveTextContent("Files outside a collection: 4");
    expect(screen.getByTestId("context-where")).toHaveTextContent(
      "This project · product: bowrain",
    );

    await render(<ContextCard card={{ ...candidate, reach: undefined }} />);
    expect(screen.getByTestId("context-reach")).toHaveTextContent("Not counted yet");

    await render(<ContextCard card={concept} />);
    expect(screen.queryByTestId("context-reach")).toBeNull();
    expect(screen.getByTestId("context-kind")).toHaveTextContent("Term");
  });

  it("shows a proposed translation with its source term, language and reach", async () => {
    const translation: Card = {
      item: { kind: "term_proposal", id: "c9/nb" },
      kind: "term_translation",
      revision: "p1",
      text: "A shared place for a team's projects.",
      language: "nb",
      translation: {
        term: "workspace",
        proposed: "arbeidsområde",
        forms: ["arbeidsområder", "arbeidsområdet"],
        locale: "nb",
      },
      where: { level: "project" },
      author: { kind: "tool", name: "term-proposal", agent_authored: true },
      own_work: false,
      basis: "agent_authored",
      actions: ["keep", "reject", "later"],
      reach: { blocks: 40, collections: [{ name: "docs", blocks: 40 }] },
    };
    await render(<ContextCard card={translation} />);
    expect(screen.getByTestId("context-kind")).toHaveTextContent("Proposed translation");
    expect(screen.getByText("NB")).toBeTruthy();
    expect(screen.getByTestId("context-translation-source")).toHaveTextContent("workspace");
    expect(screen.getByTestId("context-translation-proposed")).toHaveTextContent("arbeidsområde");
    expect(screen.getByTestId("context-translation-forms")).toHaveTextContent(
      "arbeidsområder, arbeidsområdet",
    );
    expect(screen.getByTestId("context-reach")).toHaveTextContent(/Used in 40 blocks/);
    expect(contextCopyKind(translation)).toBe("translation");
    expect(contextCopyKind({ kind: "concept", proposed: true })).toBe("candidate");
    expect(contextCopyKind({ kind: "voice_rule" })).toBe("voice");
    expect(contextCopyKind(concept)).toBe("item");
  });

  it("says that the reader suggested a term, and what", async () => {
    await render(
      <ContextCard
        card={{
          ...concept,
          kind: "term_translation",
          translation: {
            term: "workspace",
            proposed: "arbeidsområde",
            locale: "nb",
            suggested: [{ by: "Mai Berg", mine: true, text: "arbeidsflate", at: "" }],
          },
          actions: ["later"],
          keep_refused: "suggested",
        }}
      />,
    );
    expect(screen.getByTestId("context-suggested")).toHaveTextContent(/arbeidsflate.*You/);
    expect(screen.getByTestId("context-keep-refused")).toHaveTextContent(
      "You suggested this. Another member decides it.",
    );
  });

  it("says that a rule was kept once, and why it waits again", async () => {
    await render(
      <ContextCard card={{ ...concept, lapsed: { by: "Ada Lovelace", why: "rights" } }} />,
    );
    expect(screen.getByTestId("context-kept-before")).toHaveTextContent(
      "Kept by Ada Lovelace, who can no longer decide about this term.",
    );
    expect(keptBeforeText({ why: "rights" })).toBe(
      "Kept by a member who can no longer decide about this term.",
    );
    expect(keptBeforeText({ why: "token" })).toBe(
      "Kept with an API token that no longer works for this term.",
    );
    expect(keptBeforeText({ by: "Ada", why: "terms" })).toBe(
      "Kept by Ada, but this word is now the one to use.",
    );
    expect(keptBeforeText({ by: "Ada", why: "dates" })).toBeUndefined();
    expect(keptBeforeText()).toBeUndefined();
  });

  it("marks a note recorded in an agent host's shell, changed since its review", async () => {
    await render(<ContextCard card={note} />);
    expect(screen.getByTestId("context-note")).toHaveTextContent(note.text ?? "");
    expect(screen.getByText("Changed since Bea reviewed it")).toBeTruthy();
    expect(screen.getByTestId("context-author")).toHaveTextContent(/In claude-code/);
  });

  it("shows a session card's reach as a bar against the widest term, its channels and proposals", async () => {
    const candidate: Card = {
      ...concept,
      item: { kind: "concept", id: "c7" },
      terms: [{ text: "workspace", locale: "en", status: "proposed" }],
      proposed: true,
      actions: ["keep", "reject", "later"],
      reach: { blocks: 103, collections: [{ name: "cli-pages", blocks: 103 }] },
    };
    await render(
      <ContextCard
        card={candidate}
        session={{
          widest: 412,
          channels: ["cli", "docs"],
          proposals: [{ term: "workspace", proposed: "arbeidsområde", locale: "nb" }],
          isNew: true,
        }}
      />,
    );
    expect(screen.getByTestId("context-session-reach")).toHaveTextContent(/Used in 103 blocks/);
    expect(screen.getByTestId("context-reach-bar")).toHaveStyle({ width: "25%" });
    expect(screen.getByTestId("context-channels")).toHaveTextContent(/cli.*docs/);
    expect(screen.getByTestId("context-proposal")).toHaveTextContent(/arbeidsområde/);
    expect(screen.getByTestId("context-new")).toHaveTextContent("New since the last session");
    expect(screen.queryByTestId("context-reach")).toBeNull();
  });
});

describe("a term no block uses", () => {
  const unused: Card = {
    ...concept,
    item: { kind: "concept", id: "c8" },
    proposed: true,
    reach: { blocks: 0, collections: [] },
  };

  it("has words in place of a count of zero", async () => {
    await render(<ContextCard card={unused} />);
    expect(screen.getByTestId("context-reach")).toHaveTextContent(/Not used in any block/);
  });

  it("has no empty bar in a session", async () => {
    await render(
      <ContextCard
        card={unused}
        session={{ widest: 412, channels: [], proposals: [], isNew: false }}
      />,
    );
    expect(screen.getByTestId("context-session-reach")).toHaveTextContent(/Not used in any block/);
    expect(screen.queryByTestId("context-reach-bar")).toBeNull();
  });
});

describe("a context session", () => {
  it("measures reach against the widest card and knows when it is through", () => {
    expect(widestReach([{ reach: { blocks: 40, collections: [] } }, {}])).toBe(40);
    expect(widestReach([])).toBe(0);
    expect(reachShare(10, 40)).toBe(0.25);
    expect(reachShare(undefined, 40)).toBe(0);
    expect(reachShare(5, 0)).toBe(0);

    const ids = [rule, note].map(contextCardId);
    expect(sessionThrough([rule, note], new Set([ids[0]!]), [])).toBe(false);
    expect(sessionThrough([rule, note], new Set([ids[0]!]), [ids[1]!])).toBe(true);
    expect(sessionThrough([], new Set(), [])).toBe(true);
  });

  it("opens with what changed since the last session, when anything did", async () => {
    const since = {
      at: "2026-11-17T10:00:00Z",
      by: "Ada",
      added_total: 4,
      added: [{ item: { kind: "concept" as const, id: "c1" }, term: "workspace", blocks: 412 }],
      grew_total: 1,
      grew: [
        {
          item: { kind: "concept" as const, id: "c2" },
          term: "change set",
          blocks: 90,
          before: 30,
        },
      ],
      decided_by_others: 2,
    };
    expect(sinceHasNews(since)).toBe(true);
    expect(sinceHasNews({ ...since, added_total: 0, grew_total: 0, decided_by_others: 0 })).toBe(
      false,
    );
    expect(sinceHasNews(undefined)).toBe(false);

    const onStart = jest.fn();
    await render(<SinceCard since={since} onStart={onStart} />);
    expect(screen.getByTestId("context-since-added")).toHaveTextContent(/4 new terms found/);
    expect(screen.getByTestId("context-since-added")).toHaveTextContent(/workspace: 412 blocks/);
    expect(screen.getByTestId("context-since-grew")).toHaveTextContent(
      /change set: from 30 to 90 blocks/,
    );
    expect(screen.getByTestId("context-since-others")).toHaveTextContent(/Others decided 2 items/);
    expect(screen.getByText(/Ada ended the last session/)).toBeTruthy();
    fireEvent.press(screen.getByTestId("context-since-start"));
    expect(onStart).toHaveBeenCalled();
  });

  it("ends with what the session moved, leaving out what the server did not count", async () => {
    const onMore = jest.fn();
    const end = {
      session: { id: "s1", started_at: "t0", expires_at: "t1", ended_at: "t2" },
      summary: {
        decided: 10,
        kept: 7,
        changed: 2,
        rejected: 1,
        blocks: 1930,
        waiting: 12,
        next: "change set",
      },
    };
    await render(<Summary end={end} onMore={onMore} onStop={() => {}} />);
    expect(screen.getByTestId("context-summary-decided")).toHaveTextContent(
      "You decided 10 items.",
    );
    expect(screen.getByTestId("context-summary-outcomes")).toHaveTextContent(
      "7 kept · 2 changed · 1 turned down",
    );
    expect(screen.getByTestId("context-summary-blocks")).toHaveTextContent(
      "1,930 blocks now follow your terms.",
    );
    expect(screen.queryByTestId("context-summary-findings")).toBeNull();
    expect(screen.getByTestId("context-summary-left")).toHaveTextContent(
      "12 items left · next: change set",
    );
    fireEvent.press(screen.getByTestId("context-summary-more"));
    expect(onMore).toHaveBeenCalled();

    await render(
      <Summary
        end={{ ...end, summary: { ...end.summary, waiting: 0, blocks: undefined } }}
        onMore={onMore}
        onStop={() => {}}
      />,
    );
    expect(screen.queryByTestId("context-summary-more")).toBeNull();
    expect(screen.queryByTestId("context-summary-blocks")).toBeNull();
  });
});
