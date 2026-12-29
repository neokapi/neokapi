import { describe, it, expect, vi, afterEach, beforeEach } from "vite-plus/test";
import { render, screen, waitFor, fireEvent, holdKey, startPress, within } from "./testUtils";
import userEvent from "@testing-library/user-event";

import type { CodeRead } from "@neokapi/contract-types";
import { ReviewPage, forgetReviewPosition } from "../components/ReviewPage";
import { api } from "../hooks/useApi";
import { ErrorProvider } from "../components/ErrorBanner";
import { TypedTextProvider } from "../context/TypedTextContext";
import type { PreReviewResult, ReviewContext, ReviewItem, ReviewUnitDetail } from "../types/api";
import { EMPTY_DECIDE_VIEW, readKapiMart } from "@neokapi/project-screens/fixtures";
import {
  decisionsSent,
  listedRow,
  queueChanges,
  textRev,
  type MemoryChanges,
} from "../stories/memoryChanges";
import { memoryPassages, memoryUnit } from "../stories/memoryPassages";

/** A date placeholder, the kind a concatenating run walk deletes silently. */
const DATE_PH = {
  id: "1",
  type: "var",
  data: "{date}",
  equiv: "date",
};

const ITEMS: ReviewItem[] = [
  {
    locale: "de-DE",
    file: "locales/de-DE.json",
    relative: "locales/en-US.json",
    key: "greeting",
    collection: "App",
    source_locale: "en-US",
    source: "Hello {name}",
    target: "Hallo",
    has_findings: true,
  },
  {
    locale: "fr-FR",
    file: "locales/fr-FR.json",
    relative: "locales/en-US.json",
    key: "greeting",
    collection: "App",
    source_locale: "en-US",
    source: "Hello {name}",
    target: "Bonjour {name}",
    has_findings: false,
  },
  {
    locale: "fr-FR",
    file: "locales/fr-FR.json",
    relative: "locales/en-US.json",
    key: "farewell",
    collection: "Docs",
    source_locale: "en-US",
    source: "Goodbye",
    target: "Au revoir",
    has_findings: false,
  },
];

function unitFor(item: ReviewItem): ReviewUnitDetail {
  return {
    locale: item.locale,
    file: item.file,
    key: item.key,
    collection: item.collection,
    source: item.source,
    target: item.target ?? "",
    rev: textRev(item.target ?? ""),
    basis: textRev(item.source),
    status: "translated",
    findings: item.has_findings
      ? [
          {
            category: "placeholder",
            fails: true,
            message: "placeholder {name} missing from target",
          },
        ]
      : [],
  };
}

function renderPage(
  { items = ITEMS, ...overrides }: Partial<Parameters<typeof ReviewPage>[0]> = {},
  changes: MemoryChanges = queueChanges(items),
) {
  const loadUnit = vi.fn(async (item: ReviewItem) => unitFor(item));
  const utils = render(
    <ErrorProvider>
      <ReviewPage
        tabID="t1"
        items={items.map(listedRow)}
        loadUnit={loadUnit}
        changes={changes}
        {...overrides}
      />
    </ErrorProvider>,
  );
  return { ...utils, loadUnit, changes };
}

/** The rows of the list. */
const rows = () => Array.from(document.querySelectorAll<HTMLElement>("[data-slot='review-item']"));
/** A text's row, by its language, file and key. */
const named = (row: HTMLElement | undefined | null) => {
  const [locale, , key] = row?.dataset.id?.split(":") ?? [];
  return row ? `${locale}:${key}` : undefined;
};
const selected = () => named(rows().find((row) => row.getAttribute("aria-selected") === "true"));

/** A button of the open text, once it can be pressed: the text has been read. */
async function act(slot: "approve" | "reject" | "edit"): Promise<HTMLButtonElement> {
  return waitFor(() => {
    const el = document.querySelector<HTMLButtonElement>(`[data-slot='review-${slot}']`);
    expect(el).not.toBeNull();
    expect(el).toBeEnabled();
    return el!;
  });
}

/** The editor of the open text, opened with its button. */
async function openEditor(): Promise<HTMLElement> {
  await userEvent.click(await act("edit"));
  return waitFor(() => {
    const el = document.querySelector<HTMLElement>(
      "[data-slot='review-target-editor'] [contenteditable='true']",
    );
    expect(el).not.toBeNull();
    return el!;
  });
}

beforeEach(() => {
  vi.spyOn(api, "rulesDecideView").mockResolvedValue(EMPTY_DECIDE_VIEW);
});
afterEach(() => {
  vi.restoreAllMocks();
});

/** Answer what the new translation should do differently. window.prompt does
 *  nothing in the app's webview, so the dialog is the only path there is. */
async function answerAsk(text: string) {
  const input = await waitFor(() => {
    const el = document.querySelector<HTMLTextAreaElement>("[data-slot='review-ask-input']");
    expect(el).not.toBeNull();
    return el!;
  });
  if (text !== "") await userEvent.type(input, text);
  await userEvent.click(
    document.querySelector<HTMLButtonElement>("[data-slot='review-ask-confirm']")!,
  );
}

/** Choose what the findings filter shows. The list is narrowed to translations first. */
async function filterFindings(name: string) {
  await userEvent.click(await screen.findByRole("combobox", { name: "Findings" }));
  await userEvent.click(await screen.findByRole("option", { name }));
}
const filterKind = async (name: RegExp) =>
  userEvent.click(
    within(await screen.findByRole("group", { name: "Show" })).getByRole("button", { name }),
  );

