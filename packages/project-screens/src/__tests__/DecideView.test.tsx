// @vitest-environment jsdom
import { describe, it, expect, vi } from "vite-plus/test";
import { cleanup, render, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { DecideView, answerArgs, decisionForRow, type DecideViewProps } from "../DecideView";
import type { PassageRequest } from "@neokapi/contract-types";
import type { ScreenTarget } from "../port";
import {
  DECIDE_IDS,
  DECIDE_VIEW,
  DISAGREEMENT,
  EMPTY_DECIDE_VIEW,
  FORMS_DECISION,
  FORMS_VIEW,
  NAME_DECISION,
  NAME_VIEW,
  WORD_DECISION,
  SEVERAL_VIEW,
  UNCOUNTED_VIEW,
  VOICE_DECISION,
  VOICE_REFUSED_VIEW,
  VOICE_VIEW,
  WORD_VIEW,
  readKapiMart,
  uncounted,
} from "../stories/fixtures";
import type { FormOffer, KeepAsked, RuleDecision, RulesDecideView } from "../types";

function renderDecide(view: RulesDecideView = DECIDE_VIEW, extra: Partial<DecideViewProps> = {}) {
  const onAnswer = vi.fn().mockResolvedValue(undefined);
  const navigate = vi.fn<(target: ScreenTarget) => void>();
  render(
    <DecideView
      view={view}
      passage={readKapiMart}
      onAnswer={onAnswer}
      navigate={navigate}
      {...extra}
    />,
  );
  return { onAnswer, navigate };
}

const slot = (name: string) => document.querySelector<HTMLElement>(`[data-slot='${name}']`);
const all = (name: string) =>
  Array.from(document.querySelectorAll<HTMLElement>(`[data-slot='${name}']`));
const selectedId = () =>
  document
    .querySelector<HTMLElement>("[data-slot='decide-item'][aria-selected='true']")
    ?.getAttribute("data-id");
const key = (k: string) => fireEvent.keyDown(window, { key: k });

describe("a question before its texts are counted", () => {
  const counting = { view: null, status: "reading" as const };
  const at = (row: string, extra: Partial<DecideViewProps> = {}) =>
    renderDecide(UNCOUNTED_VIEW, { counts: counting, defaultSelected: row, ...extra });
  const keep = () => screen.getByRole("button", { name: /^Keep/ });

  it("stands with its forms and its document, says that it is counting, and can be kept", async () => {
    const { onAnswer } = at(`suggested:${DECIDE_IDS.quickcast}`);
    expect(await screen.findByRole("heading", { name: "Where it was seen" })).toBeInTheDocument();
    expect(all("decide-option")).toHaveLength(3);
    expect(all("decide-option").map((o) => o.textContent)).toEqual([
      "1Quickcast",
      "2Quick cast",
      "3QuickCast",
    ]);
    expect(slot("decide-count-state")).toHaveAttribute("role", "status");
    expect(slot("decide-count-state")).toHaveTextContent("Counting the blocks this changes…");
    expect(slot("decide-consequence")).toBeNull();
    await userEvent.click(keep());
    expect(onAnswer).toHaveBeenCalledWith(expect.anything(), "keep", { option: 0 });
  });

  it("is kept for a disagreement once a side is picked", async () => {
    const { onAnswer } = at(`conflict:${DECIDE_IDS.store}`);
    expect(all("decide-option").every((o) => o.ariaChecked !== "true")).toBe(true);
    expect(slot("decide-count-state")).toHaveTextContent("Pick a side to go on without it.");
    expect(keep()).toBeDisabled();
    key("k");
    expect(onAnswer).not.toHaveBeenCalled();
    key("2");
    expect(slot("decide-count-state")).not.toHaveTextContent("Pick a side");
    await userEvent.click(keep());
    expect(onAnswer).toHaveBeenCalledWith(expect.anything(), "keep", { option: 1 });
  });

  it("says in one line that the number is unknown when it could not be counted", async () => {
    const again = vi.fn();
    const { onAnswer } = at(`conflict:${DECIDE_IDS.store}`, {
      counts: { view: null, status: "failed", again },
    });
    expect(slot("decide-count-state")).toHaveTextContent(
      "The count failed. The number of blocks is unknown.",
    );
    await userEvent.click(screen.getByRole("button", { name: "Count again" }));
    expect(again).toHaveBeenCalled();
    key("1");
    await userEvent.click(keep());
    expect(onAnswer).toHaveBeenCalledWith(expect.anything(), "keep", { option: 0 });
  });

  it("asks nothing of a rule that has nothing to count", () => {
    at(`suggested:${DECIDE_IDS.tone}`);
    expect(slot("decide-count-state")).toBeNull();
    expect(slot("decide-consequence")).not.toBeNull();
  });

  it("takes the counts of its own options alone", () => {
    const [first, second] = NAME_DECISION.options;
    const swapped = { ...NAME_DECISION, options: [second, first] };
    at(`suggested:${DECIDE_IDS.quickcast}`, {
      counts: { view: { ...DECIDE_VIEW, decisions: [swapped] }, status: "read" },
    });
    expect(slot("decide-count-state")).toHaveAttribute("data-status", "failed");
    expect(slot("decide-consequence")).toBeNull();
  });
});

describe("Decide's question", () => {
  it("counts what waits and what is kept", () => {
    renderDecide();
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("Suggestions");
    expect(slot("decide-counts")!.textContent).toBe("4 to decide · 14 kept");
  });

  it("lists one row per suggestion with its kind, its wording and how much it covers", () => {
    renderDecide();
    const rows = all("decide-item");
    expect(rows.map((r) => r.getAttribute("data-kind"))).toEqual([
      "disagreement",
      "name",
      "word",
      "note",
    ]);
    expect(rows[1].textContent).toContain("Quickcast");
    expect(rows[1].textContent).toContain("3 forms");
    expect(rows[2].textContent).toContain("business");
    expect(rows[2].textContent).toContain("1 word");
    expect(rows[0].textContent).toContain("6 of 7 blocks");
  });

  it("asks which form a name takes, the options with their blocks and files, and Other…", () => {
    renderDecide(NAME_VIEW);
    expect(slot("decide-question-text")!.textContent).toBe(
      "Which spelling should the project use?",
    );
    const options = all("decide-option");
    expect(options.map((o) => o.textContent)).toEqual([
      "1Quickcast12 blocks · 5 files",
      "2Quick cast3 blocks · 2 files",
      "3QuickCast1 block · 1 file",
    ]);
    expect(options[0].getAttribute("aria-checked")).toBe("true");
    expect(screen.getByRole("textbox", { name: "Form to write" })).toBeTruthy();
  });

  it("states what keeping the picked option does, and Keep names it", async () => {
    renderDecide(NAME_VIEW);
    const keep = () => screen.getByRole("button", { name: /^Keep/ });
    expect(slot("decide-consequence")!.textContent).toBe(NAME_DECISION.options[0].consequence);
    expect(keep()).toHaveAccessibleDescription(NAME_DECISION.options[0].consequence);
    await userEvent.click(all("decide-option")[1]);
    expect(slot("decide-consequence")!.textContent).toBe(NAME_DECISION.options[1].consequence);
    expect(keep()).toHaveAccessibleDescription(NAME_DECISION.options[1].consequence);
  });

  it("states a yes-or-no rule's consequence, and shows the document and who filed it", () => {
    renderDecide(WORD_VIEW);
    expect(slot("decide-question-text")!.textContent).toBe("Keep this as a rule?");
    expect(all("decide-option")).toHaveLength(0);
    expect(slot("decide-consequence")!.textContent).toBe(WORD_DECISION.consequence);
    expect(slot("decide-open-file")!.textContent).toBe("about.html");
    expect(slot("decide-open-file")!.getAttribute("title")).toBe("site/about.html");
    expect(slot("decide-recorded")!.textContent).toContain("claude-code");
  });

  it("says how often a suggestion came, when last, and that no document was named", () => {
    const at = new Date(Date.now() - 3 * 24 * 60 * 60 * 1000).toISOString();
    renderDecide({
      ...WORD_VIEW,
      decisions: [
        { ...WORD_DECISION, seen: undefined, seen_at: undefined, times: 25, last_at: at },
      ],
    });
    expect(slot("decide-times")!.textContent).toBe("25 times");
    expect(slot("decide-when")!.textContent).toBe("3 days ago");
    expect(slot("decide-no-place")).not.toBeNull();
    expect(slot("decide-evidence")).toBeNull();
  });

  it("gives each side of a disagreement its own consequence line", () => {
    renderDecide({ ...DECIDE_VIEW, decisions: [DISAGREEMENT] });
    expect(slot("decide-reason")!.textContent).toBe(DISAGREEMENT.reason);
    expect(all("decide-side-consequence").map((l) => l.textContent)).toEqual(
      DISAGREEMENT.options.map((o) => o.consequence),
    );
    expect(slot("decide-consequence")).toBeNull();
  });

  it("says nothing waits, with the rules count and the way to the Overview", async () => {
    const { navigate } = renderDecide(EMPTY_DECIDE_VIEW);
    expect(slot("decide-empty")!.textContent).toContain("Nothing to decide.");
    expect(slot("decide-empty")!.textContent).toContain("14 rules kept");
    expect(slot("decide-counts")).toBeNull();
    await userEvent.click(slot("decide-open-map")!);
    expect(navigate).toHaveBeenCalledWith({ kind: "overview" });
  });
});

describe("the other forms of the words a rule avoids", () => {
  const [plans, tiers] = FORMS_DECISION.also!.forms;
  const forms = () => all("decide-form").map((f) => f.textContent);
  const consequence = () => slot("decide-consequence")?.textContent;

  it("shows each with what to write, states what keeping all of them does, and sends them back", () => {
    const { onAnswer } = renderDecide(FORMS_VIEW);
    expect(slot("decide-forms")!.textContent).toContain("Also:");
    expect(forms()).toEqual(["plans → packages", "tiers → packages"]);
    expect(consequence()).toBe(FORMS_DECISION.also!.consequence);
    key("k");
    expect(onAnswer).toHaveBeenCalledWith(
      FORMS_DECISION,
      "keep",
      { option: 0 },
      { word_forms: [plans, tiers] },
    );
  });

  it("asks what the keep does without a form that is taken out, and offers none again", async () => {
    const onAsk = vi.fn<(asked: KeepAsked) => void>();
    const { onAnswer } = renderDecide(FORMS_VIEW, {
      onAsk,
      keepConsequence: ({ word_forms = [] }) => ({
        consequence: `With ${word_forms.map((f: FormOffer) => f.form).join(", ")}.`,
      }),
    });
    await userEvent.click(screen.getByRole("button", { name: "Leave out tiers" }));
    expect(forms()).toEqual(["plans → packages"]);
    expect(onAsk).toHaveBeenLastCalledWith({ id: DECIDE_IDS.plan, form: "", word_forms: [plans] });
    expect(consequence()).toBe("With plans.");
    await userEvent.click(screen.getByRole("button", { name: "Undo" }));
    expect(consequence()).toBe(FORMS_DECISION.also!.consequence);

    await userEvent.click(screen.getByRole("button", { name: "Leave out tiers" }));
    await userEvent.click(screen.getByRole("button", { name: "Leave out plans" }));
    // The question itself states what the words alone do.
    expect(consequence()).toBe(FORMS_DECISION.consequence);
    await userEvent.click(screen.getByRole("button", { name: /^Keep/ }));
    expect(onAnswer).toHaveBeenLastCalledWith(
      FORMS_DECISION,
      "keep",
      { option: 0, without: ["tiers", "plans"] },
      { word_forms: [], exact: true },
    );
  });

  it("answers nothing about them where they are not shown, or where nothing is kept", () => {
    const counting = renderDecide(
      { ...FORMS_VIEW, decisions: [uncounted(FORMS_DECISION)] },
      { counts: { view: null, status: "reading" } },
    );
    expect(slot("decide-forms")).toBeNull();
    key("k");
    expect(counting.onAnswer).toHaveBeenCalledWith(expect.anything(), "keep", { option: 0 });
    cleanup();
    const dropped = renderDecide(FORMS_VIEW);
    key("n");
    expect(dropped.onAnswer).toHaveBeenCalledWith(FORMS_DECISION, "drop", { option: 0 });
  });

  it("takes them from the side of a disagreement that is picked", async () => {
    const shops: FormOffer = { word: "shop", form: "shops", replacement: "stores" };
    const [store, market] = DISAGREEMENT.options;
    const also = { forms: [shops], consequence: "Both forms.", reported: store.reported };
    const d: RuleDecision = { ...DISAGREEMENT, options: [{ ...store, also }, market] };
    const { onAnswer } = renderDecide({ ...DECIDE_VIEW, decisions: [d] });
    expect(forms()).toEqual(["shops → stores"]);
    const side = () => all("decide-side-consequence")[0].textContent;
    expect(side()).toBe("Both forms.");
    await userEvent.click(screen.getByRole("button", { name: "Leave out shops" }));
    expect(side()).toBe(store.consequence);
    key("2");
    expect(slot("decide-forms")).toBeNull();
    expect(side()).toBe("Both forms.");
    key("1");
    key("k");
    expect(onAnswer).toHaveBeenLastCalledWith(d, "keep", { option: 0 }, { word_forms: [shops] });
  });

  it("offers no way to take one out where nothing is answered", () => {
    renderDecide(FORMS_VIEW, { onAnswer: undefined });
    expect(forms()).toHaveLength(2);
    expect(screen.queryByRole("button", { name: /^Leave out/ })).toBeNull();
  });
});

describe("the places a question is about", () => {
  const place = () => document.querySelector<HTMLElement>("[data-passage-place]");
  const words = () => place()?.querySelector("[data-passage-words]")?.textContent;
  const position = () =>
    document.querySelector<HTMLElement>("[data-passage-position]")?.textContent;

  it("shows what the picked form changes, each in its document, and starts again at another pick", async () => {
    renderDecide(NAME_VIEW);
    await screen.findByText(/Try/);
    expect(screen.getByRole("region", { name: "What becomes a finding" })).toBeInTheDocument();
    expect(words()).toBe("Quick cast");
    expect(position()).toBe("1 of 4");
    // The rest of the section is there to read.
    expect(screen.getByRole("heading", { name: "Go live" })).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Next place" }));
    await screen.findByText(/keeps the questions people asked/);
    expect(position()).toBe("2 of 4");

    await userEvent.click(all("decide-option")[1]);
    await screen.findByText(/puts your products beside your stream/);
    expect(words()).toBe("Quickcast");
    expect(position()).toBe("1 of the first 10, 13 in all");
  });

  it("asks for no marks, so a checkout checks no document to show them", async () => {
    const passage = vi.fn(readKapiMart);
    renderDecide(NAME_VIEW, { passage });
    await screen.findByText(/Try/);
    expect(passage.mock.calls.map(([request]) => request)).toEqual([
      {
        ref: NAME_DECISION.options[0].reported!.places[0],
        extent: "container",
        marks: [],
      },
    ]);
  });

  it("asks about the word alone, and not how far its text has come", async () => {
    const passage = vi.fn(async (request: PassageRequest) => {
      const read = await readKapiMart(request);
      const units = read.units.map((u) => ({ ...u, source: { ...u.source, status: "written" } }));
      return { ...read, units };
    });
    renderDecide(NAME_VIEW, { passage });
    await screen.findByText(/Try/);
    expect(screen.queryByText("Written")).toBeNull();
  });

  it("shows what a typed form changes once that is read", async () => {
    const reported = NAME_DECISION.options[1].reported;
    const view = { ...NAME_VIEW };
    const props = { view, passage: readKapiMart, onAnswer: vi.fn(), navigate: vi.fn() };
    const { rerender } = render(<DecideView {...props} />);
    key("4");
    await userEvent.type(screen.getByRole("textbox", { name: "Form to write" }), "Quick-cast");
    // Until then it is the text the suggestion was seen in.
    expect(screen.getByRole("region", { name: "Where it was seen" })).toBeInTheDocument();
    rerender(<DecideView {...props} keepConsequence={() => ({ consequence: "…", reported })} />);
    expect(position()).toBe("1 of the first 10, 13 in all");
  });

  it("shows the side of a disagreement that is picked", async () => {
    renderDecide({ ...DECIDE_VIEW, decisions: [DISAGREEMENT] });
    await screen.findByText(/Visit our/);
    expect(words()).toBe("shop");
    expect(position()).toBe("1 of 2");
  });

  it("shows where a rule no check reads was seen", async () => {
    renderDecide(DECIDE_VIEW, { defaultSelected: `suggested:${DECIDE_IDS.tone}` });
    expect(screen.getByRole("region", { name: "Where it was seen" })).toBeInTheDocument();
    await screen.findByText(/If QuickCast stops, reload the page/);
    expect(words()).toBe("Your customers wait for you.");
    expect(position()).toBeUndefined();
    // The place names its document, so the line below names who filed it alone.
    expect(slot("decide-open-file")).toBeNull();
    expect(slot("decide-recorded")).not.toBeNull();
  });

  it("quotes the sentence and says so when its document says it more than once", () => {
    renderDecide(SEVERAL_VIEW);
    expect(screen.queryByRole("region")).toBeNull();
    expect(slot("decide-quote")!.textContent).toBe("Your customers wait for you.");
    expect(slot("decide-open-file")!.textContent).toBe("streaming.html");
    expect(slot("decide-lost")!.textContent).toBe(
      "streaming.html contains this text more than once, so the exact place is not known.",
    );
  });

  it("offers no way to a document the project does not have", () => {
    renderDecide({
      ...SEVERAL_VIEW,
      decisions: SEVERAL_VIEW.decisions.map((d) => ({ ...d, seen_lost: "document" as const })),
    });
    expect(slot("decide-open-file")).toBeNull();
    expect(slot("decide-lost")!.textContent).toBe(
      "streaming.html is not part of the project's content.",
    );
  });

  it("quotes the sentence for a server that answers with no places", () => {
    const { reported: _r, seen_at: _s, ...older } = WORD_DECISION;
    renderDecide({ ...WORD_VIEW, decisions: [older] });
    expect(slot("decide-quote")!.textContent).toBe("Our business plan.");
    expect(slot("decide-lost")).toBeNull();
  });
});

describe("Decide's question about a voice", () => {
  const rows = () =>
    all("decide-voice-change").map((r) => Array.from(r.children).map((c) => c.textContent));

  it("shows each field as the voice reads now and with the change", () => {
    renderDecide(VOICE_VIEW);
    expect(slot("decide-question-text")!.textContent).toBe(
      'Accept this change to the voice "Shop pages"?',
    );
    expect(rows()).toEqual([
      ["tone.formality", "neutral", "casual"],
      ["style.sentence_length", "nothing", "short"],
      ["tone.guidelines", "Write for a business that buys.", "nothing"],
    ]);
    expect(slot("decide-sentence")).toBeNull();
    expect(slot("decide-item")!.getAttribute("data-kind")).toBe("voice");
  });

  it("draws one column for a voice the edit adds", () => {
    const added = {
      ...VOICE_DECISION,
      voice: {
        name: "Help",
        creates: true,
        revision: "r1",
        changes: [{ field: "tone.formality", to: "casual" }],
      },
    };
    renderDecide({ ...VOICE_VIEW, decisions: [added] });
    expect(rows()).toEqual([["tone.formality", "casual"]]);
  });

  it("shows a character that would hide or reorder a suggested text", () => {
    renderDecide({
      ...VOICE_VIEW,
      decisions: [
        {
          ...VOICE_DECISION,
          voice: {
            name: "Shop pages",
            revision: "r1",
            changes: [{ field: "description", to: "Say \u202eyas\u202c what it does.\u200b" }],
          },
        },
      ],
    });
    expect(screen.getByText("Say \\u202eyas\\u202c what it does.\\u200b")).toBeInTheDocument();
  });

  it("folds a long value, and unfolds all of it", async () => {
    const long = `${"Say what it does. ".repeat(40)}And never apologize.`;
    renderDecide({
      ...VOICE_VIEW,
      decisions: [
        {
          ...VOICE_DECISION,
          voice: {
            name: "Shop pages",
            revision: "r1",
            changes: [
              { field: "description", to: long },
              { field: "tone.formality", from: "neutral", to: "casual" },
            ],
          },
        },
      ],
    });
    const unfold = screen.getByRole("button", { name: "Show all" });
    expect(all("decide-voice-unfold")).toHaveLength(1);
    expect(unfold).toHaveAttribute("aria-expanded", "false");
    const value = screen.getByText(long);
    expect(value).toHaveClass("line-clamp-4");
    await userEvent.click(unfold);
    expect(value).not.toHaveClass("line-clamp-4");
    expect(screen.getByRole("button", { name: "Show less" })).toBeInTheDocument();
  });

  it("accepts the change or leaves the voice as it is", async () => {
    const { onAnswer } = renderDecide({
      ...VOICE_VIEW,
      decisions: [VOICE_DECISION, { ...VOICE_DECISION, id: "0njy7pfhjp00000000000006" }],
    });
    await userEvent.click(screen.getByRole("button", { name: /^Accept/ }));
    expect(onAnswer).toHaveBeenLastCalledWith(VOICE_DECISION, "keep", { option: 0 });
    await userEvent.click(screen.getByRole("button", { name: /^Leave it as it is/ }));
    expect(onAnswer).toHaveBeenLastCalledWith(
      expect.objectContaining({ id: "0njy7pfhjp00000000000006" }),
      "drop",
      { option: 0 },
    );
  });

  it("takes no Accept for a change that cannot be accepted", () => {
    const { onAnswer } = renderDecide(VOICE_REFUSED_VIEW);
    expect(screen.getByRole("button", { name: /^Accept/ })).toBeDisabled();
    expect(slot("decide-consequence")!.textContent).toContain("without the full text");
    expect(slot("decide-voice")!.textContent).toContain("3 more fields change.");
    key("k");
    expect(onAnswer).not.toHaveBeenCalled();
    key("n");
    expect(onAnswer).toHaveBeenCalledTimes(1);
  });
});

describe("Decide's answers", () => {
  it("records Keep, Not a rule and Later through onAnswer, and selects the next question", async () => {
    const { onAnswer } = renderDecide();
    expect(selectedId()).toBe(DECIDE_IDS.store);

    await userEvent.click(slot("decide-keep")!);
    expect(onAnswer).toHaveBeenLastCalledWith(DISAGREEMENT, "keep", { option: 0 });
    expect(selectedId()).toBe(DECIDE_IDS.quickcast);

    await userEvent.click(slot("decide-drop")!);
    expect(onAnswer).toHaveBeenLastCalledWith(NAME_DECISION, "drop", { option: 0 });
    expect(selectedId()).toBe(DECIDE_IDS.business);

    await userEvent.click(slot("decide-later")!);
    expect(onAnswer).toHaveBeenLastCalledWith(WORD_DECISION, "later", { option: 0 });
    expect(all("decide-item")).toHaveLength(1);
    expect(slot("decide-counts")!.textContent).toBe("1 to decide · 14 kept");
  });

  it("answers with k, n and l, and picks an option by its number", () => {
    const { onAnswer } = renderDecide(NAME_VIEW);
    key("2");
    expect(all("decide-option")[1].getAttribute("aria-checked")).toBe("true");
    key("k");
    expect(onAnswer).toHaveBeenLastCalledWith(NAME_DECISION, "keep", { option: 1 });
    expect(slot("decide-empty")).not.toBeNull();
  });

  it("takes n for Not a rule and l for Later", () => {
    const { onAnswer } = renderDecide();
    key("n");
    expect(onAnswer).toHaveBeenLastCalledWith(DISAGREEMENT, "drop", { option: 0 });
    key("l");
    expect(onAnswer).toHaveBeenLastCalledWith(NAME_DECISION, "later", { option: 0 });
  });

  it("keeps a form typed for Other…, and asks what keeping it does", async () => {
    const onAsk = vi.fn();
    const { onAnswer } = renderDecide(NAME_VIEW, {
      onAsk,
      keepConsequence: ({ form }) => ({ consequence: `If you keep "${form}": it is counted.` }),
    });
    key("4");
    const field = screen.getByRole<HTMLInputElement>("textbox", { name: "Form to write" });
    expect(document.activeElement).toBe(field);
    await userEvent.type(field, "Quick-cast");
    expect(onAsk).toHaveBeenLastCalledWith({ id: DECIDE_IDS.quickcast, form: "Quick-cast" });
    expect(slot("decide-consequence")!.textContent).toBe(
      'If you keep "Quick-cast": it is counted.',
    );
    // A letter typed in the field is a letter, not an answer.
    expect(onAnswer).not.toHaveBeenCalled();
    // This Enter ends the composition of a character.
    fireEvent.keyDown(field, { key: "Enter", isComposing: true });
    expect(onAnswer).not.toHaveBeenCalled();
    await userEvent.type(field, "{Enter}");
    expect(onAnswer).toHaveBeenLastCalledWith(NAME_DECISION, "keep", { other: "Quick-cast" });
  });

  it("leaves a question for later until the page opens again, though every read still holds it", () => {
    const onAnswer = vi.fn().mockResolvedValue(undefined);
    const { rerender } = render(
      <DecideView view={WORD_VIEW} passage={readKapiMart} onAnswer={onAnswer} navigate={vi.fn()} />,
    );
    key("l");
    expect(onAnswer).toHaveBeenLastCalledWith(WORD_DECISION, "later", { option: 0 });
    // The view is read again after the answer, and later recorded nothing.
    rerender(
      <DecideView
        view={{ ...WORD_VIEW, decisions: [...WORD_VIEW.decisions] }}
        passage={readKapiMart}
        onAnswer={onAnswer}
        navigate={vi.fn()}
      />,
    );
    expect(slot("decide-empty")!.textContent).toContain("14 rules kept · 1 left for later");
  });

  it("puts a question back when its answer is not recorded", async () => {
    const onAnswer = vi.fn().mockRejectedValue(new Error("the store is read-only"));
    renderDecide(WORD_VIEW, { onAnswer });
    key("k");
    await waitFor(() => expect(screen.getByText("The answer was not recorded")).toBeTruthy());
    expect(selectedId()).toBe(DECIDE_IDS.business);
    // The reason is drawn in the question's own pane.
    expect(slot("decide-refused")!.textContent).toContain("the store is read-only");
  });

  it("puts a question back when a teammate's change to it still waits for a reviewer", async () => {
    const mira = { kind: "person", name: "Mira Holt" };
    const word = { ...WORD_DECISION, proposed_by: [mira] };
    const onAnswer = vi
      .fn()
      .mockResolvedValueOnce({ answer: "drop", kept: 0, dropped: 1, later: 0, proposed_by: [mira] })
      .mockResolvedValue({ answer: "keep", kept: 1, dropped: 0, later: 0 });
    renderDecide({ ...DECIDE_VIEW, decisions: [word, NAME_DECISION] }, { onAnswer });
    key("n");
    const note = await screen.findByText(
      "Your answer is saved as a suggestion. A reviewer decides.",
    );
    expect(note.getAttribute("role")).toBe("status");
    expect(selectedId()).toBe(DECIDE_IDS.business);
    expect(slot("decide-proposed")!.textContent).toContain("Mira Holt");
    expect(all("decide-item")).toHaveLength(2);

    // The note belongs to that question, and an answer in force leaves none.
    key("j");
    expect(slot("decide-suggested")).toBeNull();
    key("k");
    await waitFor(() => expect(all("decide-item")).toHaveLength(1));
    expect(slot("decide-suggested")).toBeNull();
  });
});

describe("what an answer sends to DecideRule", () => {
  it("names the suggestion, the form a kept name writes, or the side a keep chooses", () => {
    expect(answerArgs(NAME_DECISION, "keep", { option: 1 })).toEqual({
      id: DECIDE_IDS.quickcast,
      form: "Quick cast",
    });
    expect(answerArgs(NAME_DECISION, "keep", { other: " Quick-cast " })).toEqual({
      id: DECIDE_IDS.quickcast,
      form: "Quick-cast",
    });
    expect(answerArgs(NAME_DECISION, "drop", { option: 1 })).toEqual({
      id: DECIDE_IDS.quickcast,
      form: "",
    });
    expect(answerArgs(WORD_DECISION, "keep", { option: 0 })).toEqual({
      id: DECIDE_IDS.business,
      form: "",
    });
    expect(answerArgs(DISAGREEMENT, "keep", { option: 1 })).toEqual({
      id: DECIDE_IDS.market,
      form: "",
    });
    expect(answerArgs(VOICE_DECISION, "keep", { option: 0 })).toEqual({
      id: VOICE_DECISION.id,
      form: "",
      revision: VOICE_DECISION.voice!.revision,
    });
    expect(answerArgs(VOICE_DECISION, "drop", { option: 0 })).toEqual({
      id: VOICE_DECISION.id,
      form: "",
    });
    expect(answerArgs(DISAGREEMENT, "later", { option: 1 })).toEqual({
      id: DECIDE_IDS.store,
      form: "",
    });
  });
});

describe("the Overview's row", () => {
  it("opens the question it names: a suggestion's own id, or one side's", () => {
    const decisions = DECIDE_VIEW.decisions;
    expect(decisionForRow(decisions, `suggested:${DECIDE_IDS.business}`)).toBe(WORD_DECISION);
    expect(decisionForRow(decisions, `conflict:${DECIDE_IDS.market}`)).toBe(DISAGREEMENT);
    expect(decisionForRow(decisions, "suggested:nothing")).toBeUndefined();
    expect(decisionForRow(decisions, undefined)).toBeUndefined();
  });

  it("selects that question when Decide opens", () => {
    renderDecide(DECIDE_VIEW, { defaultSelected: `suggested:${DECIDE_IDS.business}` });
    expect(selectedId()).toBe(DECIDE_IDS.business);
    expect(slot("decide-question-text")!.textContent).toBe("Keep this as a rule?");
  });
});

describe("Decide without answers", () => {
  it("draws the question and its evidence and no Keep, Not a rule or Later", () => {
    renderDecide(NAME_VIEW, { onAnswer: undefined });
    expect(slot("decide-question-text")!.textContent).toBe(
      "Which spelling should the project use?",
    );
    expect(all("decide-option")).toHaveLength(3);
    expect(slot("decide-actions")).toBeNull();
    expect(screen.queryByRole("button", { name: /Keep/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /Not a rule/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /Later/ })).toBeNull();
    expect(screen.queryByRole("textbox", { name: "Form to write" })).toBeNull();
  });

  it("takes no answer from the keyboard", () => {
    renderDecide(DECIDE_VIEW, { onAnswer: undefined });
    key("k");
    key("n");
    expect(selectedId()).toBe(DECIDE_IDS.store);
    expect(all("decide-item")).toHaveLength(4);
  });
});

describe("where Decide leads", () => {
  it("opens a document at the place, with the question for the way back", async () => {
    const { navigate } = renderDecide(WORD_VIEW);
    const at = {
      kind: "reader",
      path: "site/about.html",
      block: "p2",
      from: `suggested:${DECIDE_IDS.business}`,
    };
    await userEvent.click(slot("decide-open-file")!);
    expect(navigate).toHaveBeenLastCalledWith({
      ...at,
      at: expect.objectContaining({ doc: at.path, block: "p2" }),
    });
    // The places read above it open the same way, each at its own block.
    await screen.findByText(/adds a second host/);
    await userEvent.click(screen.getByRole("button", { name: "Next place" }));
    await userEvent.click(screen.getByRole("button", { name: "Next place" }));
    await screen.findByText(/began as a shop/);
    await userEvent.click(screen.getByRole("button", { name: /Open the document/ }));
    expect(navigate).toHaveBeenLastCalledWith({
      ...at,
      block: "p4",
      at: expect.objectContaining({ doc: at.path, block: "p4", words: expect.any(String) }),
    });
  });

  it("shows the file without a link, and no way to the Overview, when the host opens neither", () => {
    renderDecide(WORD_VIEW, { canNavigate: () => false });
    expect(slot("decide-open-file")).toBeNull();
    expect(slot("decide-evidence")!.textContent).toContain("about.html");
  });

  it("shows a person with no name by the name the host gives", () => {
    const view: RulesDecideView = {
      ...WORD_VIEW,
      decisions: [{ ...WORD_DECISION, recorded_by: { kind: "person" } }],
    };
    renderDecide(view, { nameOf: () => "Ada Lovelace" });
    expect(slot("decide-recorded")!.textContent).toContain("Ada Lovelace");
  });

  it("shows a person with no name as you when the host gives none", () => {
    const view: RulesDecideView = {
      ...WORD_VIEW,
      decisions: [{ ...WORD_DECISION, recorded_by: { kind: "person" } }],
    };
    renderDecide(view);
    expect(slot("decide-recorded")!.textContent).toContain("you");
  });

  it("names the teammate whose keep waits for approval", () => {
    const mira = { kind: "person", name: "Mira Holt" };
    const view: RulesDecideView = {
      ...WORD_VIEW,
      decisions: [{ ...WORD_DECISION, proposed_by: [mira] }],
    };
    renderDecide(view);
    expect(slot("decide-proposed")!.textContent).toContain("Proposed by");
    expect(slot("decide-proposed")!.textContent).toContain("Mira Holt");
    expect(slot("decide-keep")).not.toBeNull();
  });

  it("says a proposer has no name, and names each of two", () => {
    const view: RulesDecideView = {
      ...WORD_VIEW,
      decisions: [{ ...WORD_DECISION, proposed_by: [{ kind: "person" }, { kind: "person" }] }],
    };
    renderDecide(view, { nameOf: () => "Ada Lovelace" });
    const text = slot("decide-proposed")!.textContent;
    expect(text!.match(/Unnamed member/g)).toHaveLength(2);
    expect(text).not.toContain("Ada Lovelace");
  });

  it("names nobody when no one decided yet", () => {
    renderDecide(WORD_VIEW);
    expect(slot("decide-proposed")).toBeNull();
  });
});

describe("Decide on a host that assigns questions", () => {
  const MEMBERS = [
    { id: "u-me", name: "Ada Holt", me: true },
    { id: "u-mira", name: "Mira Holt" },
  ];
  // The name is the reader's; the word is a teammate's; the rest are no one's.
  const ASSIGNED: RulesDecideView = {
    ...DECIDE_VIEW,
    decisions: DECIDE_VIEW.decisions.map((d) => {
      if (d.id === NAME_DECISION.id) {
        return { ...d, assignee: { kind: "person" }, assignee_id: "u-me" };
      }
      if (d.id === WORD_DECISION.id) {
        return { ...d, assignee: { kind: "person", name: "Mira Holt" }, assignee_id: "u-mira" };
      }
      return d;
    }),
  };
  const assignee = () => all("decide-assignee").map((el) => el.textContent);

  function renderAssigning(extra: Partial<DecideViewProps> = {}) {
    const onAssign = vi.fn().mockResolvedValue(undefined);
    const out = renderDecide(ASSIGNED, { onAssign, members: MEMBERS, ...extra });
    return { ...out, onAssign };
  }

  it("ends each row with who holds the question, or a dash", () => {
    renderAssigning();
    expect(slot("decide-columns")!.textContent).toBe("SuggestionsAssigned to");
    expect(assignee()).toEqual(["–", "You", "Mira Holt", "–"]);
  });

  it("names the reader by the name the host gives", () => {
    renderAssigning({ nameOf: (who) => (who.name ? undefined : "Ada Holt") });
    expect(assignee()[1]).toBe("Ada Holt");
  });

  it("assigns the selected question to the member picked, or to nobody", async () => {
    const { onAssign } = renderAssigning({ defaultSelected: `suggested:${WORD_DECISION.id}` });
    const picker = screen.getByRole("combobox", { name: "Assigned to" });
    expect(picker).toHaveTextContent("Mira Holt");
    await userEvent.click(picker);
    await userEvent.click(screen.getByRole("option", { name: "Ada Holt" }));
    expect(onAssign).toHaveBeenLastCalledWith(
      expect.objectContaining({ id: WORD_DECISION.id }),
      "u-me",
    );
    expect(assignee()[2]).toBe("Ada Holt");

    await userEvent.click(screen.getByRole("combobox", { name: "Assigned to" }));
    await userEvent.click(screen.getByRole("option", { name: "Nobody" }));
    expect(onAssign).toHaveBeenLastCalledWith(
      expect.objectContaining({ id: WORD_DECISION.id }),
      null,
    );
    expect(assignee()[2]).toBe("–");
  });

  it("puts an assignment back when it is not recorded", async () => {
    const onAssign = vi.fn().mockRejectedValue(new Error("not a member"));
    renderDecide(ASSIGNED, {
      onAssign,
      members: MEMBERS,
      defaultSelected: `suggested:${WORD_DECISION.id}`,
    });
    await userEvent.click(screen.getByRole("combobox", { name: "Assigned to" }));
    await userEvent.click(screen.getByRole("option", { name: "Nobody" }));
    expect(await screen.findByText("The assignment was not recorded")).toBeInTheDocument();
    expect(assignee()[2]).toBe("Mira Holt");
  });

  it("narrows the list to the questions assigned to the reader", async () => {
    renderAssigning();
    const mine = screen.getByRole("button", { name: /Assigned to me/ });
    expect(mine).toHaveTextContent("Assigned to me1");
    await userEvent.click(mine);
    expect(all("decide-item").map((r) => r.getAttribute("data-id"))).toEqual([NAME_DECISION.id]);
    expect(selectedId()).toBe(NAME_DECISION.id);
    // The counts still state every question waiting.
    expect(slot("decide-counts")!.textContent).toBe("4 to decide · 14 kept");
    await userEvent.click(mine);
    expect(all("decide-item")).toHaveLength(4);
  });

  it("says nothing is assigned to the reader, with the way back to every question", async () => {
    renderDecide(DECIDE_VIEW, { onAssign: vi.fn(), members: MEMBERS, defaultAssignedToMe: true });
    expect(screen.getByText("Nothing assigned to you.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Show every question" }));
    expect(all("decide-item")).toHaveLength(4);
  });

  it("leaves a question's assignee as it is when it is left for later", async () => {
    const { onAssign, onAnswer } = renderAssigning({
      defaultSelected: `suggested:${NAME_DECISION.id}`,
    });
    await userEvent.click(screen.getByRole("button", { name: /Later/ }));
    expect(onAnswer).toHaveBeenCalledWith(
      expect.objectContaining({ id: NAME_DECISION.id }),
      "later",
      expect.anything(),
    );
    expect(onAssign).not.toHaveBeenCalled();
  });

  it("counts a question as the reader's by the member id, whatever name it carries", async () => {
    const named: RulesDecideView = {
      ...ASSIGNED,
      decisions: ASSIGNED.decisions.map((d) =>
        d.id === NAME_DECISION.id ? { ...d, assignee: { kind: "person", name: "Ada Holt" } } : d,
      ),
    };
    renderDecide(named, { onAssign: vi.fn(), members: MEMBERS });
    expect(assignee()[1]).toBe("Ada Holt");
    await userEvent.click(screen.getByRole("button", { name: /Assigned to me/ }));
    expect(all("decide-item").map((r) => r.getAttribute("data-id"))).toEqual([NAME_DECISION.id]);
  });

  it("shows an assignee known by name alone as the picker's value", () => {
    const byName: RulesDecideView = {
      ...ASSIGNED,
      decisions: ASSIGNED.decisions.map((d) =>
        d.id === WORD_DECISION.id ? { ...d, assignee_id: undefined } : d,
      ),
    };
    renderDecide(byName, {
      onAssign: vi.fn(),
      members: MEMBERS,
      defaultSelected: `suggested:${WORD_DECISION.id}`,
    });
    expect(screen.getByRole("combobox", { name: "Assigned to" })).toHaveTextContent("Mira Holt");
  });

  it("draws no column, picker or filter without onAssign", () => {
    renderDecide(ASSIGNED, { members: MEMBERS, defaultAssignedToMe: true });
    expect(slot("decide-columns")).toBeNull();
    expect(all("decide-assignee")).toHaveLength(0);
    expect(slot("decide-assign")).toBeNull();
    expect(slot("decide-mine")).toBeNull();
    expect(all("decide-item")).toHaveLength(4);
  });
});
