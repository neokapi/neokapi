// @vitest-environment jsdom
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeAll, describe, expect, it, vi } from "vite-plus/test";
import { DECISION_REASONS, type ReviewPoint } from "@neokapi/contract-types";
import {
  ChangedValues,
  HistoryCard,
  JudgementCard,
  LayerCard,
  NeighbourhoodCard,
  NoteCard,
  PointCard,
  ProvenanceCard,
  checkFindingViews,
  decisionLabel,
  originLabel,
  reasonLabel,
} from "../components/review";

beforeAll(() => {
  if (typeof globalThis.ResizeObserver === "undefined") {
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    };
  }
});

afterEach(cleanup);

const slot = (name: string) => document.querySelector(`[data-slot='${name}']`);

describe("LayerCard", () => {
  it("draws the summary open or closed, and folds the detail", async () => {
    render(
      <LayerCard title="Provenance" summary="Machine translation" dataSlot="layer" testId="rail">
        <p>the detail</p>
      </LayerCard>,
    );
    expect(screen.getByTestId("rail-summary").textContent).toContain("Machine translation");
    expect(screen.getByText("the detail")).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Provenance" }));
    expect(screen.getByTestId("rail-summary").textContent).toContain("Machine translation");
    expect(screen.getByRole("button", { name: "Provenance" }).getAttribute("aria-expanded")).toBe(
      "false",
    );
  });

  it("can be pinned open with no fold control", () => {
    render(
      <LayerCard title="Point" summary="x" collapsible={false}>
        <p>always</p>
      </LayerCard>,
    );
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getByText("always")).toBeTruthy();
  });
});

/** One point as the host serialises it (core/review.Point). */
const point: ReviewPoint = {
  ref: "retail/web",
  default: false,
  collection: "Product UI",
  coordinates: { product: "kapimart", channel: "web" },
  voice: {
    name: "Kapimart retail",
    source: "pack:retail",
    guide: "Speak in the second person.",
  },
  term_rules: [
    { term: "cart", replacement: "basket" },
    { term: "sign in", replacement: "log in", advisory: true },
    { term: "Kapimart", do_not_translate: true },
  ],
  terms_total: 40,
  profiles: [{ name: "retail", state: "active", valid_from: "2026-01-01" }],
  notes: ["The channel was derived from the collection."],
};

/** The platform's rows beside the point: the terms the source matches, and the score against the bar. */
const platformRows = {
  termHits: [{ term: "password", renderings: ["mot de passe"], domain: "account" }],
  voiceScore: 62,
  voiceBar: 90,
};