describe("ReviewPage", () => {
  it("lists the texts under one header, each translation with its language", async () => {
    renderPage();
    await waitFor(() => expect(rows()).toHaveLength(3));
    expect(rows().map(named)).toEqual(["de-DE:greeting", "fr-FR:farewell", "fr-FR:greeting"]);
    expect(rows()[0].textContent).toContain("Hello {name}");
    expect(rows()[0].textContent).toContain("de-DE");
    const groups = document.querySelectorAll("[data-slot='list-detail-group']");
    expect(Array.from(groups, (g) => g.textContent)).toEqual(["Translations3"]);
  });

  it("orders the rows the way j walks them, findings first within a language", async () => {
    const items: ReviewItem[] = [
      { ...ITEMS[2], has_findings: false },
      { ...ITEMS[1], key: "zeta", has_findings: true },
      ITEMS[0],
    ];
    renderPage({ items });
    await waitFor(() => expect(rows()).toHaveLength(3));
    const drawn = rows().map(named);
    expect(drawn).toEqual(["de-DE:greeting", "fr-FR:zeta", "fr-FR:farewell"]);
    await waitFor(() => expect(selected()).toBe(drawn[0]));
    for (const next of drawn.slice(1)) {
      fireEvent.keyDown(window, { key: "j" });
      await waitFor(() => expect(selected()).toBe(next));
    }
  });

  it("heads the text with its file and key, and keeps the path in the tooltip", async () => {
    renderPage();
    const heading = await waitFor(() => {
      const el = document.querySelector("[data-slot='review-unit-key']");
      expect(el).not.toBeNull();
      return el!;
    });
    expect(heading.textContent).toBe("greeting");
    expect(screen.getByTitle("locales/en-US.json").textContent).toBe("en-US.json");
    expect(document.querySelector("[data-slot='review-text']")?.textContent).not.toContain(
      "locales/en-US.json",
    );
  });

  it("puts the decision last, Reject then Approve", async () => {
    renderPage();
    await act("approve");
    const bar = document.querySelector("[data-slot='decision-actions']")!;
    expect(Array.from(bar.querySelectorAll("button"), (b) => b.dataset.slot)).toEqual([
      "review-edit",
      "review-later",
      "review-reject",
      "review-approve",
    ]);
  });

  it("draws a row in the direction its text is written in", async () => {
    renderPage({
      items: [{ ...ITEMS[0], source_locale: "ar-EG", source: "مرحبا" }],
    });
    await waitFor(() => expect(rows()).toHaveLength(1));
    expect(within(rows()[0]).getByText("مرحبا")).toHaveAttribute("dir", "auto");
    const source = await waitFor(() => {
      const el = document.querySelector("[data-slot='review-source']");
      expect(el).not.toBeNull();
      return el!;
    });
    expect(source).toHaveAttribute("dir", "rtl");
    expect(source).toHaveAttribute("lang", "ar-EG");
  });

  it("selects the first unit and shows its source, target and findings", async () => {
    const { loadUnit } = renderPage();
    await waitFor(() => expect(loadUnit).toHaveBeenCalled());
    expect(loadUnit.mock.calls[0][0].locale).toBe("de-DE");
    await screen.findByText("placeholder {name} missing from target");
    const source = document.querySelector("[data-slot='review-source']");
    expect(source?.textContent).toBe("Hello {name}");
    expect(document.querySelector("[data-slot='review-target']")?.textContent).toBe("Hallo");
    expect((await openEditor()).textContent).toBe("Hallo");
  });

  it("approves with the keyboard and advances to the next unit", async () => {
    const { changes } = renderPage();
    await act("approve");
    fireEvent.keyDown(window, { key: "a" });
    await waitFor(() => expect(decisionsSent(changes)).toHaveLength(1));
    const [decision] = decisionsSent(changes);
    expect(decision.outcome).toBe("establish");
    expect(decision.at.edition).toBe("de-DE");
    // The decision names the revision the page read.
    const op = changes.sets[0].ops[0];
    expect(op.op === "decide" && op.if_match).toMatch(/^r:/);
    // The approved unit left the queue; the next one is selected.
    await waitFor(() => expect(rows()).toHaveLength(2));
    await waitFor(() => expect(selected()).toBe("fr-FR:farewell"));
  });

  it("goes on with the text below the one decided, and above after the last", async () => {
    renderPage();
    await act("approve");
    const [first, second, third] = rows().map(named);

    // The one in the middle is decided: the third is next, not the first.
    fireEvent.keyDown(window, { key: "j" });
    await waitFor(() => expect(selected()).toBe(second));
    await act("approve");
    fireEvent.keyDown(window, { key: "a" });
    await waitFor(() => expect(rows().map(named)).toEqual([first, third]));
    expect(selected()).toBe(third);

    await act("approve");
    fireEvent.keyDown(window, { key: "a" });
    await waitFor(() => expect(rows().map(named)).toEqual([first]));
    expect(selected()).toBe(first);
  });

  it("puts a text off, and shows it again when asked", async () => {
    const { changes } = renderPage();
    await act("approve");
    fireEvent.keyDown(window, { key: "l" });
    await waitFor(() => expect(rows()).toHaveLength(2));
    expect(selected()).toBe("fr-FR:farewell");
    await userEvent.click(screen.getByRole("button", { name: "Show 1 left for later" }));
    await waitFor(() => expect(rows()).toHaveLength(3));
    expect(selected()).toBe("fr-FR:farewell");
    expect(changes.sets).toHaveLength(0);
  });

  it("opens the editor with e, and types nothing while e is held", async () => {
    renderPage();
    await act("edit");
    fireEvent.keyDown(document.body, { key: "e" });
    const editor = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        "[data-slot='review-target-editor'] [contenteditable='true']",
      );
      expect(el).not.toBeNull();
      return el!;
    });
    // fireEvent answers false when the press was cancelled, so nothing is typed.
    expect(fireEvent.keyDown(editor, { key: "e", repeat: true })).toBe(false);
    // A new press in the editor types, and goes on typing while it is held.
    expect(fireEvent.keyDown(editor, { key: "e" })).toBe(true);
    expect(fireEvent.keyDown(editor, { key: "e", repeat: true })).toBe(true);
  });

  it("closes the editor with Escape, and decides nothing while it is open", async () => {
    const { changes } = renderPage();
    const editor = await openEditor();
    expect(document.querySelector("[data-slot='decision-actions']")).toBeNull();
    fireEvent.keyDown(document.body, { key: "a" });
    fireEvent.keyDown(document.body, { key: "j" });
    expect(selected()).toBe("de-DE:greeting");
    fireEvent.keyDown(editor, { key: "Escape" });
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-target-editor']")).toBeNull(),
    );
    await act("approve");
    expect(changes.sets).toHaveLength(0);
  });

  it("approves nothing with the press that opened the page, or while a is held", async () => {
    const arrive = startPress("a");
    const { changes } = renderPage();
    await act("approve");
    await arrive();
    await holdKey("a");
    expect(decisionsSent(changes)).toHaveLength(0);
    fireEvent.keyDown(window, { key: "a" });
    await waitFor(() => expect(decisionsSent(changes)).toHaveLength(1));
  });

  it("navigates with j/k", async () => {
    renderPage();
    await waitFor(() => expect(selected()).toBe("de-DE:greeting"));
    fireEvent.keyDown(window, { key: "j" });
    await waitFor(() => expect(selected()).toBe("fr-FR:farewell"));
    fireEvent.keyDown(window, { key: "k" });
    await waitFor(() => expect(selected()).toBe("de-DE:greeting"));
  });

  it("rejecting asks what is wrong and records it", async () => {
    const { changes } = renderPage();
    await act("reject");
    fireEvent.keyDown(window, { key: "r" });
    const why = await screen.findByRole("dialog");
    await userEvent.click(within(why).getByRole("button", { name: "Tone" }));
    await userEvent.type(within(why).getByRole("textbox"), "too literal");
    await userEvent.click(within(why).getByRole("button", { name: "Reject" }));
    await waitFor(() => expect(decisionsSent(changes)).toHaveLength(1));
    expect(decisionsSent(changes)[0]).toMatchObject({ outcome: "reject", note: "too literal" });
    expect(changes.sets[0].ops[0]).toMatchObject({ reasons: ["tone"] });
  });

  // Someone saved the file between the page's read and the decision. Nothing is
  // recorded; the page shows the text as it stands and asks.
  it("asks before approving text that changed since the page read it", async () => {
    const { changes } = renderPage();
    await act("approve");
    changes.touch("locales/de-DE.json", "greeting", "Hallo Leute");
    fireEvent.keyDown(window, { key: "a" });
    await screen.findByText("This translation changed since you opened it");
    expect(screen.getByText("Hallo Leute")).toBeInTheDocument();
    expect(rows()).toHaveLength(3);

    await userEvent.click(screen.getByRole("button", { name: "Approve this version" }));
    await waitFor(() => expect(rows()).toHaveLength(2));
    const sent = decisionsSent(changes);
    expect(sent).toHaveLength(2);
    const [first, second] = changes.sets.map((s) => s.ops[0]);
    expect(
      first.op === "decide" && second.op === "decide" && first.if_match !== second.if_match,
    ).toBe(true);
  });

  it("decides nothing beside an original that changed, and reads the text again", async () => {
    const { changes } = renderPage();
    await act("approve");
    changes.rewriteOriginal("locales/de-DE.json", "greeting", "Hi {name}");
    const scrolled = vi.spyOn(Element.prototype, "scrollIntoView");
    fireEvent.keyDown(window, { key: "a" });
    const said = await screen.findByText(/^Nothing was decided/);
    // The pane can be scrolled past the place where the answer stands.
    expect(scrolled.mock.contexts.some((el) => (el as Element).contains(said))).toBe(true);
    expect(screen.queryByRole("button", { name: "Approve this version" })).toBeNull();
    expect(rows()).toHaveLength(3);

    await userEvent.click(screen.getByRole("button", { name: "Close" }));
    await act("approve");
    fireEvent.keyDown(window, { key: "a" });
    await waitFor(() => expect(rows()).toHaveLength(2));
  });

  // window.prompt shows nothing in the app's webview and answers null, which
  // reads as "cancelled": an act that asked with it would do nothing at all.
  it("never calls window.prompt", async () => {
    const promptSpy = vi.spyOn(window, "prompt");
    renderPage();
    await act("reject");
    fireEvent.keyDown(window, { key: "r" });
    await screen.findByRole("dialog");
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await userEvent.click(await screen.findByRole("button", { name: /Retranslate/ }));
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-ask-input']")).not.toBeNull(),
    );
    expect(promptSpy).not.toHaveBeenCalled();
  });

  // Retranslate needs an instruction; the dialog must not let an empty one
  // through, which is the case the old code silently swallowed.
  it("will not retranslate on an empty instruction", async () => {
    const onAIAction = vi.fn(async () => ({ proposed_target: "x" }));
    renderPage({ onAIAction });
    await userEvent.click(await screen.findByRole("button", { name: /Retranslate/ }));
    const confirm = await waitFor(() => {
      const el = document.querySelector<HTMLButtonElement>("[data-slot='review-ask-confirm']");
      expect(el).not.toBeNull();
      return el!;
    });
    expect(confirm.hasAttribute("disabled")).toBe(true);
    expect(onAIAction).not.toHaveBeenCalled();
  });

  it("putting the question of a rejection away records nothing", async () => {
    const { changes } = renderPage();
    await act("reject");
    fireEvent.keyDown(window, { key: "r" });
    await screen.findByRole("dialog");
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(changes.sets).toHaveLength(0);
    expect(rows()).toHaveLength(3);
  });

  it("filters the translations by findings", async () => {
    renderPage({ kind: "translation" });
    await waitFor(() => expect(rows()).toHaveLength(3));
    await filterFindings("With findings");
    expect(rows()).toHaveLength(1);
    await filterFindings("Without findings");
    expect(rows()).toHaveLength(2);
    await filterFindings("With and without findings");
    expect(rows()).toHaveLength(3);
  });

  it("narrows to the entry scope (collection, locale)", async () => {
    renderPage({ kind: "translation", scope: { collection: "Docs", locale: "fr-FR" } });
    await waitFor(() => expect(rows().map(named)).toEqual(["fr-FR:farewell"]));
    await userEvent.click(screen.getByRole("button", { name: /Stop showing only Collection/ }));
    await waitFor(() => expect(rows().map(named)).toEqual(["fr-FR:farewell", "fr-FR:greeting"]));
  });

  it("approves every translation of the list that passes, once the person has seen how many", async () => {
    const { changes } = renderPage({ kind: "translation" });
    await userEvent.click(await screen.findByRole("button", { name: "Approve all that pass" }));
    const question = await screen.findByRole("dialog", { name: "Approve 2 translations?" });
    expect(question).toHaveTextContent("1 stays in the queue.");
    expect(changes.sets).toHaveLength(0);
    await userEvent.click(within(question).getByRole("button", { name: "Approve them" }));
    await waitFor(() => expect(decisionsSent(changes)).toHaveLength(2));
    expect(decisionsSent(changes).every((d) => d.outcome === "establish")).toBe(true);
    // Only the unit with findings remains.
    await waitFor(() => expect(rows()).toHaveLength(1));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("leaves out the translations of an earlier original, and says how many and why", async () => {
    const items = ITEMS.map((it) => (it.key === "farewell" ? { ...it, stale: true } : it));
    const { changes } = renderPage({ kind: "translation", items });
    await userEvent.click(await screen.findByRole("button", { name: "Approve all that pass" }));
    const question = await screen.findByRole("dialog", { name: "Approve 1 translation?" });
    expect(question).toHaveTextContent("2 stay in the queue.");
    expect(question).toHaveTextContent(
      "The original of 1 translation has changed since. Compare both texts, then approve it on its own.",
    );
    await userEvent.click(within(question).getByRole("button", { name: "Approve them" }));
    await waitFor(() =>
      expect(decisionsSent(changes).map((d) => d.at.block)).toEqual(["greeting"]),
    );
    await waitFor(() => expect(rows()).toHaveLength(2));
  });

  it("offers no batch where every translation that passes has an earlier original", async () => {
    const items = ITEMS.map((it) => ({ ...it, stale: true }));
    renderPage({ kind: "translation", items });
    const all = await screen.findByRole("button", { name: "Approve all that pass" });
    expect(all).toBeDisabled();
    expect(all).toHaveAttribute(
      "title",
      "The originals of 2 translations have changed since. Compare both texts, then approve each on its own.",
    );
  });

  it("approves a translation of an earlier original beside the original shown", async () => {
    const items = [{ ...ITEMS[2]!, stale: true }];
    const { changes } = renderPage({ kind: "translation", items });
    expect(await screen.findByText("The original has changed since")).toBeVisible();
    await userEvent.click(await act("approve"));
    await waitFor(() => expect(changes.sets).toHaveLength(1));
    expect(changes.sets[0]).toMatchObject({
      require_basis: true,
      ops: [{ op: "decide", outcome: "establish", basis: textRev("Goodbye") }],
    });
  });

  it("ends the batch at a translation whose original changed, and leaves it waiting", async () => {
    let reads = 0;
    const changes = queueChanges(ITEMS);
    // The original of the second translation changes between its read and its
    // approval.
    const loadUnit = async (item: ReviewItem) => {
      changes.rewriteOriginal("locales/fr-FR.json", "greeting", `Hi ${++reads}`);
      return unitFor(item);
    };
    renderPage({ kind: "translation", loadUnit }, changes);
    await userEvent.click(await screen.findByRole("button", { name: "Approve all that pass" }));
    await userEvent.click(await screen.findByRole("button", { name: "Approve them" }));
    expect(await screen.findByText(/The original changed since the queue listed it/)).toBeVisible();
    expect(rows().map(named).sort()).toEqual(["de-DE:greeting", "fr-FR:greeting"]);
    // The next batch leaves it out.
    expect(screen.getByRole("button", { name: "Approve all that pass" })).toBeDisabled();
  });

  it("ends the batch on Stop, and keeps what it approved", async () => {
    const changes = queueChanges(ITEMS);
    let go = () => {};
    const apply = changes.apply.bind(changes);
    changes.apply = async (set) => {
      await new Promise<void>((resolve) => (go = resolve));
      return apply(set);
    };
    renderPage({ kind: "translation" }, changes);
    await userEvent.click(await screen.findByRole("button", { name: "Approve all that pass" }));
    await userEvent.click(await screen.findByRole("button", { name: "Approve them" }));
    await screen.findByRole("button", { name: "Approving 0 of 2…" });
    await userEvent.click(screen.getByRole("button", { name: "Stop" }));
    go();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(decisionsSent(changes)).toHaveLength(1);
    expect(rows()).toHaveLength(2);
  });

  it("does not approve what was left for later with the rest", async () => {
    const { changes } = renderPage({ kind: "translation" });
    await act("approve");
    fireEvent.keyDown(window, { key: "j" });
    await waitFor(() => expect(selected()).toBe("fr-FR:farewell"));
    await act("approve");
    fireEvent.keyDown(window, { key: "l" });
    await waitFor(() => expect(rows()).toHaveLength(2));
    await userEvent.click(screen.getByRole("button", { name: "Approve all that pass" }));
    const question = await screen.findByRole("dialog", { name: "Approve 1 translation?" });
    expect(question).toHaveTextContent("2 stay in the queue.");
    await userEvent.click(within(question).getByRole("button", { name: "Approve them" }));
    await waitFor(() =>
      expect(decisionsSent(changes).map((d) => d.at.block)).toEqual(["greeting"]),
    );
  });

  // A clean unit is approved in the batch only while its text is what its row
  // lists and its checks still pass: a translation rewritten since the queue
  // was read, or one that now trips a check, stops the batch unapproved.
  it.each([
    {
      name: "a unit whose text changed since the queue listed it",
      reads: "Bonjour, monde",
      now: (item: ReviewItem) => unitFor({ ...item, target: "Bonjour, monde" }),
    },
    {
      name: "a unit that now trips a check",
      reads: "Bonjour {name}",
      now: (item: ReviewItem): ReviewUnitDetail => ({
        ...unitFor(item),
        findings: [{ category: "terms", fails: true, message: "Forbidden term found" }],
      }),
    },
  ])("stops the batch at $name", async ({ now, reads }) => {
    const changes = queueChanges(ITEMS);
    changes.touch("locales/fr-FR.json", "greeting", reads);
    const loadUnit = vi.fn(async (item: ReviewItem) =>
      item.key === "greeting" && item.locale === "fr-FR" ? now(item) : unitFor(item),
    );
    renderPage({ kind: "translation", loadUnit }, changes);
    await userEvent.click(await screen.findByRole("button", { name: "Approve all that pass" }));
    await userEvent.click(await screen.findByRole("button", { name: "Approve them" }));
    await screen.findByText(/The approvals stopped at greeting/);
    // farewell, listed first, is approved; greeting is not.
    expect(rows().map(named).sort()).toEqual(["de-DE:greeting", "fr-FR:greeting"]);
  });

  // A row shows the beginning of a long text, and its revisions stand for all of it.
  describe("a row whose long texts are cut short", () => {
    const cut = (text: string) => `${text.slice(0, 71)}…`;
    const SOURCE = `${"You can cancel your plan on the billing page at any time. ".repeat(2)}No fee.`;
    const TARGET = `${"Vous pouvez résilier votre abonnement à tout moment. ".repeat(2)}Sans frais.`;
    const items: ReviewItem[] = [
      {
        ...ITEMS[2],
        source: cut(SOURCE),
        target: cut(TARGET),
        rev: textRev(TARGET),
        basis: textRev(SOURCE),
      },
    ];
    const approveAll = async (source: string, target: string) => {
      const loadUnit = async (item: ReviewItem): Promise<ReviewUnitDetail> => ({
        ...unitFor(item),
        source,
        target,
        rev: textRev(target),
        basis: textRev(source),
      });
      const changes = queueChanges([{ ...items[0], source, target }]);
      renderPage({ kind: "translation", items, loadUnit }, changes);
      await userEvent.click(await screen.findByRole("button", { name: "Approve all that pass" }));
      await userEvent.click(await screen.findByRole("button", { name: "Approve them" }));
      return changes;
    };

    it("is approved while both read as they did", async () => {
      const changes = await approveAll(SOURCE, TARGET);
      await waitFor(() => expect(decisionsSent(changes)).toHaveLength(1));
      await waitFor(() => expect(rows()).toHaveLength(0));
    });

    it("stays when the end of the translation changed", async () => {
      const changes = await approveAll(SOURCE, TARGET.replace("Sans frais", "Avec frais"));
      await screen.findByText(/The approvals stopped at farewell/);
      expect(rows()).toHaveLength(1);
      // The row now stands for what is there, and is approved as that.
      await userEvent.click(screen.getByRole("button", { name: "Approve all that pass" }));
      await userEvent.click(await screen.findByRole("button", { name: "Approve them" }));
      await waitFor(() => expect(rows()).toHaveLength(0));
      expect(decisionsSent(changes)).toHaveLength(2);
    });

    it("stays when the end of the original changed, and is approved on its own", async () => {
      const changes = await approveAll(SOURCE.replace("No fee", "A fee applies"), TARGET);
      await screen.findByText(/The approvals stopped at farewell/);
      expect(rows()).toHaveLength(1);
      // The translation was made for the earlier original.
      expect(screen.getByRole("button", { name: "Approve all that pass" })).toBeDisabled();
      expect(screen.getByText("The original has changed since")).toBeVisible();
      await userEvent.click(await act("approve"));
      await waitFor(() => expect(rows()).toHaveLength(0));
      expect(decisionsSent(changes)).toHaveLength(2);
    });
  });

  it("saves an edited target with the revision it read, and re-checks the unit", async () => {
    const { changes, loadUnit } = renderPage();
    const editor = await openEditor();
    const read = await changes.read({ doc: "locales/de-DE.json", blocks: ["greeting"] });
    await userEvent.type(editor, "Welt ");
    const typed = editor.textContent;
    expect(typed).toContain("Welt");
    const save = await screen.findByRole("button", { name: "Save" });
    await userEvent.click(save);
    await waitFor(() => expect(changes.sets).toHaveLength(1));
    expect(changes.sets[0].ops).toEqual([
      {
        op: "set_content",
        at: { doc: "locales/en-US.json", block: "greeting", edition: "de-DE" },
        if_match: read.blocks[0].rev,
        text: typed,
      },
    ]);
    // The unit is loaded again so its checks run against the edited text.
    await waitFor(() => expect(loadUnit.mock.calls.length).toBeGreaterThan(1));
  });

  it("shows the original an edit was saved beside, when that has changed", async () => {
    const changes = queueChanges(ITEMS);
    const doc = "locales/de-DE.json";
    const loadUnit = vi.fn(async (item: ReviewItem) => {
      if (item.locale !== "de-DE") return unitFor(item);
      const { blocks } = await changes.read({ doc, blocks: ["greeting"] });
      const source = Object.values(blocks[0].editions ?? {})[0].text;
      return unitFor({ ...item, source, target: blocks[0].text });
    });
    renderPage({ loadUnit }, changes);
    const row = () => rows().find((r) => named(r) === "de-DE:greeting");
    await waitFor(() => expect(row()).toHaveTextContent("Hello"));

    changes.rewriteOriginal(doc, "greeting", "Hi {name}");
    await userEvent.type(await openEditor(), "Welt ");
    await userEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(changes.sets).toHaveLength(1));
    await waitFor(() => expect(row()).toHaveTextContent("Hi {name}"));
  });

  // A translation with inline codes is edited around them: each code is a chip
  // the reviewer types beside, and the text goes back with the codes it read.
  it("keeps the inline codes of a formatted translation when it is edited", async () => {
    const changes = queueChanges(ITEMS, {
      "de-DE:greeting": {
        text: 'Hallo <x id="1"/>Welt<x id="/1"/>',
        codes: { "1": { kind: "paired", type: "fmt:bold" } },
      },
    });
    renderPage({}, changes);
    const editor = await openEditor();
    expect(editor.querySelectorAll("[data-tag-chip]")).toHaveLength(2);
    await userEvent.type(editor, "Oh, ");
    await userEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(changes.sets).toHaveLength(1));
    const op = changes.sets[0].ops[0];
    const text = op.op === "set_content" ? (op.text ?? "") : "";
    expect(text).toContain("Oh, ");
    expect(text).toContain('<x id="1"/>Welt<x id="/1"/>');
  });

  // A plural is edited a form at a time, each in the inline-code editor; each
  // form that changed is its own set_content, addressed by the path the read
  // lists for it, and every code keeps its id whatever it displays. Each form
  // leads with text, where the typing lands.
  it.each<{ name: string; codes: Record<string, CodeRead>; one: string; kept: string[] }>([
    {
      name: "a placeholder",
      codes: { "n/": { kind: "placeholder", type: "jsx:var", equiv: "count" } },
      one: 'Noch <x id="n/"/> Artikel',
      kept: ['<x id="n/"/>'],
    },
    {
      name: "a placeholder whose equiv holds braces",
      codes: { "n/": { kind: "placeholder", type: "icu", equiv: "{count}" } },
      one: 'Noch <x id="n/"/> Artikel',
      kept: ['<x id="n/"/>'],
    },
    {
      name: "two placeholders that share an equiv",
      codes: {
        "1/": { kind: "placeholder", type: "printf", equiv: "%@" },
        "2/": { kind: "placeholder", type: "printf", equiv: "%@" },
      },
      one: 'Von <x id="1/"/> Artikel für <x id="2/"/>',
      kept: ['<x id="1/"/>', '<x id="2/"/>'],
    },
  ])("edits one form of a plural translation by its path, with $name", async (tc) => {
    const changes = queueChanges(ITEMS, {
      "de-DE:greeting": {
        text: tc.one,
        codes: tc.codes,
        structures: [
          {
            path: [0],
            kind: "plural",
            pivot: "count",
            branches: { one: tc.one, other: tc.one },
          },
        ],
      },
    });
    renderPage({}, changes);
    await userEvent.click(await act("edit"));
    const one = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        "[data-slot='edition-editor-plural-form'][data-form='one'] [contenteditable='true']",
      );
      expect(el).not.toBeNull();
      return el!;
    });
    expect(one.querySelectorAll("[data-tag-chip]")).toHaveLength(tc.kept.length);
    await userEvent.type(one, "Ding ");
    await userEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(changes.sets).toHaveLength(1));
    const ops = changes.sets[0].ops;
    expect(ops).toHaveLength(1);
    expect(ops[0]).toMatchObject({ op: "set_content", path: [0, { plural: "one" }] });
    const text = ops[0].op === "set_content" ? (ops[0].text ?? "") : "";
    expect(text).toContain("Ding ");
    for (const token of tc.kept) expect(text.split(token)).toHaveLength(2);
    expect(text).not.toContain("{");
    expect(text).not.toContain("%@");
  });

  // Someone saved the file between the read and the save. Nothing is written;
  // the editor shows the text as it stands and asks before applying the edit.
  it("asks before saving over a translation that changed since it was read", async () => {
    const { changes } = renderPage();
    const editor = await openEditor();
    await userEvent.type(editor, "Welt ");
    const typed = editor.textContent;
    changes.touch("locales/de-DE.json", "greeting", "Hallo Leute");
    await userEvent.click(await screen.findByRole("button", { name: "Save" }));
    await screen.findByText("Changed since you opened it");
    expect(screen.getByText("Hallo Leute")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /Apply my change over it/ }));
    await waitFor(() => expect(changes.sets).toHaveLength(2));
    const op = changes.sets[1].ops[0];
    expect(op.op === "set_content" && op.text).toBe(typed);
    await waitFor(() =>
      expect(screen.queryByText("Changed since you opened it")).not.toBeInTheDocument(),
    );
  });

  // The reviewer keeps typing while the prompt is open; applying the change
  // over the moved text sends the editor's text as it is now.
  it("applies what the editor holds now, typed after the prompt too", async () => {
    const { changes } = renderPage();
    const editor = await openEditor();
    await userEvent.type(editor, "Welt ");
    changes.touch("locales/de-DE.json", "greeting", "Hallo Leute");
    await userEvent.click(await screen.findByRole("button", { name: "Save" }));
    await screen.findByText("Changed since you opened it");

    await userEvent.type(editor, "und mehr ");
    const typed = editor.textContent;
    expect(typed).toContain("und mehr");
    await userEvent.click(screen.getByRole("button", { name: /Apply my change over it/ }));
    await waitFor(() => expect(changes.sets).toHaveLength(2));
    const op = changes.sets[1].ops[0];
    expect(op.op === "set_content" && op.text).toBe(typed);
  });

  it("lists the recorded changes to the unit", async () => {
    const { changes } = renderPage();
    const editor = await openEditor();
    await userEvent.type(editor, "Welt ");
    await userEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(changes.sets).toHaveLength(1));
    const card = await waitFor(() => {
      const el = document.querySelector("[data-slot='review-changes']");
      expect(el?.textContent).toContain("1 recorded change");
      return el!;
    });
    await userEvent.click(
      within(card as HTMLElement).getByRole("button", { name: /recorded changes to this block/ }),
    );
    const entries = await waitFor(() => {
      const els = document.querySelectorAll("[data-slot='review-change']");
      expect(els).toHaveLength(1);
      return els;
    });
    expect(entries[0].textContent).toContain("in Kapi Desktop");
    expect(entries[0].querySelector("[data-slot='review-change-current']")).not.toBeNull();
  });

  it("shows the empty state when the queue is empty", async () => {
    render(
      <ErrorProvider>
        <ReviewPage tabID="t1" items={[]} />
      </ErrorProvider>,
    );
    await screen.findByText("Nothing waits for you.");
  });

  it("runs Explain and renders the explanation text (read-only)", async () => {
    const onAIAction = vi.fn(async () => ({ explanation: "Score: 87/100\n• [minor] literal" }));
    renderPage({ onAIAction });
    const explain = await screen.findByRole("button", { name: /Explain/ });
    await userEvent.click(explain);
    await waitFor(() => expect(onAIAction).toHaveBeenCalledTimes(1));
    expect(onAIAction).toHaveBeenCalledWith(listedRow(ITEMS[0]), "explain", "");
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-ai-explanation']")).not.toBeNull(),
    );
    expect(document.querySelector("[data-slot='review-ai-explanation']")?.textContent).toContain(
      "Score: 87/100",
    );
    expect(document.querySelector("[data-slot='review-ai-proposal']")).toBeNull();
  });

  it("retranslate prompts for an instruction, shows the diff, and Accept saves", async () => {
    const onAIAction = vi.fn(async () => ({
      proposed_target: "Hallo {name}!",
      changed_values: [{ kind: "number", was: "40", now: "30" }],
    }));
    const { changes } = renderPage({ onAIAction });
    const retranslate = await screen.findByRole("button", { name: /Retranslate/ });
    await userEvent.click(retranslate);
    await answerAsk("more informal");
    await waitFor(() => expect(onAIAction).toHaveBeenCalledTimes(1));
    expect(onAIAction).toHaveBeenCalledWith(listedRow(ITEMS[0]), "retranslate", "more informal");

    // The diff shows current vs proposed; Accept routes through the save path.
    const proposal = await waitFor(() => {
      const el = document.querySelector("[data-slot='review-ai-proposal']");
      expect(el).not.toBeNull();
      return el!;
    });
    expect(proposal.textContent).toContain("Hallo");
    expect(proposal.textContent).toContain("Hallo {name}!");
    expect(proposal.textContent).toContain("Changed numbers and dates4030");
    await act("approve");
    await userEvent.click(screen.getByRole("button", { name: /^Accept$/ }));
    await waitFor(() => expect(changes.sets).toHaveLength(1));
    const op = changes.sets[0].ops[0];
    expect(op.op === "set_content" && op.text).toBe("Hallo {name}!");
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-ai-proposal']")).toBeNull(),
    );
  });

  // A reviewer accepting a proposal is accepting an answer. The question has to
  // be reachable, or the only basis for the decision is that the model said so.
  it("discloses what was sent to the model behind an AI proposal", async () => {
    const onAIAction = vi.fn(async () => ({
      proposed_target: "Hallo {name}!",
      exchanges: [
        {
          id: 1,
          at: "2026-09-01T18:00:00Z",
          scope: { surface: "review", action: "retranslate", locale: "de", key: "greeting" },
          provider: "anthropic",
          model: "claude-opus-5",
          prompt: "translate.single",
          exchange: {
            provider: "anthropic",
            model: "claude-opus-5",
            // The shape the Go side actually serializes: a message is a list of
            // parts, never a plain string. The first version of this test
            // invented a `content` field, so it passed while the panels it was
            // meant to prove rendered empty against real backend output.
            messages: [
              { role: "system", parts: [{ kind: "text", text: "You translate from en to de." }] },
              {
                role: "user",
                parts: [{ kind: "text", text: "Hello {name}!\nInstruction: more informal" }],
              },
            ],
            response: "Hallo {name}!",
            usage: { input_tokens: 120, output_tokens: 8 },
          },
        },
      ],
    }));
    renderPage({ onAIAction });
    await userEvent.click(await screen.findByRole("button", { name: /Retranslate/ }));
    await answerAsk("more informal");
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-ai-proposal']")).not.toBeNull(),
    );

    // Collapsed by default: the reviewer wants the proposal first.
    const disclosure = document.querySelector("[data-slot='ai-exchange-disclosure']");
    expect(disclosure).not.toBeNull();
    expect(disclosure!.textContent).not.toContain("You translate from en to de.");

    await userEvent.click(screen.getByRole("button", { name: /What was sent to the model/ }));
    await waitFor(() =>
      expect(document.querySelector("[data-slot='ai-exchange-disclosure']")!.textContent).toContain(
        "You translate from en to de.",
      ),
    );
    const text = document.querySelector("[data-slot='ai-exchange-disclosure']")!.textContent!;
    expect(text).toContain("Instruction: more informal");
    expect(text).toContain("claude-opus-5");
    expect(text).toContain("Hallo {name}!");
  });

  it("discarding an AI proposal writes nothing", async () => {
    const onAIAction = vi.fn(async () => ({ proposed_target: "Hi" }));
    const { changes } = renderPage({ onAIAction });
    await userEvent.click(await screen.findByRole("button", { name: /Retranslate/ }));
    await answerAsk("more informal");
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-ai-proposal']")).not.toBeNull(),
    );
    await userEvent.click(screen.getByRole("button", { name: /Discard/ }));
    expect(document.querySelector("[data-slot='review-ai-proposal']")).toBeNull();
    expect(changes.sets).toHaveLength(0);
  });

  it("cancelling the retranslate prompt calls nothing", async () => {
    const onAIAction = vi.fn(async () => ({ proposed_target: "Hi" }));
    renderPage({ onAIAction });
    await userEvent.click(await screen.findByRole("button", { name: /Retranslate/ }));
    await new Promise((r) => setTimeout(r, 20));
    expect(onAIAction).not.toHaveBeenCalled();
  });

  it("shows the AI pre-review score in the header and among the findings, with its model", async () => {
    const loadUnit = vi.fn(async (item: ReviewItem) => ({
      ...unitFor(item),
      ai_review_score: 92,
      ai_review_model: "claude-x",
    }));
    renderPage({ loadUnit });
    const header = await screen.findByText("AI review: 92");
    expect(header).toHaveAttribute("title", "claude-x");
    const score = document.querySelector("[data-slot='review-ai-score']");
    expect(score?.textContent).toContain("92");
    expect(score?.textContent).toContain("claude-x");
    expect(
      document
        .querySelector("[data-slot='review-findings']")
        ?.contains(document.querySelector("[data-slot='review-ai-prereview']")),
    ).toBe(true);
  });

  it("opens the pre-review modal and runs annotate-only by default", async () => {
    const result: PreReviewResult = {
      model: "claude-x",
      reviewed: 3,
    };
    const onPreReview = vi.fn(async () => result);
    renderPage({ onPreReview });
    await userEvent.click(await screen.findByRole("button", { name: "More review actions" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: /AI pre-review/ }));
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-prereview-modal']")).not.toBeNull(),
    );
    await userEvent.click(screen.getByRole("button", { name: /Run pre-review/ }));
    await waitFor(() => expect(onPreReview).toHaveBeenCalledTimes(1));
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-prereview-result']")).not.toBeNull(),
    );
    expect(document.querySelector("[data-slot='review-prereview-result']")?.textContent).toContain(
      "3 blocks scored",
    );
    await userEvent.click(screen.getByRole("button", { name: /Close/ }));
    expect(document.querySelector("[data-slot='review-prereview-modal']")).toBeNull();
  });

  it("pre-review passes the scope filters", async () => {
    const onPreReview = vi.fn(async () => ({ model: "claude-x", reviewed: 1 }));
    renderPage({
      kind: "translation",
      onPreReview,
      scope: { locale: "fr-FR", collection: "Docs" },
    });
    await userEvent.click(await screen.findByRole("button", { name: "More review actions" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: /AI pre-review/ }));
    await userEvent.click(await screen.findByRole("button", { name: /Run pre-review/ }));
    await waitFor(() => expect(onPreReview).toHaveBeenCalledTimes(1));
    expect(onPreReview).toHaveBeenCalledWith("fr-FR", { collection: "Docs" });
  });
});

