/**
 * The pane that decides one waiting translation. The translation is read in its
 * document, and in two texts side by side while it is edited or when no
 * document shows it. A part with nothing to say is left out, and one that could
 * not be read says that.
 */
import { describe, it, expect, onTestFinished, vi } from "vite-plus/test";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ContentChangeSet } from "@neokapi/editor";
import type { ChangeResult } from "@neokapi/contract-types";
import type { QueueEntry } from "@neokapi/project-screens";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import { TranslationDetail } from "../components/review/TranslationDetail";
import { createMockAdapter, type MockAdapter } from "../stories/mock-adapter";
import { emptyReviewContext, sampleProject } from "../stories/fixtures";
import {
  readWaiting,
  translationEntry,
  waitingBlock,
  waitingPlace,
} from "../stories/reviewFixtures";
import type { BlockInfo, CheckIssue, ReviewContext } from "../types/api";
import { act, paneProps, renderPane } from "./reviewPane";
import { rewrite } from "./rewrite";

const entry = (over: Partial<QueueEntry> = {}): QueueEntry => ({ ...translationEntry, ...over });

interface Setup {
  /** Reads the translation's document. Without it no document places it. */
  read?: PassageRead;
  block?: Partial<BlockInfo>;
  issues?: CheckIssue[];
  context?: Partial<ReviewContext>;
  entry?: Partial<QueueEntry>;
  prepare?: (adapter: MockAdapter) => void;
}

async function open({ read, block, issues = [], context, entry: over, prepare }: Setup = {}) {
  const adapter = createMockAdapter([waitingBlock(block)]);
  vi.spyOn(adapter, "runCheck").mockResolvedValue(issues);
  vi.spyOn(adapter, "getReviewContext").mockResolvedValue({
    ...emptyReviewContext("b1", "messages.json", "fr-FR"),
    ...context,
  });
  prepare?.(adapter);
  const props = {
    ...paneProps(entry({ ...(read && { place: waitingPlace }), ...over })),
    ...(read && { read: vi.fn(read) }),
  };
  const { client } = renderPane(
    adapter,
    <TranslationDetail {...props} project={sampleProject} stream="main" />,
  );
  await waitFor(() =>
    expect(document.querySelector("[data-slot='review-verdict']")).not.toBeNull(),
  );
  // What the app does when its window gets the focus back.
  const readAgain = () => client.refetchQueries({ queryKey: ["review-translation"] });
  return { adapter, readAgain, ...props };
}

const source = () => document.querySelector<HTMLElement>("[data-slot='review-source']")!;
const target = () => document.querySelector<HTMLElement>("[data-slot='review-target']")!;
/** Selects words of an element's text, as a reader does with the pointer. */
function select(el: HTMLElement, words: string) {
  const text = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  while (text.nextNode()) {
    const at = text.currentNode.nodeValue!.indexOf(words);
    if (at < 0) continue;
    const range = document.createRange();
    range.setStart(text.currentNode, at);
    range.setEnd(text.currentNode, at + words.length);
    getSelection()!.removeAllRanges();
    getSelection()!.addRange(range);
    return;
  }
  throw new Error(`no "${words}" in "${el.textContent}"`);
}

const chips = (el: HTMLElement) =>
  [...el.querySelectorAll("[data-inline-code]")].map((c) => c.textContent);

/** The result of a change refused while a push is applied to the stream. */
const pushing = (set: ContentChangeSet): ChangeResult => ({
  schema: "kapi.change-result/v1",
  status: "refused",
  record: null,
  docs: [],
  ops: set.ops.map((op, i) => ({
    i,
    op: op.op,
    status: "refused",
    error: { code: "busy", message: "a push is being applied to this stream" },
  })),
});