describe("PointCard", () => {
  it("leads with the address: ref, collection and coordinate chips", () => {
    render(<PointCard point={point} />);
    expect(slot("review-point-ref")?.textContent).toBe("retail/web");
    expect(screen.getByTestId("point-collection").textContent).toBe("Product UI");
    const chips = document.querySelectorAll("[data-slot='review-point-coordinate']");
    expect(Array.from(chips).map((c) => c.getAttribute("data-axis"))).toEqual([
      "product",
      "channel",
    ]);
    expect(screen.getByTestId("point-coordinate-product").textContent?.trim()).toBe("kapimart");
  });

  it("names the voice with its score against the bar, and folds the guidance", async () => {
    render(<PointCard point={point} {...platformRows} />);
    expect(screen.getByTestId("point-profile-name").textContent).toBe("Kapimart retail");
    const score = screen.getByTestId("point-voice-score");
    expect(score.textContent).toBe("Voice 62 of 90");
    expect(score.getAttribute("data-below-bar")).toBe("true");
    expect(screen.queryByTestId("point-guidance")).toBeNull();
    await userEvent.click(screen.getByTestId("point-guidance-toggle"));
    expect(screen.getByTestId("point-guidance").textContent).toContain("second person");
  });

  it("draws term rules as neutral chips carrying their bite, and the total when capped", () => {
    render(<PointCard point={point} />);
    const chips = Array.from(
      document.querySelectorAll<HTMLElement>("[data-slot='review-point-term']"),
    );
    expect(chips.map((c) => c.getAttribute("data-severity"))).toEqual([
      "blocks",
      "warns",
      "blocks",
    ]);
    expect(chips[2].getAttribute("data-dnt")).toBe("true");
    for (const chip of chips) expect(chip.className).not.toMatch(/destructive|warning/);
    expect(chips[0].textContent).toContain("basket");
    expect(slot("review-point-terms-total")?.textContent).toContain("3 of 40");
  });

  it("marks what a rule says about a term as content, which a session recording masks", async () => {
    const rule = { term: "basket", replacement: "cart", note: "Merger wording" };
    render(<PointCard point={{ ...point, term_rules: [rule] }} />);
    await userEvent.hover(screen.getByTestId("point-term-rule-0"));
    const shown = await screen.findAllByText(/Merger wording/);
    expect(shown.filter((el) => !el.closest("[data-sensitive]"))).toEqual([]);
  });

  it("lists the terms the source matches", () => {
    render(<PointCard point={point} {...platformRows} />);
    expect(screen.getByTestId("point-terms").textContent).toContain("mot de passe");
  });

  it("writes a term's renderings, and a name as it is, where the reader is typing", () => {
    const termHits = [...platformRows.termHits, { term: "Acme", keep: true }, { term: "log" }];
    const { rerender } = render(<PointCard point={point} termHits={termHits} />);
    expect(screen.queryByRole("button", { name: /^Insert/ })).toBeNull();
    expect(screen.getByLabelText("do not translate")).toBeTruthy();
    const onInsertTerm = vi.fn();
    rerender(<PointCard point={point} termHits={termHits} onInsertTerm={onInsertTerm} />);
    for (const button of screen.getAllByRole("button", { name: /^Insert/ })) button.click();
    expect(onInsertTerm.mock.calls).toEqual([["mot de passe"], ["Acme"]]);
  });

  it("leaves out each line that has nothing to say", () => {
    const { unmount } = render(<PointCard point={point} termHits={[]} />);
    expect(screen.queryByTestId("point-terms")).toBeNull();
    expect(screen.queryByTestId("point-voice-score")).toBeNull();
    unmount();
    // 40 rules apply here and none of them is about this wording.
    render(<PointCard point={{ ...point, term_rules: [], terms_total: 40 }} />);
    expect(screen.getByTestId("point-profile-name")).toBeTruthy();
    expect(screen.queryByTestId("point-term-rules")).toBeNull();
  });

  it("is left out where no rule applies, and until the point is read", () => {
    const { container, rerender } = render(<PointCard />);
    expect(container.innerHTML).toBe("");
    rerender(
      <PointCard
        point={{ ref: "retail/web", collection: "Product UI", default: true, terms_total: 0 }}
        termHits={[]}
      />,
    );
    expect(container.innerHTML).toBe("");
  });

  it("says what could not be read, though no rule is known", () => {
    render(
      <PointCard
        point={{ default: true, terms_total: 0, notes: ["the terms could not be read"] }}
      />,
    );
    expect(slot("review-point-notes")?.textContent).toContain("could not be read");
    expect(slot("review-point-summary")).toBeNull();
  });
});

describe("NoteCard", () => {
  it("shows the developer's note, and nothing without one", () => {
    const { rerender } = render(<NoteCard note={"Verb\nIn the menu"} />);
    expect(slot("review-note")?.textContent).toContain("Verb\nIn the menu");
    rerender(<NoteCard note="" />);
    expect(slot("review-note")).toBeNull();
  });
});