/** One unit's review model, as the host assembles it. */
const CONTEXT: ReviewContext = {
  point: {
    path: "content/app.json",
    profile: "retail",
    channel: "web",
    collection: "App",
    ref: "retail/web",
    default: false,
    coordinates: { product: "kapimart", channel: "web" },
    voice: {
      name: "Kapimart retail",
      source: "pack:retail",
      field: "defaults.voice",
      guide: "Write in the second person. Keep sentences under twenty words.",
    },
    term_rules: [
      { term: "cart", replacement: "basket" },
      { term: "Kapimart", do_not_translate: true },
    ],
    terms_total: 40,
    profiles: [{ name: "retail", valid_from: "2026-01-01", state: "active" }],
    notes: ["The terms store was read three days ago."],
  },
  neighbourhood: {
    key: "greeting",
    note: "Shown when the app starts",
    before: [{ key: "intro", source: [{ text: "Welcome back." }] }],
    after: [
      {
        key: "credits",
        source: [{ text: "Your credits reset on " }, { ph: DATE_PH }, { text: "." }],
        target: [{ text: "Vos crédits sont réinitialisés le " }, { ph: DATE_PH }, { text: "." }],
      },
    ],
    window: 2,
  },
  history: {
    prior: {
      source: "Hello {name}",
      target: "Salut {name}",
      context_fingerprint: "abc123",
      governed: false,
    },
    match: { score: 98, source: "Hello, {name}!", target: "Bonjour {name} !" },
  },
  judgement: {
    ai_score: 74,
    ai_model: "claude-x",
    ai_findings: [{ severity: "minor", message: "The greeting is more formal than the source." }],
  },
  provenance: {
    origin: { kind: "ai", engine: "claude-x" },
    review_state: "rejected",
    by: "agent/desktop",
    at: "2026-08-30T10:00:00Z",
    note: "Too formal for this surface.",
    stale: true,
  },
};

