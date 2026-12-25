// @vitest-environment jsdom
//
// The text at the place of a document, as somebody edits it, suggests another
// wording and decides a translation. The host is a port of its own.
import type {
  ChangeResult,
  ChangeSet,
  Passage,
  PassageAccess,
  PassageRequest,
  PassageText,
  PassageUnit,
} from "@neokapi/contract-types";
import { PassageAt, PassageView, type PlaceText } from "@neokapi/ui-primitives/passage";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useCallback, useState } from "react";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import {
  canSuggest,
  useDocumentText,
  type DocumentText,
  type DocumentTextPort,
  type TextRights,
} from "../DocumentText";

const DOC = "docs/billing.md";
const at = { doc: DOC, block: "p1" };

const paragraph: PassageUnit = {
  ref: at,
  role: "paragraph",
  source: {
    rev: "r:1",
    runs: [
      { text: "Pay " },
      { pcOpen: { id: "1", type: "fmt:bold", data: "**", equiv: "" } },
      { text: "today" },
      { pcClose: { id: "1", type: "fmt:bold", data: "**", equiv: "" } },
      { text: "." },
    ],
  },
  edition: { rev: "r:2", runs: [{ text: "Betal i dag." }], status: "translated", waiting: true },
};

function passageOf(over: Partial<PassageUnit> = {}, document: object = {}, edition?: string) {
  return {
    schema: "kapi.passage/v1",
    ref: { ...at, ...(edition && { edition }) },
    document: { doc: DOC, title: "Billing", language: "en", ...document },
    container: { kind: "document", title: "Billing", more_before: false, more_after: false },
    units: [{ ...paragraph, ...over }],
    rung: "laid_out",
    ladder: [{ rung: "laid_out", reached: true }],
    marks: [],
  } as Passage;
}
const original = passageOf({ edition: undefined });
const norwegian = passageOf({}, {}, "nb");

const answer = (op: Partial<ChangeResult["ops"][number]>): ChangeResult => ({
  schema: "kapi.change-result/v1",
  status: op.status === "refused" ? "refused" : "applied",
  record: "e-1",
  docs: [],
  ops: [{ i: 0, op: "set_content", status: "applied", at, ...op }],
});

function open(passage: Passage, rights: TextRights, over: Partial<DocumentTextPort> = {}) {
  const apply = vi.fn(over.apply ?? (async () => answer({ after: "r:9" })));
  const port: DocumentTextPort = { rights: () => rights, ...over, apply };
  let text!: DocumentText;
  function Page({ shown }: { shown: Passage }) {
    text = useDocumentText(port, `${shown.ref.block}@${shown.ref.edition ?? ""}`);
    return <PassageView passage={shown} onPlace={vi.fn()} renderPlace={text.renderPlace} />;
  }
  const { rerender } = render(<Page shown={passage} />);
  return { apply, text: () => text, show: (p: Passage) => rerender(<Page shown={p} />) };
}

const button = (name: string | RegExp) => screen.queryByRole("button", { name });
const press = async (name: string | RegExp) => {
  await userEvent.click(await screen.findByRole("button", { name }));
};
const why = async () => within(await screen.findByRole("dialog", { name: "What is wrong?" }));
const reject = async () => {
  await userEvent.click((await why()).getByRole("button", { name: "Reject" }));
};
const field = () =>
  document.querySelector<HTMLElement>("[data-slot='text-editor'] [contenteditable]");
const place = () => document.querySelector("[data-passage-place]")!;

/** Rewrites the words in the editor. jsdom sends it no typing. */
function rewrite(from: string, to: string) {
  const { __lexicalEditor: editor } = field() as unknown as {
    __lexicalEditor: {
      getEditorState(): { toJSON(): unknown };
      parseEditorState(json: string): unknown;
      setEditorState(state: unknown): void;
    };
  };
  const state = JSON.stringify(editor.getEditorState().toJSON());
  expect(state).toContain(from);
  act(() => editor.setEditorState(editor.parseEditorState(state.replace(from, to))));
}