describe("NeighbourhoodCard", () => {
  it("counts the blocks either side and draws them through the run projection", () => {
    render(
      <NeighbourhoodCard
        neighbourhood={{
          key: "greeting",
          before: [{ key: "welcome", source: [{ text: "Welcome back." }] }],
          after: [
            {
              key: "reset",
              source: [
                { text: "Your credits reset on " },
                { ph: { id: "1", type: "code:variable", data: "{date}", equiv: "{date}" } },
                { text: "." },
              ],
            },
          ],
          window: 2,
        }}
        unitKey="greeting"
        unitSource="Hello {name}"
        unitTarget="Bonjour {name}"
        testId="hood"
      />,
    );
    expect(screen.getByTestId("hood-summary").textContent).toContain("1 before, 1 after");
    const rows = document.querySelectorAll("[data-slot='review-neighbour']");
    expect(rows).toHaveLength(2);
    expect(rows[1].textContent).toContain("Your credits reset on");
    expect(rows[1].textContent).toContain("date");
    expect(slot("review-neighbour-unit")?.textContent).toContain("Bonjour {name}");
  });

  it("draws the unit's own placeholder from its runs, as it draws a neighbour's", () => {
    const name = { id: "c1", type: "code", data: "{{name}}", equiv: "" };
    const unit = {
      key: "cordonFailed",
      source: [{ text: "Failed to cordon node " }, { ph: name }],
      target: [{ text: "Kunne ikke sperre node " }, { ph: name }, { text: " for planlegging." }],
    };
    const { unmount } = render(
      <NeighbourhoodCard
        neighbourhood={{ key: "cordonFailed", unit, window: 2 }}
        unitKey="cordonFailed"
        unitSource="Failed to cordon node "
        testId="hood"
      />,
    );
    const row = slot("review-neighbour-unit")?.textContent ?? "";
    // The chip names the variable; its native form is never shown.
    expect(row).toContain("Failed to cordon node name");
    expect(row).toContain("Kunne ikke sperre node name for planlegging.");
    expect(row).not.toContain("{{");
    unmount();

    // The caller's runs win over the copy read with the context.
    render(
      <NeighbourhoodCard
        neighbourhood={{ key: "cordonFailed", unit, window: 2 }}
        unit={{ ...unit, target: [{ text: "Klarte ikke sperre " }, { ph: name }] }}
        testId="hood"
      />,
    );
    expect(slot("review-neighbour-unit")?.textContent).toContain("Klarte ikke sperre name");
  });

  it("draws the document top to bottom, with the unit in place among its neighbours", () => {
    render(
      <NeighbourhoodCard
        neighbourhood={{
          key: "claim",
          before: [
            { key: "opening", source: [{ text: "First paragraph." }] },
            { key: "context", source: [{ text: "Second paragraph." }] },
          ],
          after: [
            { key: "evidence", source: [{ text: "Fourth paragraph." }] },
            { key: "closing", source: [{ text: "Fifth paragraph." }] },
          ],
          window: 2,
        }}
        unitKey="claim"
        unitSource="Third paragraph."
        testId="hood"
      />,
    );
    // The server answers each side in document order, so the rows are drawn as
    // they arrive: nearest last above the unit, nearest first below it.
    const rows = document.querySelectorAll("[data-slot='review-neighbourhood-table'] > li");
    expect(Array.from(rows, (row) => row.textContent)).toEqual([
      "openingFirst paragraph.",
      "contextSecond paragraph.",
      "claimThird paragraph.",
      "evidenceFourth paragraph.",
      "closingFifth paragraph.",
    ]);
  });

  it("says a unit stands alone, and says when the document could not be read", () => {
    const { unmount } = render(
      <NeighbourhoodCard neighbourhood={{ window: 2 }} unitKey="k" testId="hood" />,
    );
    expect(screen.getByTestId("hood-summary").textContent).toContain("only block in its document");
    unmount();
    render(<NeighbourhoodCard testId="hood" />);
    expect(screen.getByTestId("hood-summary").textContent).toContain("could not be read");
  });
});

describe("ChangedValues", () => {
  it("shows each old value with its new one, and marks what is gone or new", () => {
    render(
      <ChangedValues
        values={[
          { kind: "number", was: "40 seconds", now: "30 seconds" },
          { kind: "date", was: "12 January 2027" },
          { kind: "number", now: "€12" },
        ]}
      />,
    );
    expect(screen.getByText("Changed numbers and dates")).toBeTruthy();
    const [changed, gone, added] = screen.getAllByRole("listitem");
    expect(changed.textContent).toBe("40 seconds30 seconds");
    expect(within(changed).getByRole("img", { name: "becomes" })).toBeTruthy();
    expect(gone.textContent).toBe("12 January 2027Gone");
    expect(added.textContent).toBe("€12New");
  });

  it("says that the values are the same, and nothing when there are none to compare", () => {
    const { rerender, container } = render(<ChangedValues values={[]} />);
    expect(container.textContent).toBe("Same numbers and dates");
    rerender(<ChangedValues />);
    expect(container.textContent).toBe("");
  });
});