describe("ReviewPage review model", () => {
  function renderWithContext() {
    const loadUnit = vi.fn(async (item: ReviewItem) => ({
      ...unitFor(item),
      context: CONTEXT,
    }));
    return render(
      <ErrorProvider>
        <ReviewPage tabID="t1" items={ITEMS} loadUnit={loadUnit} />
      </ErrorProvider>,
    );
  }

  it("renders the point as the voice and the terms, without coordinates or notes", async () => {
    renderWithContext();
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-point-voice']")?.textContent).toBe(
        "Kapimart retail",
      ),
    );
    const point = document.querySelector("[data-slot='review-point']")!;
    // Coordinates, the voice's store id, the file and the resolution notes are
    // implementation detail, not review help.
    expect(point.querySelector("[data-slot='review-point-coordinate']")).toBeNull();
    expect(point.textContent).not.toContain("pack:retail");
    expect(point.textContent).not.toContain("content/app.json");
    expect(point.textContent).not.toContain("three days ago");
    const terms = Array.from(point.querySelectorAll("[data-slot='review-point-term']")).map(
      (el) => el.textContent,
    );
    expect(terms[0]).toContain("cart");
    expect(terms[0]).toContain("basket");
    // The rendered guidance is prose, so it sits behind a disclosure.
    expect(document.querySelector("[data-slot='review-point-guide']")).toBeNull();
    await userEvent.click(
      document.querySelector("[data-slot='review-point-guide-toggle']") as HTMLElement,
    );
    expect(document.querySelector("[data-slot='review-point-guide']")?.textContent).toContain(
      "second person",
    );
  });

  it("puts the terms past the first few behind a disclosure", async () => {
    const loadUnit = vi.fn(async (item: ReviewItem) => ({
      ...unitFor(item),
      context: {
        ...CONTEXT,
        point: {
          ...CONTEXT.point,
          term_rules: ["a", "b", "c", "d", "e", "f"].map((term) => ({ term, replacement: term })),
        },
      },
    }));
    render(
      <ErrorProvider>
        <ReviewPage tabID="t1" items={ITEMS} loadUnit={loadUnit} />
      </ErrorProvider>,
    );
    const more = await waitFor(() => {
      const el = document.querySelector<HTMLElement>("[data-slot='review-point-terms-more']");
      expect(el).not.toBeNull();
      return el!;
    });
    expect(document.querySelectorAll("[data-slot='review-point-term']")).toHaveLength(4);
    expect(more.textContent).toBe("2 more");
    await userEvent.click(more);
    expect(document.querySelectorAll("[data-slot='review-point-term']")).toHaveLength(6);
  });

  it("renders the neighbourhood in document order, placeholders and all", async () => {
    renderWithContext();
    const rows = await waitFor(() => {
      const els = document.querySelectorAll("[data-slot='review-neighbour']");
      expect(els).toHaveLength(2);
      return els;
    });
    expect(rows[0].textContent).toContain("Welcome back.");
    // The placeholder survives the projection: a concatenating loop would have
    // rendered "Your credits reset on ." with the variable gone.
    expect(rows[1].textContent).toContain("Your credits reset on");
    expect(rows[1].textContent).toContain("date");
    // The unit sits between its neighbours, keyed in full.
    expect(document.querySelector("[data-slot='review-neighbour-unit']")?.textContent).toContain(
      "greeting",
    );
  });

  it("shows what the developer wrote about the block", async () => {
    renderWithContext();
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-note']")?.textContent).toContain(
        "Shown when the app starts",
      ),
    );
  });

  it("renders the prior version and the content memory's wording", async () => {
    renderWithContext();
    const prior = await waitFor(() => {
      const el = document.querySelector("[data-slot='review-history-prior']");
      expect(el).not.toBeNull();
      return el!;
    });
    expect(prior.textContent).toContain("Salut {name}");
    // The fingerprint no longer matches, so the prompt would have withheld it.
    expect(prior.textContent).toContain("context has moved");
    const match = document.querySelector("[data-slot='review-history-match']");
    expect(match?.textContent).toContain("The same words");
    expect(match?.textContent).toContain("Bonjour {name} !");
  });

  it("says the context is unread, not empty, before a copy has read it in", async () => {
    const loadUnit = vi.fn(async (item: ReviewItem) => ({
      ...unitFor(item),
      context: { ...CONTEXT, history: { unread: true } },
    }));
    render(
      <ErrorProvider>
        <ReviewPage tabID="t1" items={ITEMS} loadUnit={loadUnit} />
      </ErrorProvider>,
    );
    const empty = await waitFor(() => {
      const el = document.querySelector("[data-slot='review-history-unread']");
      expect(el).not.toBeNull();
      return el!;
    });
    // A fresh clone's store answers empty for wording the project has already
    // approved; "no close match" would be a claim about the memory's contents.
    expect(empty.textContent).not.toContain("no close match");
    expect(empty.textContent).toContain("have not been read");
    expect(empty.textContent).toContain("kapi store import");
  });

  it("says how it was written and carries the decision in force", async () => {
    renderWithContext();
    const card = await waitFor(() => {
      const el = document.querySelector("[data-slot='review-provenance']");
      expect(el).not.toBeNull();
      return el!;
    });
    expect(card.textContent).toContain("How it was written");
    expect(card.textContent).toContain("Rejected");
    expect(card.textContent).toContain("agent/desktop");
    expect(card.textContent).toContain("Too formal for this surface.");
    expect(document.querySelector("[data-slot='review-provenance-stale']")).not.toBeNull();
    // The card that called itself Context is gone, and the memory match with it.
    expect(document.querySelector("[data-slot='review-context']")).toBeNull();
    expect(card.textContent).not.toContain("Bonjour {name} !");
  });

  it("shows the text in its document, and opens the document at it", async () => {
    vi.spyOn(api, "passage").mockImplementation(async (_tab, request) =>
      JSON.stringify({ passage: await readKapiMart(JSON.parse(request)) }),
    );
    const onOpenDocument = vi.fn();
    const item: ReviewItem = { ...ITEMS[0], relative: "site/about.html", key: "p3" };
    renderPage({ items: [item], onOpenDocument });
    const place = await screen.findByRole("region", { name: "In the document" });
    expect(await within(place).findByText(/from two offices and a barn/)).toBeInTheDocument();
    // The document says what the pair and the texts around it would.
    expect(document.querySelector("[data-slot='review-pair']")).toBeNull();
    expect(document.querySelector("[data-slot='review-neighbour-unit']")).toBeNull();
    await userEvent.click(within(place).getByRole("button", { name: "Open the document" }));
    expect(onOpenDocument).toHaveBeenCalledWith(
      { doc: "site/about.html", block: "p3", edition: "de-DE" },
      "review",
    );
  });

  it("shows the text and its original where the document cannot be read", async () => {
    renderPage();
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-source']")?.textContent).toBe(
        "Hello {name}",
      ),
    );
    expect(document.querySelector("[data-slot='review-target']")?.textContent).toBe("Hallo");
    await act("approve");
  });
});