describe("the text at the place of a document", () => {
  it("offers a reader who only reads nothing", () => {
    open(norwegian, {});
    expect(document.querySelector("[data-slot='text-acts']")).toBeNull();
    expect(screen.queryAllByRole("button", { name: /Edit|Approve|Reject|Suggest/ })).toEqual([]);
  });

  it("says who owns an original that is edited elsewhere", () => {
    const { show } = open(
      passageOf({ edition: undefined }, { owner: { kind: "repository", name: "acme/site" } }),
      {},
    );
    expect(screen.getByText("Edited in acme/site")).toBeTruthy();
    show(passageOf({ edition: undefined }, { owner: { kind: "connector" } }));
    expect(screen.getByText("Edited where a connector reads it")).toBeTruthy();
    show(passageOf({ edition: undefined }, { owner: { kind: "unread" } }));
    expect(screen.getByText(/^Can't tell right now where this text is edited/)).toBeTruthy();
    // Its translations are written here.
    show(passageOf({}, { owner: { kind: "repository", name: "acme/site" } }, "nb"));
    expect(screen.queryByText(/^Edited/)).toBeNull();
  });

  it("says who may change a text that is held back, also to one who may", () => {
    const held = (access: PassageAccess) =>
      passageOf({ edition: { ...paragraph.edition!, access } }, {}, "nb");
    const { show } = open(held({ state: "restricted" }), {});
    expect(screen.getByText("Restricted: a reviewer can change it")).toBeTruthy();
    show(held({ state: "published" }));
    expect(screen.getByText("Published: a project manager can change it")).toBeTruthy();
    show(held({ state: "restricted", yours: true }));
    expect(screen.getByText("Restricted")).toBeTruthy();
    show(held({ state: "published", yours: true }));
    expect(screen.getByText("Published")).toBeTruthy();
    show(norwegian);
    expect(document.querySelector("[data-slot='text-kept']")).toBeNull();
  });

  it("saves the original with its formatting, and says what it outdates", async () => {
    const invalidates = ["nb", "de"].map((edition) => ({
      edition,
      reason: "basis_moved" as const,
    }));
    const { apply, show } = open(
      original,
      { edit: "write" },
      {
        languages: 3,
        apply: vi.fn(async () => answer({ after: "r:9", invalidates })),
      },
    );
    await press("Edit");
    expect(button("Save")).toBeDisabled();
    rewrite("Pay ", "Settle ");
    expect(await screen.findByText("3 languages are translated from this text")).toBeTruthy();
    await press("Save");
    expect(apply).toHaveBeenCalledWith(
      expect.objectContaining({
        ops: [
          expect.objectContaining({
            op: "set_content",
            at,
            if_match: "r:1",
            text: 'Settle <x id="1"/>today<x id="/1"/>.',
          }),
        ],
      }),
    );
    // The new words stand there until the page has read them.
    await waitFor(() => expect(field()).toBeNull());
    expect(place().textContent).toContain("Settle");
    show(
      passageOf({ edition: undefined, source: { rev: "r:9", runs: [{ text: "Settle today." }] } }),
    );
    expect(await screen.findByText("2 translations need an update")).toBeTruthy();
    expect(button("Edit")).toBeTruthy();
  });

  it("opens with Enter and closes with Escape, and gives the place its focus back", async () => {
    open(norwegian, { edit: "write" });
    (place() as HTMLElement).focus();
    await userEvent.keyboard("{Enter}");
    await waitFor(() => expect(field()).toBeTruthy());
    field()!.focus();
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(field()).toBeNull());
    expect(document.activeElement).toBe(place());
  });

  it("keeps what is written on the page until it is saved", async () => {
    const { text } = open(norwegian, { edit: "write" });
    await press("Edit");
    expect(text().unsaved).toBe(false);
    rewrite("i dag", "i morgen");
    await waitFor(() => expect(text().unsaved).toBe(true));
    const scrolled = vi.fn();
    Element.prototype.scrollIntoView = scrolled;
    onTestFinished(() => void Reflect.deleteProperty(Element.prototype, "scrollIntoView"));
    act(() => text().hold());
    act(() => text().hold());
    // The reader can be far from the editor, each time.
    const says = await screen.findByText("Save or cancel first");
    expect(scrolled.mock.contexts).toEqual([says, says]);
    await press("Cancel");
    expect(text().unsaved).toBe(false);
    expect(place().textContent).toContain("Betal i dag.");
  });

  it("does not replace what is written with a wording from elsewhere", async () => {
    const { apply, text } = open(norwegian, { edit: "write" });
    const recycled = [{ text: "Betal straks." }];
    const here = { ref: { ...at, edition: "nb" }, unit: paragraph, text: paragraph.edition! };
    const use = () => act(() => text().save({ ...here } as PlaceText, recycled));
    await press("Edit");
    rewrite("i dag", "i morgen");
    await waitFor(() => expect(text().unsaved).toBe(true));
    await use();
    expect(await screen.findByText("Save or cancel first")).toBeTruthy();
    expect(field()?.textContent).toContain("Betal i morgen.");
    expect(apply).not.toHaveBeenCalled();
    await press("Cancel");
    await use();
    expect(apply).toHaveBeenCalledOnce();
  });

  it("writes a term where the reader is typing, and nothing while they are not", async () => {
    const { apply, text } = open(norwegian, { edit: "write" });
    expect(text().insert).toBeUndefined();
    await press("Edit");
    await waitFor(() => expect(text().insert).toBeDefined());
    act(() => text().insert!(" Forfall"));
    await waitFor(() => expect(field()?.textContent).toBe("Betal i dag. Forfall"));
    expect(text().unsaved).toBe(true);
    expect(apply).not.toHaveBeenCalled();
    await press("Save");
    await waitFor(() => expect(text().insert).toBeUndefined());
  });

  it("closes the editor when the page goes to another text", async () => {
    const { show, text } = open(norwegian, { edit: "write" });
    await press("Edit");
    rewrite("i dag", "i morgen");
    show(original);
    await waitFor(() => expect(field()).toBeNull());
    expect(text().unsaved).toBe(false);
  });

  it("asks to translate a text that has no translation", () => {
    open(passageOf({ edition: { rev: "absent", runs: [] } }, {}, "nb"), {
      edit: "write",
      decide: true,
    });
    expect(button("Translate")).toBeTruthy();
    expect(button("Approve")).toBeNull();
    expect(button("Reject")).toBeNull();
  });

  it("suggests the wording for a member who may not write it", async () => {
    const suggest = vi.fn(async () => ({ status: "proposed" as const }));
    const { apply } = open(original, { edit: "suggest" }, { suggest });
    await press("Suggest a change");
    rewrite("Pay ", "Settle ");
    await press("Send suggestion");
    expect(await screen.findByText("Suggested. It waits for approval.")).toBeTruthy();
    expect(suggest).toHaveBeenCalledOnce();
    expect(apply).not.toHaveBeenCalled();
    expect(field()).toBeNull();
  });

  it("keeps a suggestion that was turned down in the editor, with the reason", async () => {
    const suggest = vi.fn(async () => ({
      status: "refused" as const,
      reason: "Formatting would be lost.",
    }));
    open(original, { edit: "suggest" }, { suggest });
    await press("Suggest a change");
    rewrite("Pay ", "Settle ");
    await press("Send suggestion");
    expect(await screen.findByText("The suggestion was not sent")).toBeTruthy();
    expect(screen.getByText("Formatting would be lost.")).toBeTruthy();
    expect(field()).toBeTruthy();
  });
});

describe("writing one text after the other", () => {
  const line = (block: string, text: string, over: Partial<PassageUnit> = {}): PassageUnit => ({
    ...paragraph,
    ref: { doc: DOC, block },
    edition: { rev: `r:${block}`, runs: [{ text }], status: "draft" },
    ...over,
  });
  const units = [
    line("p1", "Betal i dag."),
    line("p2", "BETAL", { fixed: "a name" }),
    line("p3", "Skrevet av andre."),
    line("p4", "Vi svarer i morgen."),
  ];

  /** The page of a document that goes where it is told, as the web app's does. */
  function walk(over: Partial<DocumentTextPort> = {}, edition = "nb") {
    const apply = vi.fn(over.apply ?? (async () => answer({ after: "r:9" })));
    const port: DocumentTextPort = {
      rights: ({ ref }) => (ref.block === "p3" ? {} : { edit: "write" }),
      ...over,
      apply,
    };
    const kept = vi.fn();
    function Page() {
      const [block, setBlock] = useState("p1");
      const text = useDocumentText(port, block);
      return (
        <PassageView
          passage={{ ...norwegian, ref: { doc: DOC, block, ...(edition && { edition }) }, units }}
          onPlace={(to) => (text.unsaved ? kept() : setBlock(to.block!))}
          renderPlace={text.renderPlace}
        />
      );
    }
    render(<Page />);
    return { apply, kept };
  }
  const here = () => place().getAttribute("data-passage-unit");

  it("saves, and opens the next text the reader may write", async () => {
    const { apply, kept } = walk();
    await press("Edit");
    rewrite("i dag", "i morgen");
    await press("Save and next");
    await waitFor(() => expect(here()).toBe("p4"));
    expect(field()?.textContent).toBe("Vi svarer i morgen.");
    expect(kept).not.toHaveBeenCalled();
    expect(apply).toHaveBeenCalledOnce();
    expect(apply.mock.calls[0][0].ops).toEqual([
      expect.objectContaining({ at: { ...at, edition: "nb" }, text: "Betal i morgen." }),
    ]);
    // It is the last one.
    expect(button("Save and next")).toBeNull();
    expect(button("Save")).toBeDisabled();
  });

  it.each(["{Meta>}{Enter}{/Meta}", "{Control>}{Enter}{/Control}"])(
    "goes on with %s, and saves nothing where nothing was written",
    async (keys) => {
      const { apply } = walk();
      await press("Edit");
      field()!.focus();
      await userEvent.keyboard(keys);
      await waitFor(() => expect(here()).toBe("p4"));
      expect(field()?.textContent).toBe("Vi svarer i morgen.");
      expect(apply).not.toHaveBeenCalled();
      // With no text after it, the keys save.
      rewrite("i morgen", "i dag");
      field()!.focus();
      await userEvent.keyboard(keys);
      await waitFor(() => expect(apply).toHaveBeenCalledOnce());
      expect(here()).toBe("p4");
    },
  );

  it("stays with a text that was not saved, and goes on once it is", async () => {
    const apply = vi
      .fn()
      .mockResolvedValueOnce({
        ...answer({ status: "refused", error: { code: "gate_failed", message: "no" } }),
        docs: [
          { doc: DOC, findings: [{ rule: "terms.vocabulary", message: "Say frist", fails: true }] },
        ],
      })
      .mockResolvedValue(answer({ after: "r:9" }));
    walk({ apply });
    await press("Edit");
    rewrite("i dag", "i morgen");
    await press("Save and next");
    expect(await screen.findByText("Say frist")).toBeTruthy();
    expect(here()).toBe("p1");
    expect(field()?.textContent).toBe("Betal i morgen.");
    await press("Save anyway");
    await waitFor(() => expect(here()).toBe("p4"));
    expect(field()?.textContent).toBe("Vi svarer i morgen.");
  });

  it("stays where it is after an ordinary save", async () => {
    walk();
    await press("Edit");
    rewrite("i dag", "i morgen");
    await press("Save");
    await waitFor(() => expect(field()).toBeNull());
    expect(here()).toBe("p1");
    expect(place().textContent).toContain("Betal i morgen.");
  });

  describe("in a document that goes on past what the page holds", () => {
    const fixed = (block: string) => line(block, "NAVN", { fixed: true });
    const pages: Record<string, PassageUnit[]> = {
      "": [line("p1", "Betal i dag."), fixed("p2")],
      c1: [fixed("p3"), fixed("p4")],
      c2: [fixed("p5"), line("p6", "Vi svarer i morgen.")],
    };

    /** A page that reads the document again after each change, a part at a time. */
    function readOn(
      parts: Record<string, PassageUnit[] | undefined>,
      next: Record<string, string>,
      savedText: Promise<void> = Promise.resolve(),
    ) {
      const asked: string[] = [];
      const apply = vi.fn(async () => answer({ after: "r:9" }));
      function Page() {
        const [block, setBlock] = useState("p1");
        const [version, setVersion] = useState(0);
        const read = useCallback(
          async ({ cursor = "" }: PassageRequest) => {
            asked.push(cursor);
            if (version > 0 && !cursor) await savedText;
            const units = parts[cursor];
            if (!units) throw new Error("the server is out of reach");
            const { [cursor]: after } = next;
            return {
              ...norwegian,
              container: { ...norwegian.container, more_after: !!after },
              units: units.map((u) => ({
                ...u,
                edition: { ...u.edition!, rev: `${u.edition!.rev}-${version}` },
              })),
              ...(after && { after }),
            } as Passage;
          },
          [version],
        );
        const text = useDocumentText(
          {
            rights: () => ({ edit: "write" }),
            apply: async () => {
              setVersion((v) => v + 1);
              return apply();
            },
          },
          block,
        );
        return (
          <PassageAt
            at={{ doc: DOC, block, edition: "nb" }}
            read={read}
            extent="document"
            onPlace={(to) => setBlock(to.block!)}
            renderPlace={text.renderPlace}
          />
        );
      }
      render(<Page />);
      return { apply, asked };
    }

    it("reads on until there is a text to write, and opens it", async () => {
      let arrive = () => {};
      const savedText = new Promise<void>((resolve) => (arrive = resolve));
      const { apply, asked } = readOn(pages, { "": "c1", c1: "c2" }, savedText);
      await press("Edit");
      rewrite("i dag", "i morgen");
      await press("Save and next");
      // The next part is added to the text as it was saved, so it waits for that.
      await waitFor(() => expect(asked).toEqual(["", ""]));
      expect(await screen.findByRole("button", { name: /Show more after/ })).toBeDisabled();
      expect(asked).toEqual(["", ""]);
      arrive();
      await waitFor(() => expect(here()).toBe("p6"));
      expect(field()?.textContent).toBe("Vi svarer i morgen.");
      expect(apply).toHaveBeenCalledOnce();
      // The first part again for the text that was saved, and then each part once.
      expect(asked).toEqual(["", "", "c1", "c2"]);
      expect(document.querySelectorAll("[data-passage-unit]")).toHaveLength(6);
    });

    it("stays where it is when no text after it can be written", async () => {
      const { asked } = readOn({ ...pages, c2: [fixed("p5")] }, { "": "c1", c1: "c2" });
      await press("Edit");
      await press("Save and next");
      await waitFor(() => expect(button("Save and next")).toBeNull());
      expect(asked).toEqual(["", "c1", "c2"]);
      expect(here()).toBe("p1");
      expect(field()?.textContent).toBe("Betal i dag.");
    });

    it("asks once for a part that cannot be read, and again on the next press", async () => {
      const parts: typeof pages = { ...pages };
      delete parts.c1;
      const { asked } = readOn(parts, { "": "c1", c1: "c2" });
      await press("Edit");
      await press("Save and next");
      expect(await screen.findByText("More of the document could not be read")).toBeTruthy();
      expect(asked).toEqual(["", "c1"]);
      parts.c1 = pages.c1;
      await press("Save and next");
      await waitFor(() => expect(here()).toBe("p6"));
      expect(asked).toEqual(["", "c1", "c1", "c2"]);
    });
  });

  it("offers it to nobody who only suggests", async () => {
    walk(
      { rights: () => ({ edit: "suggest" }), suggest: async () => ({ status: "proposed" }) },
      "",
    );
    await press("Suggest a change");
    expect(button("Send suggestion")).toBeTruthy();
    expect(button("Save and next")).toBeNull();
  });
});

describe("deciding a translation in its document", () => {
  const all: TextRights = { edit: "write", decide: true };

  it("approves and rejects the wording on the page", async () => {
    const { apply } = open(norwegian, all);
    await press("Approve");
    await press("Reject");
    await reject();
    const decided = { op: "decide", at: { ...at, edition: "nb" }, if_match: "r:2", basis: "r:1" };
    expect(apply.mock.calls.map(([set]: [ChangeSet]) => set.ops)).toEqual([
      [{ ...decided, outcome: "establish" }],
      [{ ...decided, outcome: "reject" }],
    ]);
  });

  it("decides nothing beside an original that changed, and says so", async () => {
    const apply = vi.fn(async () =>
      answer({
        at: { ...at, edition: "nb" },
        status: "refused",
        error: { code: "stale", field: "basis", message: "it moved" },
        current: { rev: "r:4", text: "Pay tomorrow." },
      }),
    );
    open(norwegian, all, { apply });
    await press("Approve");
    expect(await screen.findByText(/^Nothing was decided/)).toBeTruthy();
    expect(button("Approve this version")).toBeNull();
    await press("Close");
    expect(screen.queryByText(/^Nothing was decided/)).toBeNull();
    expect(apply).toHaveBeenCalledOnce();
  });

  it("rejects with what is wrong, which the next draft is written with", async () => {
    const { apply } = open(norwegian, all);
    await press("Reject");
    const asks = await why();
    expect(asks.getByRole("button", { name: "Reject" })).toHaveFocus();
    await userEvent.click(asks.getByRole("button", { name: "Tone" }));
    await userEvent.click(asks.getByRole("button", { name: "Meaning" }));
    await userEvent.type(
      asks.getByRole("textbox", { name: "Note for the next draft" }),
      " Too formal {Enter}",
    );
    expect(apply.mock.calls[0][0]).toMatchObject({
      note: "Too formal",
      ops: [{ op: "decide", outcome: "reject", reasons: ["meaning", "tone"] }],
    });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("offers a new draft of a rejected translation, and to approve it after all", async () => {
    const rejected = { ...paragraph.edition!, status: "draft", waiting: false, rejected: true };
    const draft = vi.fn(async () => undefined);
    const { show } = open(
      passageOf({ edition: rejected }, {}, "nb"),
      { ...all, draft: true },
      { draft },
    );
    expect(button("Reject")).toBeNull();
    expect(button("Approve")).toBeTruthy();
    await press("Draft again");
    expect(draft).toHaveBeenCalledOnce();
    expect(await screen.findByText("Draft requested")).toBeTruthy();
    expect(button("Draft again")).toBeNull();

    // The draft that came back says the same, so it waits for a reviewer.
    show(passageOf({ edition: { ...rejected, waiting: true } }, {}, "nb"));
    expect(screen.queryByText("Draft requested")).toBeNull();
    expect(button("Reject")).toBeTruthy();
    expect(button("Draft again")).toBeTruthy();
  });

  it("offers a draft of a text that has no translation, and says why there is none", async () => {
    const draft = vi.fn(async () => {
      throw new Error("drafting is off for stream pr/1");
    });
    const none = passageOf({ edition: { rev: "absent", runs: [] } }, {}, "nb");
    open(none, { ...all, draft: true }, { draft });
    await press("Draft with AI");
    expect(await screen.findByText("No draft was written")).toBeTruthy();
    expect(screen.getByText("drafting is off for stream pr/1")).toBeTruthy();
    expect(button("Draft with AI")).toBeTruthy();
  });

  it("keeps what came of a draft with its text, wherever the reader is by then", async () => {
    let end: { resolve: (text: PassageText) => void; reject: (why: Error) => void };
    const draft = () =>
      new Promise<PassageText>((resolve, reject) => {
        end = { resolve, reject };
      });
    const rejected = { ...paragraph.edition!, waiting: false, rejected: true };
    const here = passageOf({ edition: rejected }, {}, "nb");
    const { show } = open(here, { ...all, draft: true }, { draft });
    await press("Draft again");
    show(passageOf({ edition: rejected }, {}, "de"));
    expect(screen.queryByText("Draft requested")).toBeNull();
    await act(async () => end.reject(new Error("The provider did not answer")));
    expect(screen.queryByText("No draft was written")).toBeNull();
    show(here);
    expect(screen.getByText("The provider did not answer")).toBeTruthy();

    await press("Draft again");
    expect(screen.queryByText("No draft was written")).toBeNull();
    await act(async () => end.resolve(rejected));
    expect(screen.getByText("The new draft says the same")).toBeTruthy();
    expect(button("Draft again")).toBeTruthy();
  });

  it("offers no draft of a translation that is up to date", () => {
    open(norwegian, { ...all, draft: true }, { draft: vi.fn(async () => undefined) });
    expect(button("Draft again")).toBeNull();
  });

  it("approves an outdated translation again, and leaves one that is up to date", () => {
    const approved = { ...paragraph.edition!, status: "established", waiting: false };
    const { show } = open(passageOf({ edition: approved }, {}, "nb"), all);
    expect(button("Approve")).toBeNull();
    show(passageOf({ edition: { ...approved, stale: true } }, {}, "nb"));
    expect(button("Approve")).toBeTruthy();
  });

  it("says when an approval of the member's own work waits for another member", async () => {
    const apply = vi.fn(async () =>
      answer({ status: "refused", error: { code: "self_reviewed", message: "recorded" } }),
    );
    open(norwegian, all, { apply });
    await press("Approve");
    expect(
      await screen.findByText("Recorded as your self-review. Another member approves it next."),
    ).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("gives the reason of a decision that was turned down", async () => {
    const apply = vi.fn(async () =>
      answer({ status: "refused", error: { code: "not_permitted", message: "Ask a reviewer." } }),
    );
    open(norwegian, all, { apply });
    await press("Approve");
    expect(await screen.findByText("The decision was not recorded")).toBeTruthy();
    expect(screen.getByText("Ask a reviewer.")).toBeTruthy();
  });

  it("shows the new wording when somebody was faster, and saves over it when asked", async () => {
    const apply = vi
      .fn()
      .mockResolvedValueOnce(
        answer({
          at: { ...at, edition: "nb" },
          status: "refused",
          error: { code: "stale", message: "it moved" },
          current: { rev: "r:3", text: "Betal straks." },
        }),
      )
      .mockResolvedValueOnce(answer({ after: "r:9" }));
    open(norwegian, all, { apply });
    await press("Edit");
    rewrite("i dag", "i morgen");
    await press("Save");
    expect(await screen.findByText("Betal straks.")).toBeTruthy();
    expect(field()?.textContent).toContain("Betal i morgen.");
    // The editor stays open under the question, and takes more words.
    rewrite("i morgen", "i overmorgen");
    await waitFor(() =>
      expect(screen.getByTestId("stale-mine").textContent).toContain("Betal i overmorgen."),
    );
    await press("Save my version");
    expect(apply.mock.calls[1][0].ops).toEqual([
      expect.objectContaining({ if_match: "r:3", text: "Betal i overmorgen." }),
    ]);
    await waitFor(() => expect(field()).toBeNull());
    expect(place().textContent).toContain("Betal i overmorgen.");
  });

  it("asks a rule again once the words it refused have changed", async () => {
    const refused = answer({ status: "refused", error: { code: "gate_failed", message: "no" } });
    const apply = vi
      .fn()
      .mockResolvedValueOnce({
        ...refused,
        docs: [
          { doc: DOC, findings: [{ rule: "terms.vocabulary", message: "Say frist", fails: true }] },
        ],
      })
      .mockResolvedValue(answer({ after: "r:9" }));
    open(norwegian, all, { apply });
    await press("Edit");
    rewrite("i dag", "i morgen");
    await press("Save");
    expect(await screen.findByText("Say frist")).toBeTruthy();
    rewrite("i morgen", "innen fristen");
    await waitFor(() => expect(button("Save anyway")).toBeNull());
    await press("Save");
    expect(apply.mock.calls[1][0]).toMatchObject({ ops: [{ text: "Betal innen fristen." }] });
    expect(apply.mock.calls[1][0].gate).toBeUndefined();
  });
});

it("a text with a plural takes no suggestion", () => {
  const unit = (source: PassageUnit["source"]) => ({ unit: { ...paragraph, source } }) as PlaceText;
  expect(canSuggest(unit(paragraph.source))).toBe(true);
  expect(
    canSuggest(
      unit({
        rev: "r:1",
        runs: [{ plural: { pivot: "n", forms: { other: [{ text: "files" }] } } }],
      }),
    ),
  ).toBe(false);
});