describe("HistoryCard", () => {
  it("shows the prior version with its governed mark and the match with its wording", () => {
    render(
      <HistoryCard
        history={{
          prior: { source: "Hi {name}", target: "Salut {name}", governed: false },
          match: { score: 98, source: "Hello, {name}!", target: "Bonjour {name} !", kind: "fuzzy" },
        }}
        testId="history"
      />,
    );
    expect(screen.getByTestId("history-summary").textContent).toContain("context that has moved");
    expect(slot("review-history-prior")?.textContent).toContain("Salut {name}");
    expect(slot("review-history-prior")?.textContent).toContain("context has moved");
    expect(screen.getByTestId("memory-match-target").textContent).toBe("Bonjour {name} !");
    expect(screen.getByTestId("memory-match").textContent).toContain("The same words");
    expect(screen.getByTestId("history").textContent).not.toMatch(/%|fuzzy/);
  });

  it("marks a prior approval whose context still holds without a ship-state word", () => {
    render(
      <HistoryCard
        history={{ prior: { source: "Hi {name}", target: "Salut {name}", governed: true } }}
        testId="history"
      />,
    );
    expect(screen.getByTestId("history-summary").textContent).toContain(
      "This block, under the current context",
    );
    expect(slot("review-history-prior")?.textContent).toContain("context unchanged");
    expect(slot("review-history-prior")?.textContent).not.toContain("governed");
  });

  it("offers the match's wording only where the surface can write", async () => {
    const onUseMatch = vi.fn();
    const { unmount } = render(
      <HistoryCard
        history={{ match: { score: 100, target: "Bonjour" } }}
        onUseMatch={onUseMatch}
      />,
    );
    await userEvent.click(screen.getByTestId("memory-match-use"));
    expect(onUseMatch).toHaveBeenCalled();
    unmount();
    render(<HistoryCard history={{ match: { score: 100, target: "Bonjour" } }} />);
    expect(screen.queryByTestId("memory-match-use")).toBeNull();
  });

  it("is left out with no history, and says that unread context is not an empty memory", () => {
    const { container, rerender } = render(<HistoryCard history={{}} />);
    expect(container.innerHTML).toBe("");
    rerender(<HistoryCard />);
    expect(container.innerHTML).toBe("");
    rerender(<HistoryCard history={{ unread: true }} />);
    expect(slot("review-history-unread")?.textContent).toContain("have not been read");
  });
});

describe("JudgementCard", () => {
  it("counts the findings and names the worst, with what each was raised against", () => {
    render(
      <JudgementCard
        findings={[
          {
            id: "finding-issue-0",
            category: "placeholder",
            severity: "warning",
            tone: "warning",
            message: "Placeholder spacing differs.",
          },
          {
            id: "finding-voice-0",
            category: "compliance",
            severity: "major",
            tone: "destructive",
            message: "Uses a term the profile forbids.",
            originalText: "Réinitialisez",
            suggestion: "Changez",
          },
        ]}
        testId="checks"
      />,
    );
    expect(screen.getByTestId("checks-summary").textContent).toContain("2 findings, 1 failing");
    expect(screen.getByTestId("checks-summary").textContent).toContain("major");
    expect(screen.getByTestId("finding-voice-0-original").textContent).toBe("Réinitialisez");
    expect(screen.getByTestId("finding-voice-0-suggestion").textContent).toBe("Changez");
    expect(screen.getByTestId("finding-voice-0").getAttribute("data-tone")).toBe("destructive");
  });

  it("marks a finding judged on the source side", () => {
    render(
      <JudgementCard
        findings={[
          { severity: "major", tone: "destructive", message: "Forbidden term.", field: "source" },
        ]}
      />,
    );
    expect(within(slot("review-finding") as HTMLElement).getByText("source")).toBeTruthy();
  });

  it("paints a checker's findings on the shared scale, keyed by the prefix a surface names", () => {
    const views = checkFindingViews(
      [
        {
          category: "placeholder",
          severity: "major",
          message: "The {date} placeholder is missing.",
          position: { kind: "block" },
          original_text: "Le crédit",
        },
        {
          category: "voice",
          severity: "minor",
          message: "Softer than the source.",
          field: "source",
        },
        {
          category: "terms",
          severity: "neutral",
          message: "Prefers basket.",
          replacement: "basket",
        },
      ],
      "check",
    );
    expect(views.map((v) => v.id)).toEqual(["check-0", "check-1", "check-2"]);
    expect(views.map((v) => v.tone)).toEqual(["destructive", "warning", "muted"]);
    expect(views[0].originalText).toBe("Le crédit");
    expect(views[1].field).toBe("source");
    expect(views[2].suggestion).toBe("basket");
  });

  it("says nothing was found, and carries the AI pre-review inside the card", () => {
    render(<JudgementCard findings={[]} aiScore={84} aiModel="claude" testId="checks" />);
    expect(screen.getByTestId("findings-none").textContent).toContain(
      "No findings for this block.",
    );
    expect(screen.getByTestId("checks-summary").textContent).toContain("AI 84");
    expect(slot("review-findings")?.contains(slot("review-ai-prereview"))).toBe(true);
    expect(slot("review-ai-score")?.textContent).toContain("84");
  });

  it("draws the surface's own controls above the list", () => {
    render(
      <JudgementCard findings={[]}>
        <button type="button">Re-check</button>
      </JudgementCard>,
    );
    expect(screen.getByRole("button", { name: "Re-check" })).toBeTruthy();
  });
});