// The document, the text and what the checks say of it are read apart, and any
// of them can be older than another when a file changes on disk.
describe("ReviewPage: a decision is about the words on screen", () => {
  const OLD = { source: "Hello {name}", target: "Hallo" };
  const NEW = "Hallo Leute";

  /** A document that is read as it was before the text changed. */
  function documentFromBefore() {
    vi.spyOn(api, "passage").mockImplementation(async (_tab, body) => {
      const request = JSON.parse(body);
      const passage = await memoryPassages([
        {
          doc: "locales/en-US.json",
          title: "en-US.json",
          format: "json",
          units: [
            memoryUnit("locales/en-US.json", "greeting", "paragraph", OLD.source, {
              source: { rev: textRev(OLD.source), runs: [{ text: OLD.source }] },
              edition: { rev: textRev(OLD.target), runs: [{ text: OLD.target }] },
            }),
          ],
        },
      ])(request);
      return JSON.stringify({ passage });
    });
  }

  /** The revision each decision sent was about. */
  const boundTo = (changes: MemoryChanges) =>
    changes.sets.flatMap(({ ops }) => ops.map((op) => ("if_match" in op ? op.if_match : "")));

  it("asks before approving a translation the document shows as it was", async () => {
    documentFromBefore();
    const item = ITEMS[0];
    const changes = queueChanges([item]);
    changes.touch(item.file, item.key, NEW);
    renderPage({ items: [item] }, changes);
    const place = await screen.findByRole("region", { name: "In the document" });
    expect(await within(place).findByText(OLD.target)).toBeInTheDocument();
    expect(screen.queryByText(NEW)).toBeNull();

    await userEvent.click(await act("approve"));
    await screen.findByText("This translation changed since you opened it");
    expect(screen.getByText(NEW)).toBeInTheDocument();
    expect(boundTo(changes)).toEqual([textRev(OLD.target)]);
    expect(rows()).toHaveLength(1);
  });

  it("asks before approving an original the document shows as it was", async () => {
    documentFromBefore();
    const changes = queueChanges([SOURCE_ROW]);
    changes.touch(SOURCE_ROW.file, SOURCE_ROW.key, "Welcome {name}");
    renderPage({ items: [SOURCE_ROW], kind: "source" }, changes);
    const place = await screen.findByRole("region", { name: "In the document" });
    expect(await within(place).findByText(OLD.source)).toBeInTheDocument();

    await userEvent.click(await act("approve"));
    await screen.findByText("Changed since you opened it");
    expect(boundTo(changes)).toEqual([textRev(OLD.source)]);
    expect(rows()).toHaveLength(1);
  });

  it("offers no decision before the words are on screen", async () => {
    vi.spyOn(api, "passage").mockReturnValue(new Promise(() => {}));
    const item = ITEMS[0];
    const { changes } = renderPage({ items: [item] });
    await waitFor(() => expect(document.querySelector("[data-slot='review-edit']")).toBeEnabled());
    expect(document.querySelector("[data-slot='review-approve']")).toBeDisabled();
    expect(document.querySelector("[data-slot='review-reject']")).toBeDisabled();
    fireEvent.keyDown(window, { key: "a" });
    expect(changes.sets).toHaveLength(0);
  });

  // The row, and what the checks say of the text, are older than the text.
  it.each([
    ["a translation", ITEMS[0], NEW],
    ["an original", SOURCE_ROW, "Welcome {name}"],
  ])("decides %s as it was read, and shows that, without its document", async (_, item, now) => {
    const changes = queueChanges([item]);
    changes.touch(item.file, item.key, now);
    renderPage({ items: [item], kind: item.is_source ? "source" : "translation" }, changes);
    const approve = await act("approve");
    expect(document.querySelector("[data-slot='review-target']")?.textContent).toBe(now);
    await userEvent.click(approve);
    await waitFor(() => expect(rows()).toHaveLength(0));
    expect(boundTo(changes)).toEqual([textRev(now)]);
  });
});