describe("deciding a translation", () => {
  it("approves the wording that was read, by its key too", async () => {
    const { adapter, onAnswered } = await open();
    expect(act("approve")).toHaveTextContent("Approve");
    fireEvent.keyDown(document.body, { key: "a" });
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
    expect(adapter.opsOf("decide")).toMatchObject([{ outcome: "establish" }]);
  });

  it("rejects it with what is wrong, for the next draft", async () => {
    const { adapter, onAnswered } = await open();
    expect(act("reject")).toHaveTextContent("Reject");
    fireEvent.keyDown(document.body, { key: "r" });
    const asks = within(await screen.findByRole("dialog", { name: "What is wrong?" }));
    await userEvent.click(asks.getByRole("button", { name: "Wrong term" }));
    await userEvent.type(asks.getByRole("textbox"), "Mot de passe{Enter}");
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
    expect(adapter.opsOf("decide")).toMatchObject([{ outcome: "reject", reasons: ["wrong_term"] }]);
    expect(adapter.changeSetCalls[0]).toMatchObject({ set: { note: "Mot de passe" } });
  });

  it("records nothing for Later", async () => {
    const { adapter, onAnswered } = await open();
    await userEvent.click(act("later"));
    expect(onAnswered).toHaveBeenCalledWith({ outcome: "later" });
    expect(adapter.changeSetCalls).toHaveLength(0);
  });

  it("shows a translation someone changed since, before anything is approved", async () => {
    const { adapter, onAnswered } = await open();
    adapter.editElsewhere("b1", "fr-FR", "Changez votre mot de passe");
    await userEvent.click(act("approve"));

    const dialog = await screen.findByTestId("stale-prompt");
    expect(within(dialog).getByTestId("stale-current")).toHaveTextContent(
      "Changez votre mot de passe",
    );
    await userEvent.click(within(dialog).getByTestId("stale-keep"));
    expect(adapter.opsOf("decide")).toHaveLength(1);
    expect(onAnswered).not.toHaveBeenCalled();
    await waitFor(() => expect(target()).toHaveTextContent("Changez votre mot de passe"));
  });

  it("decides nothing beside an original that changed, and shows the new one", async () => {
    const { adapter, onAnswered } = await open();
    adapter.rewriteOriginal("b1", "Choose a new password");
    await userEvent.click(act("approve"));
    expect(await screen.findByText(/^Nothing was decided/)).toBeVisible();
    await waitFor(() => expect(source()).toHaveTextContent("Choose a new password"));
    expect(onAnswered).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Close" }));
    await userEvent.click(act("approve"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
  });

  it("keeps the item and says why when a push is being applied", async () => {
    const { onAnswered } = await open({
      prepare: (adapter) =>
        vi
          .spyOn(adapter, "applyChanges")
          .mockImplementationOnce(async (_ws, _project, set) => pushing(set)),
    });
    await userEvent.click(act("approve"));
    expect(await screen.findByText(/A push is being applied to this project/)).toBeVisible();
    expect(onAnswered).not.toHaveBeenCalled();
  });

  it("leaves the decision to a member who may review the language", async () => {
    await open({
      prepare: (adapter) =>
        vi
          .spyOn(adapter, "getCallerPermissions")
          .mockResolvedValue({ permissions: ["view_content", "translate"], languages: [] }),
    });
    await waitFor(() => expect(act("approve")).toBeDisabled());
    expect(act("approve")).toHaveAttribute("title", expect.stringContaining("review permission"));
    expect(act("reject")).toBeNull();
    fireEvent.keyDown(document.body, { key: "r" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("says that the item no longer waits when another member decided it", async () => {
    const adapter = createMockAdapter([
      waitingBlock({ targets: { "fr-FR": { text: "Réglages", status: "established" } } }),
    ]);
    renderPane(
      adapter,
      <TranslationDetail {...paneProps(entry())} project={sampleProject} stream="main" />,
    );
    expect(await screen.findByText("It no longer waits.")).toBeInTheDocument();
  });
});

describe("correcting a translation", () => {
  // The block a save leaves behind is the server's to report.
  it("shows the block as the server holds it after a save", async () => {
    const { onAnswered } = await open({
      prepare: (adapter) =>
        vi
          .spyOn(adapter, "getBlock")
          .mockResolvedValue(
            waitingBlock({ targets: { "fr-FR": { text: "Du serveur", status: "draft" } } }),
          ),
    });
    await userEvent.click(act("edit"));
    await userEvent.click(screen.getByTestId("unified-save"));
    await waitFor(() => expect(target()).toHaveTextContent("Du serveur"));
    expect(onAnswered).not.toHaveBeenCalled();
  });

  describe("while another member works on it", () => {
    const editor = () => document.querySelector<HTMLElement>("[data-slot='review-editor']")!;
    const field = () => editor().querySelector<HTMLElement>("[contenteditable='true'], textarea")!;
    const since = () => document.querySelector("[data-slot='review-since']");

    async function write() {
      const opened = await open();
      await userEvent.click(act("edit"));
      const typed = field();
      return { ...opened, typed };
    }

    it("keeps the editor when it was approved meanwhile, and says so", async () => {
      const { adapter, readAgain, typed } = await write();
      vi.spyOn(adapter, "getPendingTranslation").mockResolvedValue(null);
      await readAgain();
      await waitFor(() => expect(since()).toHaveTextContent(/decided after you opened it/));
      expect(field()).toBe(typed);
      expect(typed).toBeInTheDocument();
      await userEvent.click(screen.getByTestId("unified-save"));
      expect(await screen.findByText("It no longer waits.")).toBeInTheDocument();
      expect(adapter.opsOf("set_content")).toHaveLength(1);
    });

    it("keeps the editor when it was rewritten meanwhile, and shows both texts on Save", async () => {
      const { adapter, readAgain, typed } = await write();
      adapter.editElsewhere("b1", "fr-FR", "Changez votre mot de passe");
      await readAgain();
      await waitFor(() => expect(since()).toHaveTextContent(/changed after you opened it/));
      expect(field()).toBe(typed);
      const scrolled = vi.fn();
      Element.prototype.scrollIntoView = scrolled;
      onTestFinished(() => void Reflect.deleteProperty(Element.prototype, "scrollIntoView"));
      await userEvent.click(screen.getByTestId("unified-save"));
      const dialog = await screen.findByTestId("stale-prompt");
      expect(within(dialog).getByTestId("stale-current")).toHaveTextContent(
        "Changez votre mot de passe",
      );
      expect(field()).toBe(typed);
      // The question opens above the editor, which can be all that is on screen.
      expect(scrolled.mock.contexts).toContain(dialog.closest("[class*='scroll-mt']"));
      // The editor takes more words, and those are the ones that are saved.
      rewrite(field(), "Réinitialisez", "Choisissez");
      await waitFor(() =>
        expect(within(dialog).getByTestId("stale-mine")).toHaveTextContent(/^Choisissez/),
      );
      await userEvent.click(within(dialog).getByTestId("stale-reapply"));
      await waitFor(() => expect(target()).toHaveTextContent("Choisissez votre mot de passe"));
      expect(adapter.opsOf("set_content")[1]).toMatchObject({
        if_match: expect.not.stringMatching(adapter.opsOf("set_content")[0].if_match!),
        text: "Choisissez votre mot de passe",
      });
    });

    it("keeps the editor when the translation cannot be read again", async () => {
      const { adapter, readAgain, typed } = await write();
      vi.spyOn(adapter, "getPendingTranslation").mockRejectedValue(new Error("offline"));
      await readAgain();
      expect(field()).toBe(typed);
      expect(screen.queryByText("The translation could not be read")).toBeNull();
    });
  });

  it("keeps the saved wording when that read fails", async () => {
    await open({
      prepare: (adapter) => vi.spyOn(adapter, "getBlock").mockRejectedValue(new Error("offline")),
    });
    await userEvent.click(act("edit"));
    await userEvent.click(screen.getByTestId("unified-save"));
    await waitFor(() => expect(target()).toHaveTextContent("Réinitialisez votre mot de passe"));
  });

  it("shows the findings that refuse a save, and saves anyway on request", async () => {
    const { adapter } = await open({
      prepare: (a) => {
        a.failingCheck = [
          { rule: "placeholders.integrity", message: "A variable is missing", fails: true },
        ];
      },
    });
    await userEvent.click(act("edit"));
    await userEvent.click(screen.getByTestId("unified-save"));
    const dialog = await screen.findByTestId("gate-prompt");
    expect(within(dialog).getByTestId("check-finding")).toHaveTextContent("A variable is missing");
    await userEvent.click(within(dialog).getByTestId("findings-override"));
    await waitFor(() => expect(adapter.changeSetCalls).toHaveLength(2));
    expect(adapter.changeSetCalls[1].set.gate).toBe("report");
  });

  it("checks again when the words that were refused have changed", async () => {
    const { adapter } = await open({
      prepare: (a) => {
        a.failingCheck = [{ rule: "terms.vocabulary", message: "Say accès", fails: true }];
      },
    });
    await userEvent.click(act("edit"));
    await userEvent.click(screen.getByTestId("unified-save"));
    await screen.findByTestId("gate-prompt");
    rewrite(
      document.querySelector("[data-slot='review-editor'] [contenteditable]"),
      "mot de passe",
      "accès",
    );
    await waitFor(() => expect(screen.queryByTestId("gate-prompt")).toBeNull());
    await userEvent.click(screen.getByTestId("unified-save"));
    await waitFor(() => expect(adapter.changeSetCalls).toHaveLength(2));
    expect(adapter.changeSetCalls[1].set).toMatchObject({
      ops: [{ text: "Réinitialisez votre accès" }],
    });
    expect(adapter.changeSetCalls[1].set.gate).toBeUndefined();
  });

  // The match holds a variable, and its text spells the code flat: a save of
  // the text would store literal braces where the variable was.
  it("saves a content-memory match with its codes", async () => {
    const { adapter } = await open({
      context: {
        history: {
          match: {
            source: "Hello {{name}}",
            target: "Bonjour {{name}}",
            target_runs: [
              { text: "Bonjour " },
              { ph: { id: "1", type: "fmt", data: "", equiv: "{name}" } },
            ],
            score: 100,
            kind: "exact",
          },
        },
      },
    });
    await userEvent.click(await screen.findByTestId("memory-match-use"));
    await waitFor(() => expect(adapter.changeSetCalls).toHaveLength(1));
    const sent = JSON.stringify(adapter.changeSetCalls[0].set.ops);
    expect(sent).toContain('"equiv":"{name}"');
    expect(sent).not.toContain("{{");
  });
});

describe("a translation in its document", () => {
  const place = () => document.querySelector<HTMLElement>("[data-passage-place]")!;
  const inPlace = (side: "source" | "edition") =>
    place().querySelector<HTMLElement>(`[data-passage-side="${side}"]`)!;

  it("is shown there in both languages, and nowhere twice", async () => {
    const { onOpenDocument } = await open({ read: readWaiting });
    await waitFor(() => expect(place()).not.toBeNull());
    expect(inPlace("edition")).toHaveTextContent("Réinitialisez votre mot de passe");
    expect(inPlace("source")).toHaveTextContent("Reset your password");
    expect(screen.getByText(/un lien valable une heure/)).toBeInTheDocument();
    expect(source()).toBeNull();
    expect(target()).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Open the document" }));
    expect(onOpenDocument).toHaveBeenCalledWith(expect.objectContaining(waitingPlace));
  });

  it("opens the two texts to edit, and reads the document again after the save", async () => {
    const { read } = await open({
      read: readWaiting,
      prepare: (adapter) =>
        vi.spyOn(adapter, "getBlock").mockResolvedValue(
          waitingBlock({
            targets: { "fr-FR": { text: "Du serveur", status: "draft" } },
            target_revisions: { "fr-FR": "r:2" },
          }),
        ),
    });
    await waitFor(() => expect(place()).not.toBeNull());
    await userEvent.click(act("edit"));
    expect(source()).toHaveTextContent("Reset your password");
    expect(document.querySelector("[data-slot='review-editor']")).not.toBeNull();
    const reads = read.mock.calls.length;
    await userEvent.click(screen.getByTestId("unified-save"));
    await waitFor(() => expect(read.mock.calls.length).toBeGreaterThan(reads));
    expect(source()).toBeNull();
  });

  it("decides the texts the document shows, and none before it shows them", async () => {
    // The document was read before the translation was saved again.
    const older: PassageRead = async (request) => {
      const passage = await readWaiting(request);
      const [first, ...rest] = passage.units;
      const edition = { ...first.edition!, rev: "r:older", runs: [{ text: "Ouvrez" }] };
      return { ...passage, units: [{ ...first, edition }, ...rest] };
    };
    let show = () => {};
    const { adapter, onAnswered, read } = await open({
      read: (request) =>
        new Promise((resolve) => {
          show = () => resolve(older(request));
        }),
    });
    expect(act("approve")).toBeDisabled();
    expect(act("reject")).toBeDisabled();
    show();
    await waitFor(() => expect(act("approve")).toBeEnabled());
    await userEvent.click(act("approve"));
    expect(await screen.findByTestId("stale-prompt")).toBeVisible();
    expect(adapter.opsOf("decide")).toMatchObject([{ if_match: "r:older" }]);
    expect(onAnswered).not.toHaveBeenCalled();
    expect(read).toHaveBeenCalled();
  });

  it("reads the document again when the original beside it changed", async () => {
    const { adapter, read } = await open({ read: readWaiting });
    await waitFor(() => expect(act("approve")).toBeEnabled());
    adapter.rewriteOriginal("b1", "Choose a new password");
    const reads = read.mock.calls.length;
    await userEvent.click(act("approve"));
    expect(await screen.findByText(/^Nothing was decided/)).toBeVisible();
    await waitFor(() => expect(read.mock.calls.length).toBeGreaterThan(reads));
  });

  it("falls back to the two texts when the document cannot be read", async () => {
    await open({ read: async () => Promise.reject(new Error("offline")) });
    await waitFor(() => expect(target()).toHaveTextContent("Réinitialisez votre mot de passe"));
    expect(source()).toHaveTextContent("Reset your password");
  });

  it("adds the words selected in the source text to the terms", async () => {
    await open({ read: readWaiting });
    await waitFor(() => expect(place()).not.toBeNull());
    const mark = screen.getByRole("button", { name: "Add a term" });
    expect(mark).toBeDisabled();
    select(inPlace("edition"), "mot de passe");
    fireEvent.mouseUp(inPlace("edition"));
    expect(mark).toBeDisabled();
    select(inPlace("source"), "password");
    fireEvent.mouseUp(inPlace("source"));
    await userEvent.click(mark);
    expect(await screen.findByDisplayValue("password")).toBeInTheDocument();
    await userEvent.type(screen.getByRole("textbox", { name: /^Translation/ }), "mot de passe");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("Added to the terms.")).toBeInTheDocument();
  });

  it("proposes a change to the whole source text, whatever is selected", async () => {
    await open({ read: readWaiting });
    await waitFor(() => expect(place()).not.toBeNull());
    select(inPlace("source"), "password");
    fireEvent.mouseUp(inPlace("source"));
    await userEvent.click(screen.getByRole("button", { name: "Propose a source change" }));
    expect(await screen.findByRole("group", { name: /Proposed source/ })).toHaveTextContent(
      "Reset your password",
    );
  });

  it("offers no proposal for a source with a form for each number", async () => {
    await open({
      block: {
        source_runs: [{ plural: { pivot: "n", forms: { other: [{ text: "passwords" }] } } }],
      },
    });
    expect(await screen.findByRole("button", { name: "Add a term" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Propose a source change" })).toBeNull();
  });
});

describe("the two sides of a translation", () => {
  const resetDate = {
    ph: { id: "1", type: "code:variable", data: "{{.ResetDate}}", equiv: "{{.ResetDate}}" },
  };

  it("show a variable as the same mark, and the text around it", async () => {
    await open({
      block: {
        source: "Your credits reset on .",
        source_runs: [{ text: "Your credits reset on " }, resetDate, { text: "." }],
        targets: { "fr-FR": { text: "Vos crédits se renouvellent le .", status: "translated" } },
        targets_runs: {
          "fr-FR": [{ text: "Vos crédits se renouvellent le " }, resetDate, { text: "." }],
        },
        has_inline_codes: true,
      },
    });
    expect(chips(source())).toHaveLength(1);
    expect(chips(target())).toEqual(chips(source()));
    expect(source()).toHaveTextContent("Your credits reset on");
    expect(source().className).toBe(target().className);
  });

  it("are written each in its own direction", async () => {
    await open({
      entry: { id: "b1::ar", locale: "ar" },
      block: { targets: { ar: { text: "أعد التعيين", status: "translated" } } },
    });
    expect(source()).toHaveAttribute("dir", "ltr");
    expect(target()).toHaveAttribute("dir", "rtl");
  });
});

describe("what is known about a translation", () => {
  const range = (start: number, end: number) => ({
    kind: "range" as const,
    start: { run: 0, offset: start },
    end: { run: 0, offset: end },
  });

  it("marks the words a check and the voice profile name", async () => {
    await open({
      issues: [
        {
          type: "terminology",
          severity: "error",
          message: "Uses a forbidden rendering.",
          original_text: "mot de passe",
          suggestion: "code secret",
          position: range(20, 32),
        },
      ],
      context: {
        judgement: {
          findings: [
            {
              category: "compliance",
              fails: true,
              message: "Uses a term the profile forbids.",
              original_text: "Réinitialisez",
              suggestion: "Changez",
              position: range(0, 13),
            },
          ],
        },
      },
    });
    expect(document.querySelector("[data-verdict]")).toHaveTextContent("Fails: checks");
    const anchored = await screen.findByTestId("anchored-target");
    await waitFor(() =>
      expect([...anchored.querySelectorAll("mark")].map((m) => m.textContent)).toEqual([
        "Réinitialisez",
        "mot de passe",
      ]),
    );
    expect(anchored).toHaveTextContent("Réinitialisez votre mot de passe");
    expect(screen.getByTestId("finding-issue-0-suggestion")).toHaveTextContent("code secret");
    expect(screen.getByTestId("finding-voice-0-suggestion")).toHaveTextContent("Changez");
  });

  const cards = () =>
    ["review-findings", "review-point", "review-history", "review-provenance"].filter((slot) =>
      document.querySelector(`[data-slot='${slot}']`),
    );

  it("draws no card where nothing was found, matched, decided or bound", async () => {
    await open({
      prepare: (adapter) => {
        adapter.blockEvidence = {
          b1: { term_compliance: "compliant", voice_score: 94, voice_bar: 90 },
        };
      },
    });
    expect(document.querySelector("[data-verdict]")).toHaveTextContent("Passes every check");
    expect(cards()).toEqual([]);
  });

  it("counts what the checks report in the header, where none of it fails", async () => {
    await open({
      issues: [{ type: "length", severity: "warning", message: "The text is long" }],
      prepare: (adapter) => {
        adapter.blockEvidence = {
          b1: { term_compliance: "compliant", voice_score: 94, voice_bar: 90 },
        };
      },
    });
    expect(document.querySelector("[data-verdict]")).toHaveTextContent("1 finding");
    expect(cards()).toEqual(["review-findings"]);
  });

  it("says in the header why something was not checked", async () => {
    await open({
      prepare: (adapter) => {
        adapter.blockEvidence = { b1: { term_compliance: "compliant", voice_bar: 90 } };
      },
    });
    expect(document.querySelector("[data-verdict]")).toHaveTextContent("Not checked: voice");
    expect(screen.getByText("This wording has no voice score yet.")).toBeInTheDocument();
    expect(cards()).toEqual([]);
  });

  it("says that what is known could not be read, which is not the same as nothing", async () => {
    await open({
      prepare: (adapter) =>
        vi.spyOn(adapter, "getReviewContext").mockRejectedValue(new Error("offline")),
    });
    expect(
      await screen.findByText("The rules and the history could not be read"),
    ).toBeInTheDocument();
  });

  it("shows an agent's pre-review and a member's self-review beside the verdict", async () => {
    await open({
      prepare: (adapter) => {
        const read = adapter.getPendingTranslation;
        adapter.getPendingTranslation = async (...args) => {
          const waiting = await read(...args);
          return (
            waiting && {
              ...waiting,
              pre_review: { score: 84, reviewer: "claude" },
              self_review: { by: "Maria Schmidt", at: "2026-12-20T09:00:00Z" },
            }
          );
        };
      },
    });
    expect(screen.getByText("AI review: 84")).toBeInTheDocument();
    expect(screen.getByText("Self-reviewed by Maria Schmidt")).toBeInTheDocument();
  });
});