describe("ProvenanceCard", () => {
  it("names the origin and the decision in force, with the stale mark", () => {
    render(
      <ProvenanceCard
        provenance={{
          origin: { kind: "ai", engine: "claude-sonnet", tool: "translate" },
          review_state: "rejected",
          by: "maria@bowrain.test",
          at: "2026-08-30T09:12:00Z",
          note: "Reads as machine output.",
          stale: true,
        }}
        testId="prov"
      />,
    );
    const summary = screen.getByTestId("prov-summary").textContent ?? "";
    expect(summary).toContain("AI translation");
    expect(summary).toContain("Rejected");
    expect(slot("review-provenance-stale")).not.toBeNull();
    const body = screen.getByTestId("review-provenance").textContent ?? "";
    expect(body).toContain("claude-sonnet · translate");
    expect(body).toContain("maria@bowrain.test");
    expect(screen.getByTestId("provenance-note").textContent).toContain("Reads as machine output.");
  });

  it("shows the agent host a person decided from as its own element, never in the note", () => {
    render(
      <ProvenanceCard
        provenance={{
          review_state: "rejected",
          by: "maria@bowrain.test",
          note: "Too formal.",
          agent_host: "claude-code",
        }}
      />,
    );
    expect(screen.getByTestId("provenance-note").textContent).toBe("NoteToo formal.");
    expect(screen.getByTestId("provenance-agent-host").textContent).toContain("claude-code");
  });

  it("shows a kind it has no phrase for as recorded, and is left out with nothing recorded", () => {
    const { container, rerender } = render(
      <ProvenanceCard provenance={{ origin: { kind: "import" } }} />,
    );
    expect(screen.getByTestId("provenance-origin").textContent).toContain("import");
    rerender(<ProvenanceCard provenance={{}} />);
    expect(container.innerHTML).toBe("");
    rerender(<ProvenanceCard provenance={{ origin: { timestamp: "2026-08-30T09:12:00Z" } }} />);
    expect(container.innerHTML).toBe("");
  });

  it("draws a note the host keeps beside the decision, and lets the decision's own note win", () => {
    const { unmount } = render(
      <ProvenanceCard
        provenance={{ origin: { kind: "human" } }}
        note="Legal asked for this wording."
      />,
    );
    expect(screen.getByTestId("provenance-note").textContent).toContain(
      "Legal asked for this wording.",
    );
    unmount();
    render(
      <ProvenanceCard
        provenance={{ review_state: "approved", note: "Approved as written." }}
        note="Legal asked for this wording."
      />,
    );
    expect(screen.getByTestId("provenance-note").textContent).toContain("Approved as written.");
  });

  it("shows a decision's reasons as phrases beside its note", () => {
    render(
      <ProvenanceCard
        provenance={{
          review_state: "rejected",
          note: "Reads as machine output.",
          reasons: ["meaning", "tone"],
        }}
      />,
    );
    const reasons = screen.getByTestId("provenance-reasons").textContent ?? "";
    expect(reasons).toContain("Meaning");
    expect(reasons).toContain("Tone");
    expect(reasons).not.toContain("meaning");
    expect(screen.getByTestId("provenance-note").textContent).toContain("Reads as machine output.");
  });

  it("has a phrase for every reason code a decision may carry", () => {
    for (const code of DECISION_REASONS) {
      const label = reasonLabel(code);
      expect(label, code).not.toBe(code);
      expect(label.length, code).toBeGreaterThan(0);
    }
  });

  it("reads the same words for the same kinds and states everywhere", () => {
    expect(originLabel("memory")).toBe("Recycled from content memory");
    expect(originLabel("nonsense")).toBeUndefined();
    expect(decisionLabel("rejected")).toBe("Rejected");
    expect(decisionLabel("")).toBeUndefined();
  });
});