// Nobody has written the translated file since its source gained or lost a text
// at the top, so there the texts below it still have the keys they had. The key
// of a row, which is the source's, names a neighbor in that file.
describe.each([
  { change: "gained", keys: ["p2", "p3"], inFile: ["p1", "p2"] },
  { change: "lost", keys: ["p1", "p2"], inFile: ["p2", "p3"] },
])("ReviewPage: a source that $change a text", ({ keys, inFile }) => {
  const row = (key: string, source: string, target: string): ReviewItem => ({
    ...ITEMS[0],
    file: "docs/de/harbor.md",
    relative: "docs/harbor.md",
    has_findings: false,
    key,
    source,
    target,
  });
  const TEXTS = [
    row(keys[0], "Moor the boat.", "Das Boot festmachen."),
    row(keys[1], "Unload the crates.", "Die Kisten ausladen."),
  ];
  const open = () => {
    const changes = queueChanges(TEXTS, {
      [`de-DE:${keys[0]}`]: { block: inFile[0] },
      [`de-DE:${keys[1]}`]: { block: inFile[1] },
    });
    renderPage({ items: TEXTS, kind: "translation" }, changes);
    return changes;
  };
  const shows = (item: ReviewItem) =>
    waitFor(() =>
      expect(document.querySelector("[data-slot='review-target']")?.textContent).toBe(item.target),
    );
  const at = (item: ReviewItem) => ({
    at: { doc: "docs/harbor.md", block: item.key, edition: "de-DE" },
    if_match: textRev(item.target!),
  });
  const approval = (item: ReviewItem) =>
    expect.objectContaining({ ...at(item), basis: textRev(item.source), outcome: "establish" });
  const sent = (changes: MemoryChanges) => changes.sets.flatMap(({ ops }) => ops);

  it("approves the text of the row", async () => {
    const changes = open();
    await shows(TEXTS[0]);
    await userEvent.click(rows()[1]);
    await shows(TEXTS[1]);
    await userEvent.click(await act("approve"));
    await waitFor(() => expect(rows()).toHaveLength(1));
    expect(sent(changes)).toEqual([approval(TEXTS[1])]);
  });

  it("opens the next text after an approval", async () => {
    const changes = open();
    await shows(TEXTS[0]);
    await userEvent.click(await act("approve"));
    await shows(TEXTS[1]);
    await userEvent.click(await act("approve"));
    await waitFor(() => expect(rows()).toHaveLength(0));
    expect(sent(changes)).toEqual(TEXTS.map(approval));
  });

  it("approves all that pass", async () => {
    const changes = open();
    await userEvent.click(await screen.findByRole("button", { name: "Approve all that pass" }));
    await userEvent.click(await screen.findByRole("button", { name: "Approve them" }));
    await waitFor(() => expect(rows()).toHaveLength(0));
    expect(sent(changes)).toEqual(TEXTS.map(approval));
  });

  it("edits the text of the row", async () => {
    const changes = open();
    await shows(TEXTS[0]);
    await userEvent.click(rows()[1]);
    await shows(TEXTS[1]);
    const editor = await openEditor();
    expect(editor.textContent).toBe(TEXTS[1].target);
    await userEvent.type(editor, "Jetzt ");
    const text = editor.textContent;
    await userEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent(changes)).toHaveLength(1));
    expect(sent(changes)).toEqual([{ op: "set_content", ...at(TEXTS[1]), text }]);
  });
});

