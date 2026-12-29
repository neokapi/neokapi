import { describe, expect, it, vi } from "vite-plus/test";
import { cleanup, screen, within, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Run } from "@neokapi/kapi-format";
import type { PlaceText } from "@neokapi/ui-primitives/passage";
import { TextContext, type TextContextProps } from "../components/document/TextContext";
import { createMockAdapter } from "../stories/mock-adapter";
import { emptyReviewContext } from "../stories/fixtures";
import type { ApiAdapter } from "../api/adapter";
import type { BlockHistoryEntry, ReviewContext } from "../types/api";
import { renderPane } from "./reviewPane";

const ref = { doc: "messages.json", block: "u-1" };
const french: PlaceText = {
  document: { doc: ref.doc, title: "Messages", language: "en" },
  unit: { ref, id: "b1", role: "paragraph", source: { rev: "r:1", runs: [{ text: "Open" }] } },
  ref: { ...ref, edition: "fr" },
  text: { rev: "r:2", runs: [{ text: "Ouvert" }] },
  locale: "fr",
  marks: [],
};
const original: PlaceText = { ...french, ref, text: french.unit.source, locale: "en" };

function show(
  at: PlaceText,
  props: Partial<TextContextProps> = {},
  read?: Promise<ReviewContext>,
  over: Partial<ApiAdapter> = {},
) {
  const adapter = { ...createMockAdapter(), getBlockHistory: async () => [], ...over };
  const ask = vi.spyOn(adapter, "getReviewContext").mockReturnValue(
    read ??
      Promise.resolve({
        ...emptyReviewContext("b1", ref.doc, "fr"),
        history: { match: { score: 100, source: "Open", target: "Ouvrir", kind: "exact" } },
      }),
  );
  renderPane(
    adapter,
    <TextContext projectId="p1" stream="main" at={at} onOpen={vi.fn()} {...props} />,
  );
  return ask;
}

const use = () => screen.queryByRole("button", { name: "Use this wording" });

