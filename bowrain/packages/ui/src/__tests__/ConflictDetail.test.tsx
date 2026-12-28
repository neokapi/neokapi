// The pane of a conflict: a source text that a push and Bowrain disagree about.
import { useState } from "react";
import { describe, it, expect, vi } from "vite-plus/test";
import { act as reactAct, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { QueueConflict } from "@neokapi/project-screens";
import { ConflictDetail } from "../components/review/ConflictDetail";
import { apiErrorFromResponse } from "../errors/ApiError";
import { sampleProject } from "../stories/fixtures";
import { createMockAdapter } from "../stories/mock-adapter";
import {
  conflictEntry,
  conflictPlace,
  conflictRemoved,
  conflictTexts,
  conflictWithCodes,
  readConflict,
} from "../stories/reviewFixtures";
import type { ConflictAnswer, DecideConflictResult } from "../types/api";
import { act, paneProps, renderPane } from "./reviewPane";

const refuse = (status: number, body: Record<string, unknown>) =>
  apiErrorFromResponse(status, JSON.stringify(body));
/** The refusal of an answer about texts that have changed since. */
const stale = (now: QueueConflict) =>
  refuse(409, { error: "the text changed", code: "stale", entry: conflictEntry(now) });
const ended = () => refuse(404, { error: "no longer open", code: "conflict_ended" });

function open(conflict: QueueConflict = conflictTexts, ...refusals: Error[]) {
  const adapter = createMockAdapter([]);
  const answers: ConflictAnswer[] = [];
  adapter.decideConflict = vi.fn(
    async (_ws, _project, _id, answer): Promise<DecideConflictResult> => {
      answers.push(answer);
      const refusal = refusals.shift();
      if (refusal) throw refusal;
      return { ok: true, run_started: true };
    },
  );
  const props = { ...paneProps(conflictEntry(conflict)), read: vi.fn(readConflict(conflict)) };
  const view = renderPane(adapter, <ConflictDetail {...props} project={sampleProject} />);
  return { answers, decideConflict: adapter.decideConflict, ...props, ...view };
}

const cell = (slot: string) => document.querySelector<HTMLElement>(`[data-slot="${slot}"]`);
const texts = () => [cell("review-server-text"), cell("review-pushed-text")];
const marked = (el: HTMLElement | null) =>
  [...el!.querySelectorAll("mark")].map((m) => m.textContent);
const press = (key: string, repeat = false) => fireEvent.keyDown(document.body, { key, repeat });
const field = () => document.querySelector<HTMLElement>("[contenteditable='true']")!;
const save = () => userEvent.click(screen.getByTestId("unified-save"));

// The editor tells a paste from a drop by the names of these two events, which
// jsdom does not have.
vi.stubGlobal("DragEvent", class DragEvent extends MouseEvent {});
vi.stubGlobal("ClipboardEvent", class ClipboardEvent extends Event {});

/** Writes at the end of the open editor, as a paste does. */
async function write(text: string) {
  await waitFor(() => expect(field()).toBeInTheDocument());
  fireEvent.paste(field(), {
    clipboardData: { types: ["text/plain"], files: [], items: [], getData: () => text },
  });
  await waitFor(() => expect(field()).toHaveTextContent(text.trim()));
}

describe("a text that changed in Bowrain and in the file", () => {
  it("shows both with what differs, in the document, with who pushed", async () => {
    const { read } = open();
    const [server, pushed] = texts();
    expect(server).toHaveTextContent("Each invoice lists every seat on your plan.");
    expect(marked(server)).toEqual(["Each", "lists every seat on"]);
    expect(pushed).toHaveTextContent("An invoice names the seats of your plan.");
    expect(marked(pushed)).toEqual(["An", "names the seats of"]);
    expect(screen.getByRole("region", { name: "In Bowrain" })).toContainElement(server);
    expect(screen.getByRole("region", { name: "In the file" })).toContainElement(pushed);
    expect(screen.getByText("Maria Lind")).toBeInTheDocument();
    expect(await screen.findByRole("heading", { name: "Your invoices" })).toBeInTheDocument();
    expect(read).toHaveBeenCalledWith(expect.objectContaining({ ref: conflictPlace }));
    expect(screen.getByText("Edited in acme/billing")).toBeInTheDocument();
  });

  it("names the variable and the page of a link that changed", () => {
    open(conflictWithCodes);
    const details = (el: HTMLElement | null) =>
      [...el!.querySelectorAll('[data-slot="review-detail"]')].map((d) => d.textContent);
    const [server, pushed] = texts();
    expect(details(server)).toEqual(["seats", "/billing/seats"]);
    expect(details(pushed)).toEqual(["plan", "/account/plan"]);
    // Coded text is never shown.
    expect(server).not.toHaveTextContent("<a");
  });

  it.each([
    ["keep-server", "b", "server", "Your file keeps its text."],
    ["take-pushed", "f", "pushed", "Drafts its translations again in 3 languages."],
  ] as const)("%s is one answer, and says what it does", async (id, key, answer, effect) => {
    const { answers, onAnswered } = open();
    expect(act(id)).toHaveAccessibleDescription(effect);
    press(key, true);
    expect(answers).toEqual([]);
    press(key);
    press(key, true);
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
    expect(answers).toEqual([{ answer, shown: conflictTexts.revision }]);
  });

  it("takes a text of the reader's own, which starts from Bowrain's", async () => {
    const { answers, onAnswered } = open(conflictWithCodes);
    press("e");
    await write(" Ask us.");
    // The keys of the bar are off while somebody writes.
    press("b");
    expect(act("keep-server")).toBeNull();
    // A code of the file's text is offered beside those of Bowrain's.
    expect(screen.getAllByTestId(/^tag-palette-/)).toHaveLength(3);
    await save();
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
    const last = conflictWithCodes.server_runs.length - 1;
    expect(answers).toEqual([
      {
        answer: "text",
        shown: conflictWithCodes.revision,
        runs: [
          ...conflictWithCodes.server_runs.slice(0, last),
          { text: " when your team grows. Ask us." },
        ],
      },
    ]);
  });

  it("says under the editor which hidden characters the new text has", async () => {
    open();
    press("e");
    await write(" Ask\u200b us.");
    expect(within(cell("review-editor")!.parentElement!).getByText(/\\u200b/)).toBeInTheDocument();
  });

  it("goes back to the answers with Cancel", async () => {
    const { answers } = open();
    press("e");
    await write(" Ask us.");
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(cell("review-editor")).toBeNull();
    expect(act("keep-server")).toBeEnabled();
    expect(answers).toEqual([]);
  });

  it("can wait", () => {
    const { onAnswered } = open();
    press("l");
    expect(onAnswered).toHaveBeenCalledWith({ outcome: "later" });
  });
});

describe("a text that changed again while somebody read it", () => {
  const moved: QueueConflict = {
    ...conflictTexts,
    pushed_runs: [{ text: "An invoice names every seat." }],
    revision: "r:01+r:03",
  };

  it("shows the texts as they are now, and the next answer holds for them", async () => {
    const { answers, onAnswered } = open(conflictTexts, stale(moved));
    await userEvent.click(act("take-pushed"));
    expect(await screen.findByText(/A block changed after you opened this/)).toBeInTheDocument();
    expect(cell("review-pushed-text")).toHaveTextContent("An invoice names every seat.");
    expect(onAnswered).not.toHaveBeenCalled();
    await userEvent.click(act("take-pushed"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
    expect(answers.map((a) => a.shown)).toEqual([conflictTexts.revision, moved.revision]);
  });

  it("keeps the text the reader wrote", async () => {
    const { answers, onAnswered } = open(conflictTexts, stale(moved));
    press("e");
    await write(" Ask us.");
    await save();
    expect(await screen.findByText(/A block changed after you opened this/)).toBeInTheDocument();
    expect(cell("review-pushed-text")).toHaveTextContent("An invoice names every seat.");
    expect(field()).toHaveTextContent("Each invoice lists every seat on your plan. Ask us.");
    await save();
    await waitFor(() => expect(onAnswered).toHaveBeenCalledTimes(1));
    const runs = [{ text: "Each invoice lists every seat on your plan. Ask us." }];
    expect(answers).toEqual([
      { answer: "text", runs, shown: conflictTexts.revision },
      { answer: "text", runs, shown: moved.revision },
    ]);
  });

  it("leaves what the reader wrote on the page when the file loses the text", async () => {
    open(conflictTexts, stale(conflictRemoved));
    press("e");
    await write(" Ask us.");
    await save();
    expect(await screen.findByText("The file no longer has this block")).toBeInTheDocument();
    expect(cell("review-typed")).toHaveTextContent(
      "Each invoice lists every seat on your plan. Ask us.",
    );
    expect(act("remove")).toBeEnabled();
  });

  it("says that it was settled, and moves on", async () => {
    const { onAnswered } = open(conflictTexts, ended());
    await userEvent.click(act("keep-server"));
    await waitFor(() =>
      expect(onAnswered).toHaveBeenCalledWith({
        outcome: "decided",
        message: "This was settled already.",
      }),
    );
  });

  it("stays open with an unsaved text when it was settled", async () => {
    const { onAnswered } = open(conflictTexts, ended());
    press("e");
    await write(" Ask us.");
    await save();
    expect(await screen.findByText(/Your text is not saved/)).toBeInTheDocument();
    expect(field()).toHaveTextContent("Ask us.");
    expect(onAnswered).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" });
  });

  it("keeps the text through what the queue reads meanwhile", async () => {
    const adapter = createMockAdapter([]);
    const props = { ...paneProps(conflictEntry()), read: vi.fn(readConflict()) };
    let becomes = (_: QueueConflict | undefined) => {};
    function Live() {
      const [conflict, setConflict] = useState<QueueConflict | undefined>(conflictTexts);
      becomes = setConflict;
      const entry = { ...conflictEntry(), conflict };
      return <ConflictDetail {...props} entry={entry} project={sampleProject} />;
    }
    renderPane(adapter, <Live />);
    press("e");
    await write(" Ask us.");
    reactAct(() => becomes(moved));
    expect(screen.getByText(/A block changed after you opened this/)).toBeInTheDocument();
    expect(cell("review-pushed-text")).toHaveTextContent("An invoice names every seat.");
    expect(field()).toHaveTextContent("Ask us.");
    reactAct(() => becomes(undefined));
    expect(screen.getByText(/Your text is not saved/)).toBeInTheDocument();
    expect(field()).toHaveTextContent("Ask us.");
  });

  it("keeps every other refusal with the item, and its text", async () => {
    const { onAnswered } = open(conflictTexts, refuse(422, { error: "a code is missing" }));
    press("e");
    await write(" Ask us.");
    await save();
    expect(await screen.findByText("The decision was not recorded")).toBeInTheDocument();
    expect(field()).toHaveTextContent("Ask us.");
    expect(onAnswered).not.toHaveBeenCalled();
  });
});

describe("a text the file no longer has", () => {
  it("is removed by its button alone, which says that the translations go too", async () => {
    const { answers, onAnswered } = open(conflictRemoved);
    expect(act("remove")).toHaveAccessibleDescription("Removes the block and its translations.");
    expect(act("remove")).not.toHaveAttribute("aria-keyshortcuts");
    expect(act("edit")).toBeNull();
    for (const key of "abcdefghijkmnopqrstuvwxyz") if (key !== "b") press(key);
    expect(answers).toEqual([]);
    await userEvent.click(act("remove"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
    expect(answers).toEqual([{ answer: "pushed", shown: conflictRemoved.revision }]);
  });

  it("is kept with its translations", async () => {
    const { answers } = open(conflictRemoved);
    expect(act("keep-server")).toHaveAccessibleDescription("Its translations stay too.");
    press("b");
    await waitFor(() =>
      expect(answers).toEqual([{ answer: "server", shown: conflictRemoved.revision }]),
    );
  });

  it("is written out where its document cannot be read", async () => {
    const adapter = createMockAdapter([]);
    const props = {
      ...paneProps(conflictEntry(conflictRemoved)),
      read: vi.fn(async () => {
        throw new Error("gone");
      }),
    };
    renderPane(adapter, <ConflictDetail {...props} project={sampleProject} />);
    await waitFor(() => expect(cell("review-server-text")).toBeInTheDocument());
    expect(marked(cell("review-server-text"))).toEqual([]);
  });
});

describe("a conflict the queue does not hold", () => {
  it("is said to be gone", () => {
    const props = paneProps({ ...conflictEntry(), conflict: undefined });
    renderPane(createMockAdapter([]), <ConflictDetail {...props} project={sampleProject} />);
    expect(screen.getByText("It no longer waits.")).toBeInTheDocument();
  });
});