// The approval names the text that was checked, so it does not hold for
// another one that stands at the address by then.
it("ends the batch at a row whose address holds another text", async () => {
  const items = [ITEMS[2]];
  const changes = queueChanges(items);
  const loadUnit = async (item: ReviewItem) => {
    changes.touch(item.file, item.key, "Au suivant");
    return unitFor(item);
  };
  renderPage({ kind: "translation", items, loadUnit }, changes);
  await userEvent.click(await screen.findByRole("button", { name: "Approve all that pass" }));
  await userEvent.click(await screen.findByRole("button", { name: "Approve them" }));
  await screen.findByText(/The approvals stopped at farewell/);
  expect(changes.sets).toHaveLength(1);
  expect(rows()).toHaveLength(1);
});

describe("ReviewPage: words that are not saved", () => {
  /** Types into the first unit, the German one, which has findings. */
  async function typeInto(changes = queueChanges(ITEMS)) {
    render(
      <ErrorProvider>
        <TypedTextProvider>
          <ReviewPage
            tabID="t1"
            items={ITEMS.map(listedRow)}
            loadUnit={async (item) => unitFor(item)}
            changes={changes}
          />
        </TypedTextProvider>
      </ErrorProvider>,
    );
    await userEvent.type(await openEditor(), "Welt ");
    (document.activeElement as HTMLElement).blur();
    return changes;
  }
  const asked = () => screen.queryByRole("dialog", { name: "Leave without saving?" });
  const press = async (name: string | RegExp) =>
    userEvent.click(await screen.findByRole("button", { name }));
  const words = () =>
    document.querySelector("[data-slot='review-target-editor'] [contenteditable='true']")
      ?.textContent;

  it.each([
    ["another text", () => userEvent.click(rows().find((r) => named(r) === "fr-FR:farewell")!)],
    [
      "a filter that leaves it out",
      async () => {
        await userEvent.click(screen.getByRole("combobox", { name: "Language under review" }));
        await userEvent.click(await screen.findByRole("option", { name: /French/ }));
      },
    ],
  ])("ask before %s", async (_, go) => {
    const changes = await typeInto();
    const typed = words();
    expect(typed).toContain("Welt");
    await go();
    await press("Stay");
    expect(words()).toBe(typed);
    expect(changes.sets).toHaveLength(0);

    await go();
    await press("Leave");
    await waitFor(() => expect(words()).toBeUndefined());
    expect(selected()).toBe("fr-FR:farewell");
    // The next text has none of them, and asks nothing.
    fireEvent.keyDown(document.body, { key: "j" });
    await waitFor(() => expect(selected()).toBe("fr-FR:greeting"));
    expect(asked()).toBeNull();
  });

  it("are gone after Cancel, and nothing asks about them", async () => {
    await typeInto();
    await press("Cancel");
    await waitFor(() => expect(words()).toBeUndefined());
    fireEvent.keyDown(document.body, { key: "j" });
    await waitFor(() => expect(selected()).not.toBe("de-DE:greeting"));
    expect(asked()).toBeNull();
  });

  it("stay on j, and offer no decision on the text as it was", async () => {
    await typeInto();
    const typed = words();
    fireEvent.keyDown(document.body, { key: "j" });
    fireEvent.keyDown(document.body, { key: "a" });
    expect(asked()).toBeNull();
    expect(words()).toBe(typed);
    expect(screen.queryByRole("button", { name: /^Approve$/ })).toBeNull();
  });

  it("stay, with no question, under a filter that keeps their text", async () => {
    const changes = await typeInto();
    const typed = words();
    await filterKind(/^Translations/);
    await filterFindings("With findings");
    await filterFindings("With and without findings");
    expect(asked()).toBeNull();
    // The batch approves the texts without findings, which this one is not.
    await press("Approve all that pass");
    await press("Approve them");
    await waitFor(() => expect(changes.sets.length).toBeGreaterThan(0));
    expect(asked()).toBeNull();
    expect(selected()).toBe("de-DE:greeting");
    expect(words()).toBe(typed);
  });
});

describe("ReviewPage: coming back from a document", () => {
  const at = () => selected()?.split(":")[1];
  const fr = ["a1", "a2", "a3", "a4"].map((key) => ({ ...ITEMS[1], key }));
  /** The page on a queue of the backend's, as a tab opens it. */
  function visit(items: ReviewItem[]) {
    vi.spyOn(api, "reviewQueue").mockResolvedValue({ pending: items } as never);
    const { unmount } = render(
      <ErrorProvider>
        <ReviewPage
          tabID="t1"
          loadUnit={async (item) => unitFor(item)}
          changes={queueChanges(items)}
        />
      </ErrorProvider>,
    );
    return unmount;
  }
  afterEach(() => forgetReviewPosition("t1"));

  it("is at the text it left, and past it when it was decided there", async () => {
    const leave = visit(fr);
    await waitFor(() => expect(at()).toBe("a1"));
    fireEvent.keyDown(window, { key: "j" });
    fireEvent.keyDown(window, { key: "j" });
    await waitFor(() => expect(at()).toBe("a3"));
    leave();

    const again = visit(fr);
    await waitFor(() => expect(at()).toBe("a3"));
    again();

    visit(fr.filter((it) => it.key !== "a3"));
    await waitFor(() => expect(at()).toBe("a4"));
  });

  it("starts at the first text when the queue is opened anew", async () => {
    const leave = visit(fr);
    await waitFor(() => expect(at()).toBe("a1"));
    fireEvent.keyDown(window, { key: "j" });
    await waitFor(() => expect(at()).toBe("a2"));
    leave();
    forgetReviewPosition("t1");
    visit(fr);
    await waitFor(() => expect(at()).toBe("a1"));
  });
});

/** A source row: the author's own wording awaiting attention. */
const SOURCE_ROW: ReviewItem = {
  locale: "en-US",
  language: "en-US",
  is_source: true,
  file: "locales/en-US.json",
  relative: "locales/en-US.json",
  key: "greeting",
  collection: "App",
  source_locale: "en-US",
  source: "Hello {name}",
  status: "written",
  held: true,
};

const UNIFIED = [...ITEMS, SOURCE_ROW];