describe("what is known about a text", () => {
  it("reads a translation by the block the server names it with, and offers its match", async () => {
    const onUse = vi.fn();
    const ask = show(french, { onUse });
    expect(await screen.findByText("Ouvrir")).toBeTruthy();
    expect(ask).toHaveBeenCalledWith("demo", "p1", ref.doc, "b1", "fr", "main");
    await userEvent.click(use()!);
    expect(onUse).toHaveBeenCalledWith([{ text: "Ouvrir" }]);
  });

  it("writes the translation of a term into the words the reader is typing", async () => {
    const context: ReviewContext = {
      ...emptyReviewContext("b1", ref.doc, "fr"),
      point: { default: true, terms_total: 0 },
      terms: [
        {
          source_term: "Open",
          target_terms: ["Ouvrir", "Ouverture"],
          domain: "",
          status: "approved",
          start: 0,
          end: 4,
        },
      ],
    };
    show(french, {}, Promise.resolve(context));
    expect(await screen.findByText("Ouvrir, Ouverture")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Insert/ })).toBeNull();
    cleanup();
    const onInsert = vi.fn();
    show(french, { onInsert }, Promise.resolve(context));
    await userEvent.click(await screen.findByRole("button", { name: "Insert “Ouverture”" }));
    expect(onInsert).toHaveBeenCalledExactlyOnceWith("Ouverture");
  });

  it("says of a formal translation nothing that is about the plain one", async () => {
    const about: ReviewContext = {
      ...emptyReviewContext("b1", ref.doc, "fr"),
      neighbourhood: { key: "b1", window: 2, note: "Adjective: not closed" },
      history: {
        match: { score: 100, source: "Open", target: "Ouvrir", kind: "exact" },
        prior: { source: "Open", target: "Ouvert !", governed: true },
      },
      provenance: { origin: { kind: "ai" } },
    };
    show(french, {}, Promise.resolve(about));
    expect(await screen.findByText("Ouvert !")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Where this translation came from" })).toBeTruthy();
    cleanup();
    const formal = { ...french, ref: { ...ref, edition: "fr;tone=formal" } };
    const getBlockHistory = vi.fn(async () => []);
    const ask = show(formal, {}, Promise.resolve(about), { getBlockHistory });
    expect(await screen.findByText("Ouvrir")).toBeTruthy();
    expect(screen.getByText("Adjective: not closed")).toBeTruthy();
    expect(screen.queryByText("Ouvert !")).toBeNull();
    expect(screen.queryByRole("button", { name: "Where this translation came from" })).toBeNull();
    expect(ask).toHaveBeenCalledWith("demo", "p1", ref.doc, "b1", "fr", "main");
    expect(getBlockHistory).toHaveBeenCalledWith("demo", "p1", "b1", "fr;tone=formal", 100, "main");
  });

  it("offers no match that the text says already", async () => {
    show({ ...french, text: { rev: "r:3", runs: [{ text: "Ouvrir" }] } }, { onUse: vi.fn() });
    expect(await screen.findByText("Ouvrir")).toBeTruthy();
    expect(use()).toBeNull();
  });

  it("asks for an original neither the rules nor a history", () => {
    const getBlockHistory = vi.fn();
    expect(show(original, {}, undefined, { getBlockHistory })).not.toHaveBeenCalled();
    expect(getBlockHistory).not.toHaveBeenCalled();
    expect(document.querySelector("[data-slot='text-context']")?.textContent).toBe("Translations");
  });

  it("keeps the notes when the rest cannot be read", async () => {
    const note = { kind: "note" as const, id: "n1", ref, title: "This is a button.", by: "Maria" };
    show({ ...french, marks: [note] }, {}, Promise.reject(new Error("no answer")));
    expect(await screen.findByText("The rules and the history could not be read")).toBeTruthy();
    expect(screen.getByText("This is a button.")).toBeTruthy();
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("keeps a note that was not saved in its field", async () => {
    const onNote = vi
      .fn()
      .mockRejectedValueOnce(new Error("no answer"))
      .mockResolvedValue(undefined);
    show(original, { onNote });
    const field = screen.getByRole<HTMLInputElement>("textbox", { name: "New note" });
    await userEvent.type(field, " Is this so? {Enter}");
    expect(await screen.findByText("The note was not saved")).toBeTruthy();
    expect(field.value).toBe(" Is this so? ");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(onNote).toHaveBeenLastCalledWith("Is this so?");
    expect(field.value).toBe("");
  });
});

const card = (name: string) => screen.findByRole("button", { name });

describe("the earlier versions of a translation", () => {
  const bold = (text: string): Run[] => [
    { pcOpen: { id: "1", type: "fmt:bold", data: "<b>", equiv: "" } },
    { text },
    { pcClose: { id: "1", type: "fmt:bold", data: "</b>", equiv: "" } },
  ];
  const entry = (seq: number, over: Partial<BlockHistoryEntry> & { runs?: Run[] }) => {
    const { runs, ...rest } = over;
    return {
      seq,
      changeType: runs ? "target_modified" : "decision",
      text: "",
      codedText: runs ? JSON.stringify(runs) : "",
      origin: "human",
      author: "",
      timestamp: "2026-12-20T09:00:00Z",
      ...rest,
    } satisfies BlockHistoryEntry;
  };
  // Most recent first, as the server lists them.
  const history = [
    entry(11, { runs: [{ text: "Ouvert" }], author: "u1", authorName: "Alex Rivera" }),
    entry(10, { changeType: "decision_stale", author: "system", editReason: "The source moved" }),
    entry(9, { origin: "rejected", authorName: "Maria Schmidt", editReason: "Use the verb." }),
    entry(8, { origin: "approved", authorName: "Alex Rivera" }),
    entry(7, { runs: bold("Ouvre"), author: "u2" }),
    entry(6, { runs: [{ text: "Ouvert" }], origin: "ai" }),
    entry(5, { runs: bold("Ouvre"), origin: "ai" }),
    entry(4, { changeType: "target_removed", codedText: "" }),
    entry(3, { origin: "", authorName: "Alex Rivera" }),
    entry(2, { origin: "approved", authorName: "Alex Rivera" }),
    entry(1, { runs: [{ text: "Ouvrez" }], origin: "ai", changeType: "target_added" }),
  ];

  it("shows each other wording once, with who wrote it and the last decision on it", async () => {
    const getBlockHistory = vi.fn(async () => history);
    show(french, { onUse: vi.fn() }, undefined, { getBlockHistory });
    const head = await card("Earlier versions");
    expect(head.textContent).toBe("Earlier versions2");
    expect(getBlockHistory).toHaveBeenCalledWith("demo", "p1", "b1", "fr", 100, "main");
    await userEvent.click(head);
    const [first, second, ...more] = document.querySelectorAll<HTMLElement>(
      "[data-slot='text-versions'] li",
    );
    expect(more).toEqual([]);
    expect(first.textContent).toContain("Ouvre");
    // A person whose name the server does not give.
    expect(first.textContent).toMatch(/Someone · .*Rejected · Maria Schmidt.*Use the verb\./);
    expect(first.textContent).not.toContain("Approved");
    expect(second.textContent).toMatch(/Ouvrez.*AI translation · /);
    // Its approval was taken back.
    expect(second.textContent).not.toContain("Approved");
  });

  it("writes a version back with its formatting", async () => {
    const onUse = vi.fn();
    show(french, { onUse }, undefined, { getBlockHistory: async () => history });
    await userEvent.click(await card("Earlier versions"));
    await userEvent.click(screen.getAllByRole("button", { name: "Restore" })[0]);
    expect(onUse).toHaveBeenCalledWith(bold("Ouvre"));
  });

  it("keeps the links the text has today when it writes a version back", async () => {
    const link = (href: string, words: string): Run[] => [
      { pcOpen: { id: "1", type: "link:hyperlink", data: "", equiv: "", attrs: { href } } },
      { text: words },
      { pcClose: { id: "1", type: "link:hyperlink", data: "", equiv: "" } },
    ];
    const onUse = vi.fn();
    const now = { ...french, text: { rev: "r:4", runs: link("/fr/new", "Ouvert") } };
    // The words it has now are no other version, whatever their link said.
    const getBlockHistory = async () => [
      entry(2, { runs: link("/fr/old", "Ouvert") }),
      entry(1, { runs: link("/fr/old", "Ouvrir") }),
    ];
    show(now, { onUse }, undefined, { getBlockHistory });
    expect((await card("Earlier versions")).textContent).toBe("Earlier versions1");
    await userEvent.click(await card("Earlier versions"));
    await userEvent.click(screen.getByRole("button", { name: "Restore" }));
    const [[runs]] = onUse.mock.calls as [[Run[]]];
    expect(runs[0]).toEqual({
      pcOpen: { id: "1", type: "link:hyperlink", data: "", equiv: "" },
    });
    expect(runs[1]).toEqual({ text: "Ouvrir" });
  });

  it("offers a reader no way back, and says nothing of a text with one version", async () => {
    show(french, {}, undefined, { getBlockHistory: async () => history });
    await userEvent.click(await card("Earlier versions"));
    expect(screen.queryByRole("button", { name: "Restore" })).toBeNull();
    cleanup();
    show(french, { onUse: vi.fn() }, undefined, { getBlockHistory: async () => [history[0]] });
    expect(await screen.findByText("Ouvrir")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Earlier versions" })).toBeNull();
  });

  it("keeps the rest when they cannot be read", async () => {
    show(french, {}, undefined, {
      getBlockHistory: async () => Promise.reject(new Error("no answer")),
    });
    expect(await screen.findByText("The earlier versions could not be read")).toBeTruthy();
    expect(screen.getByText("Ouvrir")).toBeTruthy();
  });
});

describe("the other languages of a text", () => {
  it("are read once, when the reader opens them, and open the text in one", async () => {
    const onOpen = vi.fn();
    const readTexts = vi.fn(createMockAdapter().readTexts);
    const at = { ...french, ref: { ...ref, edition: "fr-FR" } };
    show(at, { onOpen }, undefined, { readTexts });
    const head = await card("Other languages");
    expect(readTexts).not.toHaveBeenCalled();
    await userEvent.click(head);
    const rows = await screen.findAllByRole("button", { name: /Neokapi/ });
    expect(readTexts).toHaveBeenCalledExactlyOnceWith(
      "demo",
      "p1",
      { doc: ref.doc, blocks: ["u-1"] },
      "main",
    );
    expect(rows.map((r) => r.textContent)).toEqual([
      "German (Germany)Willkommen bei Neokapi",
      "German (Germany) (formal)Wir heißen Sie bei Neokapi willkommen",
      "Japanese (Japan)Needs an updateNeokapiへようこそ",
    ]);
    await userEvent.click(rows[1]);
    expect(onOpen).toHaveBeenCalledWith("de-DE;tone=formal");
    // The row leaves the list with the language it opens, and the keyboard stays.
    expect(document.activeElement).toBe(rows[1].closest("ul"));
  });

  it("are the translations of an original", async () => {
    show(original);
    await userEvent.click(await card("Translations"));
    expect(await screen.findByText("Bienvenue sur Neokapi")).toBeTruthy();
  });

  it("says when there are none, and when they cannot be read", async () => {
    const page = { doc: ref.doc, home: "", format: "", head: "", blocks: [] };
    show(original, {}, undefined, { readTexts: async () => page });
    await userEvent.click(await card("Translations"));
    expect(await screen.findByText("None yet")).toBeTruthy();
    cleanup();
    show(original, {}, undefined, { readTexts: async () => Promise.reject(new Error("no")) });
    await userEvent.click(await card("Translations"));
    expect(await screen.findByText("The languages could not be read")).toBeTruthy();
  });
});

describe("the notes on a text", () => {
  const mark = (id: string, title: string) => ({ kind: "note" as const, id, ref, title });
  const at = { ...original, marks: [mark("n1", "This is a button."), mark("n2", "Say frist.")] };
  const listBlockNotes = async () => [
    {
      id: "n1",
      blockId: "b1",
      author: "Maria",
      text: "This is a button.\nUse the verb.",
      createdAt: "",
    },
    { id: "n2", blockId: "b1", author: "Me", text: "Say frist.", createdAt: "", removable: true },
  ];

  it("shows the whole of each, and removes one the reader may remove", async () => {
    const onRemoveNote = vi
      .fn()
      .mockRejectedValueOnce(new Error("no answer"))
      .mockResolvedValue(undefined);
    show(at, { onRemoveNote, onNote: vi.fn() }, undefined, { listBlockNotes });
    expect(await screen.findByText(/Use the verb\./)).toBeTruthy();
    const remove = async () => {
      await userEvent.click(screen.getByRole("button", { name: "Delete note" }));
      const dialog = within(await screen.findByRole("dialog", { name: "Delete this note?" }));
      // A session recording masks the words of the note here too.
      expect(dialog.getByText("Say frist.").closest("[data-sensitive]")).not.toBeNull();
      return dialog;
    };
    await userEvent.click((await remove()).getByRole("button", { name: "Cancel" }));
    expect(onRemoveNote).not.toHaveBeenCalled();
    await userEvent.click((await remove()).getByRole("button", { name: "Delete" }));
    expect(onRemoveNote).toHaveBeenCalledWith("n2");
    expect(await screen.findByText("The note was not deleted")).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    await userEvent.click((await remove()).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText("New note")));
    expect(screen.queryByText("The note was not deleted")).toBeNull();
  });

  it("asks for none where the page marks none", () => {
    const read = vi.fn(listBlockNotes);
    show(original, {}, undefined, { listBlockNotes: read });
    expect(read).not.toHaveBeenCalled();
  });
});