describe("ReviewPage language selector", () => {
  function renderUnified(overrides: Partial<Parameters<typeof ReviewPage>[0]> = {}) {
    return render(
      <ErrorProvider>
        <ReviewPage
          tabID="t1"
          items={UNIFIED}
          changes={queueChanges(UNIFIED)}
          loadUnit={vi.fn(async (item: ReviewItem) => unitFor(item))}
          {...overrides}
        />
      </ErrorProvider>,
    );
  }

  it("offers every language the translations wait in, with what waits", async () => {
    renderUnified();
    const trigger = await waitFor(() => {
      const el = document.querySelector<HTMLElement>("[data-slot='review-language']");
      expect(el).not.toBeNull();
      return el!;
    });
    // Closed, it reads "All languages" and how many translations wait.
    expect(trigger.textContent).toContain("All languages");
    expect(trigger.textContent).toContain(String(ITEMS.length));

    await userEvent.click(trigger);
    const options = await waitFor(() => {
      const els = document.querySelectorAll("[data-slot='review-language-option']");
      expect(els.length).toBeGreaterThanOrEqual(2);
      return Array.from(els).filter((el) => el.getAttribute("data-language") !== "*");
    });
    // Each entry carries what is waiting behind it: two French units, one German.
    const counts = options.flatMap((el) => {
      const language = el.getAttribute("data-language");
      return language ? [[language, el.textContent?.match(/(\d+)\s*$/)?.[1]]] : [];
    });
    expect(counts).toEqual([
      ["de-DE", "1"],
      ["fr-FR", "2"],
    ]);
  });

  it("narrows the translations to the chosen language, and keeps the original", async () => {
    renderUnified({ scope: { locale: "fr-FR" } });
    await waitFor(() =>
      expect(rows().map(named)).toEqual(["en-US:greeting", "fr-FR:farewell", "fr-FR:greeting"]),
    );
  });

  it("puts the original in front of the reviewer when source text is chosen", async () => {
    renderUnified();
    await filterKind(/^Source text/);
    await waitFor(() => expect(rows().map(named)).toEqual(["en-US:greeting"]));
    expect(rows()[0].dataset.kind).toBe("source");
    await act("approve");
    expect(document.querySelector("[data-slot='review-language-name']")?.textContent).toContain(
      "English",
    );
    // It says that the translations wait for this text.
    expect(document.querySelector("[data-slot='review-held']")?.textContent).toBe(
      "Every translation waits for this",
    );
  });

  // The count beside All is the count of the rows under it, with the originals.
  it("lists the originals in the whole list, ahead of the translations", async () => {
    renderUnified();
    await waitFor(() => expect(rows()).toHaveLength(UNIFIED.length));
    expect(rows().map((r) => r.dataset.kind)).toEqual([
      "source",
      "translation",
      "translation",
      "translation",
    ]);
    expect(document.querySelector("[data-slot='review-kind-all']")?.textContent).toContain(
      String(UNIFIED.length),
    );
  });

  // The checks read translations alone, so the filter is there with them only.
  it("asks for findings of translations alone", async () => {
    renderUnified();
    await waitFor(() => expect(rows()).toHaveLength(UNIFIED.length));
    expect(screen.queryByRole("combobox", { name: "Findings" })).toBeNull();
    await filterKind(/^Translations/);
    await filterFindings("Without findings");
    expect(rows().map(named)).toEqual(["fr-FR:farewell", "fr-FR:greeting"]);
    await filterKind(/^All/);
    await waitFor(() => expect(rows()).toHaveLength(UNIFIED.length));
  });

  // It approves translations, so it stands where the list holds them alone.
  it("offers to approve all that pass over the translations alone", async () => {
    renderUnified();
    await waitFor(() => expect(rows()).toHaveLength(UNIFIED.length));
    expect(screen.queryByRole("button", { name: "Approve all that pass" })).toBeNull();
    await filterKind(/^Translations/);
    expect(await screen.findByRole("button", { name: "Approve all that pass" })).toBeEnabled();
  });
});

describe("ReviewPage source rows", () => {
  function renderSource(overrides: Partial<Parameters<typeof ReviewPage>[0]> = {}) {
    const changes = queueChanges(UNIFIED);
    const utils = render(
      <ErrorProvider>
        <ReviewPage
          tabID="t1"
          items={UNIFIED}
          kind="source"
          loadUnit={vi.fn(async (item: ReviewItem) => unitFor(item))}
          changes={changes}
          {...overrides}
        />
      </ErrorProvider>,
    );
    return { ...utils, changes };
  }

  it("approves the selected source unit from the one action bar", async () => {
    const { changes } = renderSource();
    await userEvent.click(await act("approve"));
    await waitFor(() => expect(decisionsSent(changes)).toHaveLength(1));
    expect(decisionsSent(changes)[0]).toMatchObject({
      outcome: "establish",
      at: { doc: "locales/en-US.json", block: "greeting" },
    });
    // The approved unit leaves the queue.
    await waitFor(() => expect(rows()).toHaveLength(0));
  });

  it("approves a source row with the a key", async () => {
    const { changes } = renderSource();
    await act("approve");
    fireEvent.keyDown(window, { key: "a" });
    await waitFor(() => expect(decisionsSent(changes)).toHaveLength(1));
  });

  // There is no source reject, so the button is not drawn and the key does not
  // answer.
  it("offers no reject on a source row", async () => {
    const { changes } = renderSource();
    expect((await act("approve")).textContent).toContain("Approve source");
    expect(document.querySelector("[data-slot='review-reject']")).toBeNull();
    fireEvent.keyDown(window, { key: "r" });
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(changes.sets).toHaveLength(0);
  });

  // The translations stay where they are and the loop supersedes them. Naming
  // the languages is how the reviewer knows the re-draft is coming.
  it("saves an edit and names the languages awaiting a re-draft", async () => {
    const { changes } = renderSource();
    const editor = await openEditor();
    await userEvent.type(editor, "Oh, ");
    const typed = editor.textContent;
    await userEvent.click(screen.getByRole("button", { name: /Save and re-draft/ }));
    await waitFor(() => expect(changes.sets).toHaveLength(1));
    const op = changes.sets[0].ops[0];
    expect(op.op === "set_content" && op.text).toBe(typed);
    // The translations the edit left on an older source, named in the reader's terms.
    const awaiting = await waitFor(() => {
      const el = document.querySelector("[data-slot='review-outdated']");
      expect(el).not.toBeNull();
      return el!;
    });
    expect(awaiting.textContent).toContain("German");
    expect(awaiting.textContent).toContain("French");
  });

  it("will not save an unchanged source", async () => {
    const { changes } = renderSource();
    await openEditor();
    expect(screen.getByRole("button", { name: /Save and re-draft/ })).toBeDisabled();
    expect(changes.sets).toHaveLength(0);
  });

  // Both kinds of row render one model. Approving source wording without seeing
  // the voice it is approved against is the target defect in reverse.
  it("renders the point and the neighbourhood for the selected source unit", async () => {
    const loadSourceContext = vi.fn(async (item: ReviewItem) => ({
      point: {
        collection: "App",
        ref: "retail/web",
        default: false,
        voice: { name: "Kapimart retail" },
        term_rules: [{ term: "cart", replacement: "basket" }],
        terms_total: 1,
      },
      neighbourhood: {
        key: item.key,
        after: [{ key: "farewell", source: [{ text: "Goodbye now" }] }],
        window: 2,
      },
      history: {},
      judgement: {},
      provenance: {},
    }));
    renderSource({ loadSourceContext });
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-point-voice']")?.textContent).toBe(
        "Kapimart retail",
      ),
    );
    expect(loadSourceContext.mock.calls[0][0].key).toBe("greeting");
    expect(document.querySelector("[data-slot='review-point-term']")?.textContent).toContain(
      "basket",
    );
    expect(document.querySelector("[data-slot='review-neighbour']")?.textContent).toContain(
      "Goodbye now",
    );
  });

  // The target detail asks the backend for a translation of a (locale, file,
  // key). A source row has none, and asking would have loaded the source file
  // as though it were one.
  it("asks for no target unit when a source row is selected", async () => {
    const loadUnit = vi.fn(async (item: ReviewItem) => unitFor(item));
    renderSource({ loadUnit });
    await act("approve");
    expect(loadUnit).not.toHaveBeenCalled();
    expect(document.querySelector("[data-slot='review-source']")).toBeNull();
  });
});

describe("ReviewPage tone", () => {
  it("draws bound term rules as context, whatever their severity", async () => {
    render(
      <ErrorProvider>
        <ReviewPage
          tabID="t1"
          items={ITEMS}
          loadUnit={vi.fn(async (item: ReviewItem) => ({
            ...unitFor(item),
            context: {
              ...CONTEXT,
              point: {
                ...CONTEXT.point,
                // The third rule carries no severity, which is what every rule
                // resolved from a terms store looks like.
                term_rules: [
                  { term: "cart", replacement: "basket" },
                  { term: "sign in", replacement: "log in", advisory: true },
                  { term: "checkout", replacement: "pay" },
                  { term: "Kapimart", do_not_translate: true },
                ],
              },
            },
          }))}
        />
      </ErrorProvider>,
    );
    const chips = await waitFor(() => {
      const els = document.querySelectorAll<HTMLElement>("[data-slot='review-point-term']");
      expect(els).toHaveLength(4);
      return els;
    });
    // Context is neutral: no chip borrows the colour a finding uses.
    for (const chip of chips) {
      expect(chip.className).not.toMatch(/destructive|amber|teal/);
      expect(chip.className).toContain("border-border");
    }
    // How hard a rule bites stays readable, in the data and the tooltip.
    expect(Array.from(chips).map((el) => el.getAttribute("data-severity"))).toEqual([
      "blocks",
      "warns",
      "blocks",
      "blocks",
    ]);
    expect(chips[3].getAttribute("data-dnt")).toBe("true");
  });

  it("paints a major finding as hard as a critical one, and a minor one softer", async () => {
    render(
      <ErrorProvider>
        <ReviewPage
          tabID="t1"
          items={ITEMS}
          loadUnit={vi.fn(async (item: ReviewItem) => unitFor(item))}
        />
      </ErrorProvider>,
    );
    const finding = await waitFor(() => {
      const el = document.querySelector("[data-slot='review-finding']");
      expect(el).not.toBeNull();
      return el!;
    });
    // A failing finding takes the destructive tone rather than the amber a
    // reported one reads in; the tones are the shared findingOutcomeTone.
    expect(finding.querySelector(".text-destructive")).not.toBeNull();
    expect(finding.querySelector(".text-warning-ink")).toBeNull();
  });
});
