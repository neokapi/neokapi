// The page of a document on the desktop: what it reads from the backend, what
// it sends back, and where its ways lead. The document's own drawing and the
// editor in it are the shared packages', with tests of their own.

import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { useState } from "react";
import { act, render, screen, waitFor, within } from "./testUtils";
import userEvent from "@testing-library/user-event";
import type {
  ChangeResult,
  ChangeSet,
  FormatDescription,
  PassageMark,
  PassageRequest,
} from "@neokapi/contract-types";
import {
  READER_CLEAN,
  READER_WITH_FIXES,
  READER_WITHOUT_FIXES,
} from "@neokapi/project-screens/fixtures";
import { DocumentPage } from "../components/DocumentPage";
import { ErrorProvider } from "../components/ErrorBanner";
import { TypedTextProvider, useTypedText } from "../context/TypedTextContext";
import { api } from "../hooks/useApi";
import { documentOf, documentView } from "../lib/screenTargets";
import {
  memoryPassages,
  memoryRev,
  memoryUnit,
  type MemoryDocument,
} from "../stories/memoryPassages";
import type { KapiProject, ReviewUnitDetail } from "../types/api";

const DOC = "docs/billing.md";
const project: KapiProject = {
  version: "v1",
  name: "Fernwell",
  defaults: { source_language: "en", target_languages: ["fr", "de"] },
};
const translated = (text: string) => ({
  rev: memoryRev([{ text }]),
  runs: [{ text }],
  status: "translated",
  waiting: true,
});
const billing: MemoryDocument = {
  doc: DOC,
  title: "Billing",
  format: "markdown",
  units: [
    memoryUnit(DOC, "p1", "heading", "Billing", { level: 1, edition: translated("Facturation") }),
    memoryUnit(DOC, "p2", "paragraph", "Login to see your invoices.", {
      edition: translated("Connectez-vous pour voir vos factures."),
    }),
    memoryUnit(DOC, "p3", "paragraph", "Your credits reset today.", {
      edition: translated("Vos crédits sont remis à zéro."),
    }),
  ],
};
const login: PassageMark = {
  kind: "finding",
  id: "a1f0-1",
  ref: { doc: DOC, block: "p2" },
  title: "Sign in, not Login",
  fails: true,
  span: { kind: "range", start: { run: 0, offset: 0 }, end: { run: 0, offset: 5 } },
  suggestion: "Sign in",
  fix: READER_WITH_FIXES.blocks[1].findings[0].fix,
};

const answered = (op: Partial<ChangeResult["ops"][number]> = {}): ChangeResult => ({
  schema: "kapi.change-result/v1",
  status: op.status === "refused" ? "refused" : "applied",
  record: "e-1",
  docs: [],
  ops: [{ i: 0, op: "set_content", status: "applied", at: { doc: DOC, block: "p2" }, ...op }],
});

const writes = { set_content: { fields: {} } } as unknown as FormatDescription["ops"];

beforeEach(() => {
  const read = memoryPassages([billing]);
  vi.spyOn(api, "passage").mockImplementation(async (_tab, body) => {
    const passage = await read(JSON.parse(body) as PassageRequest);
    return JSON.stringify({ passage: { ...passage, marks: [login] } });
  });
  vi.spyOn(api, "describeFormat").mockResolvedValue(JSON.stringify({ doc: DOC, ops: writes }));
  vi.spyOn(api, "applyChanges").mockResolvedValue(JSON.stringify(answered()));
  vi.spyOn(api, "blockHistory").mockResolvedValue(null);
  vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
  vi.spyOn(api, "readerRules").mockResolvedValue({ rules: [], rules_total: 0, attention: [] });
  vi.spyOn(api, "getReviewUnit").mockResolvedValue(null);
});
afterEach(() => vi.restoreAllMocks());

/** The page on an address, moving as it navigates. */
function open(view: string, recipe = project) {
  const went = vi.fn();
  function Routed() {
    const [at, setAt] = useState(view);
    const { heldBy } = useTypedText();
    const target = documentOf(at);
    if (!target) return <p>{at}</p>;
    return (
      <>
        <output>{heldBy}</output>
        <DocumentPage
          tabID="t1"
          project={recipe}
          at={target.at}
          back={target.back}
          onNavigate={(to) => {
            went(to);
            setAt(to);
          }}
        />
      </>
    );
  }
  render(
    <ErrorProvider>
      <TypedTextProvider>
        <Routed />
      </TypedTextProvider>
    </ErrorProvider>,
  );
  return went;
}

const press = async (name: string | RegExp, root: HTMLElement = document.body) =>
  userEvent.click(await within(root).findByRole("button", { name }));
/** Opens what is known beside the document, which is behind a button in a page this narrow. */
const about = () => press("About the text");
const slot = (name: string) => document.querySelector<HTMLElement>(`[data-slot="${name}"]`);
const place = () => document.querySelector<HTMLElement>("[data-passage-place]")!;
const sent = (i = 0) =>
  JSON.parse(vi.mocked(api.applyChanges).mock.calls[i][1]) as Required<ChangeSet>;

/** Rewrites the words in the editor. jsdom sends it no typing. */
function rewrite(from: string, to: string) {
  const { __lexicalEditor: editor } = document.querySelector(
    "[data-slot='text-editor'] [contenteditable]",
  ) as unknown as {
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

describe("the way back", () => {
  it.each([
    ["content:checks", "Back to Checks"],
    ["home", "Back to Home"],
    ["review:suggestions:suggested:01J", "Back to Review"],
    ["review:translations", "Back to Review"],
    ["context:explore", "Back to Explore"],
    [undefined, "Back to Documents"],
  ])("from a document opened on %s says %s", async (back, label) => {
    const went = open(documentView({ doc: DOC, block: "p2" }, back));
    await press(label);
    expect(went).toHaveBeenCalledWith(back ?? "content:documents");
  });

  it("stays the same from language to language and from text to text", async () => {
    const went = open(documentView({ doc: DOC, block: "p2" }, "content:checks"));
    await screen.findByText("Your credits reset today.");
    await userEvent.click(slot("document-language")!);
    await userEvent.click(await screen.findByRole("option", { name: /French/ }));
    expect(went).toHaveBeenLastCalledWith(
      documentView({ doc: DOC, block: "p2", edition: "fr" }, "content:checks"),
    );
    await userEvent.click(await screen.findByText("Vos crédits sont remis à zéro."));
    expect(went).toHaveBeenLastCalledWith(
      documentView({ doc: DOC, block: "p3", edition: "fr" }, "content:checks"),
    );
  });
});

describe("the languages of a document", () => {
  it("are the project's, with the original first", async () => {
    open(documentView({ doc: DOC }));
    await screen.findByText("Your credits reset today.");
    await userEvent.click(slot("document-language")!);
    const options = await screen.findAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual([
      expect.stringMatching(/English.*original/),
      expect.stringMatching(/French/),
      expect.stringMatching(/German/),
    ]);
  });

  it("are not offered in a project with one", async () => {
    open(documentView({ doc: DOC }), {
      ...project,
      defaults: { source_language: "en", target_languages: [] },
    });
    await screen.findByText("Your credits reset today.");
    expect(slot("document-language")).toBeNull();
  });

  it("are read beside the original when the person asks for it", async () => {
    open(documentView({ doc: DOC, edition: "fr" }));
    await screen.findByText("Facturation");
    expect(screen.queryByText("Your credits reset today.")).toBeNull();
    await userEvent.click(screen.getByRole("radio", { name: "With original" }));
    expect(await screen.findByText("Your credits reset today.")).toBeInTheDocument();
  });
});

describe("the texts of a document", () => {
  it("narrows the document to the texts that stand in one way, and back", async () => {
    const read = memoryPassages([billing]);
    const asked: PassageRequest[] = [];
    vi.mocked(api.passage).mockImplementation(async (_tab, body) => {
      const { only, ...q } = JSON.parse(body) as PassageRequest;
      asked.push({ ...q, ...(only && { only }) });
      const passage = await read(q);
      const counts = { all: 9, untranslated: 0, waiting: 4, rejected: 0, failing: 0 };
      return JSON.stringify({ passage: { ...passage, marks: [], counts, ...(only && { only }) } });
    });
    open(documentView({ doc: DOC, block: "p2", edition: "fr" }));
    await press(/^Waiting for approval ?4$/);
    await waitFor(() => expect(asked[asked.length - 1].only).toEqual({ standing: "waiting" }));
    await press(/^All ?9$/);
    await waitFor(() => expect(asked[asked.length - 1].only).toBeUndefined());
  });
});

describe("writing in a document", () => {
  it("saves the original, and reads the text and the findings again", async () => {
    open(documentView({ doc: DOC, block: "p3" }));
    await press("Edit");
    rewrite("reset today", "reset tomorrow");
    const [passages, files] = [api.passage, api.readerFile].map(
      (f) => vi.mocked(f as typeof api.passage).mock.calls.length,
    );
    await press("Save");
    await waitFor(() => expect(api.applyChanges).toHaveBeenCalled());
    expect(sent().ops[0]).toMatchObject({
      op: "set_content",
      at: { doc: DOC, block: "p3" },
      if_match: memoryRev([{ text: "Your credits reset today." }]),
    });
    await waitFor(() => {
      expect(vi.mocked(api.passage).mock.calls.length).toBeGreaterThan(passages);
      expect(vi.mocked(api.readerFile).mock.calls.length).toBeGreaterThan(files);
    });
  });

  it("approves a translation, and reads the findings with nothing on screen that shows them", async () => {
    open(documentView({ doc: DOC, block: "p3", edition: "fr" }));
    await press("Approve");
    await waitFor(() => expect(api.applyChanges).toHaveBeenCalled());
    expect(sent().ops[0]).toMatchObject({
      op: "decide",
      at: { doc: DOC, block: "p3", edition: "fr" },
    });
    // "This block" is in front, and the counts of Home and Checks still follow.
    expect(slot("document-findings")).toBeNull();
    await waitFor(() => expect(api.readerFile).toHaveBeenCalledWith("t1", DOC));
  });

  it("rejects a translation with what the person says is wrong", async () => {
    open(documentView({ doc: DOC, block: "p3", edition: "fr" }));
    await press("Reject");
    const why = await screen.findByRole("dialog", { name: "What is wrong?" });
    await press("Tone", why);
    await userEvent.type(within(why).getByRole("textbox"), "Too formal.");
    await press("Reject", why);
    await waitFor(() => expect(api.applyChanges).toHaveBeenCalled());
    expect(sent()).toMatchObject({
      ops: [
        {
          op: "decide",
          at: { doc: DOC, block: "p3", edition: "fr" },
          outcome: "reject",
          reasons: ["tone"],
        },
      ],
      note: "Too formal.",
    });
  });

  it("offers nothing to change where the format takes no edits", async () => {
    vi.mocked(api.describeFormat).mockResolvedValue(JSON.stringify({ doc: DOC, ops: {} }));
    open(documentView({ doc: DOC, block: "p2" }));
    // The finding is on its words, with nothing to press.
    await screen.findByRole("button", { name: "Login" });
    expect(screen.queryByRole("button", { name: /Edit|Fix/ })).toBeNull();
  });

  it("holds the words of the person on the page until they are saved", async () => {
    const went = open(documentView({ doc: DOC, block: "p3" }));
    await press("Edit");
    rewrite("reset today", "reset tomorrow");
    await waitFor(() => expect(document.querySelector("output")).toHaveTextContent("t1"));
    await userEvent.click(screen.getByText(/to see your invoices/));
    expect(went).not.toHaveBeenCalled();
    expect(await screen.findByText("Save or cancel first")).toBeInTheDocument();
    await press("Cancel");
    await waitFor(() => expect(document.querySelector("output")).toHaveTextContent(""));
  });
});

describe("fixing what a check found", () => {
  it("writes one fix, and says how many translations it leaves behind", async () => {
    vi.mocked(api.applyChanges).mockResolvedValue(
      JSON.stringify(
        answered({
          op: "replace_text",
          invalidates: [{ edition: "fr" }, { edition: "de" }],
        } as never),
      ),
    );
    open(documentView({ doc: DOC }));
    await press(/^Fix/);
    expect(
      await screen.findByText(/^Fixed\. 2 translations need an update\.$/),
    ).toBeInTheDocument();
    expect(sent()).toMatchObject({ ops: [login.fix], note: "Sign in, not Login" });
  });

  it("says why a fix was refused, in words of its own", async () => {
    vi.mocked(api.applyChanges).mockResolvedValue(
      JSON.stringify({
        ...answered({
          status: "refused",
          error: { code: "gate_failed", message: "the edit introduces 1 failing finding" },
        }),
        docs: [{ doc: DOC, findings: [{ message: "Write sign in in lower case.", fails: true }] }],
      }),
    );
    open(documentView({ doc: DOC }));
    await press(/^Fix/);
    expect(
      await screen.findByText(
        /The new words would break another rule\. Write sign in in lower case\.$/,
      ),
    ).toBeInTheDocument();
  });

  it("writes every fix of the file at once, and says which were not made", async () => {
    vi.spyOn(api, "fixFile").mockResolvedValue({
      ...READER_WITH_FIXES,
      refused: [{ finding_id: "a1f0-1", reason: "The words have moved." }],
    });
    open(documentView({ doc: DOC }));
    await about();
    await press("Fix all 2");
    expect(api.fixFile).toHaveBeenCalledWith("t1", DOC);
    expect(
      await screen.findByText(/1 fix was not made\. The words have moved\.$/),
    ).toBeInTheDocument();
  });
});

describe("beside the document", () => {
  it("counts the findings of the translations by language, apart from the original's", async () => {
    vi.mocked(api.readerFile).mockResolvedValue(READER_WITHOUT_FIXES);
    const went = open(documentView({ doc: DOC }));
    await about();
    const translations = await waitFor(() => {
      const el = slot("translation-findings");
      expect(el).not.toBeNull();
      return el!;
    });
    await waitFor(() => expect(slot("document-findings")).toHaveTextContent(/^Findings1/));
    expect(slot("document-findings")).not.toHaveTextContent("{date}");
    expect(translations).toHaveTextContent(/^Findings in the translations1French1$/);
    await press(/French/, translations);
    expect(went).toHaveBeenLastCalledWith(
      documentView({ doc: DOC, block: "p3", edition: "fr" }, "content:documents"),
    );
  });

  it("lists a translation's own findings, each with the places it is in", async () => {
    const missing = READER_WITHOUT_FIXES.blocks[2].findings[1];
    const twice = { ...missing, id: "e6f7-2", block_id: "p2" };
    const german = { ...missing, id: "e6f7-3", locale: "de" };
    vi.mocked(api.readerFile).mockResolvedValue({
      ...READER_CLEAN,
      findings: 3,
      blocks: READER_CLEAN.blocks.map((b, i) => ({
        ...b,
        findings: i === 1 ? [twice] : i === 2 ? [missing, german] : [],
      })),
    });
    const went = open(documentView({ doc: DOC, edition: "fr" }));
    await about();
    await waitFor(() => expect(slot("translation-findings")).not.toBeNull());
    expect(slot("translation-findings")).toHaveTextContent(
      /^Findings in this translation2Placeholder {date} is missing2 places$/,
    );
    expect(api.readerRules).toHaveBeenCalledWith("t1", DOC, "fr");
    // Each press goes on to the next text it is found in.
    for (const block of ["p2", "p3", "p2"]) {
      await press(/Placeholder/, slot("translation-findings")!);
      expect(went).toHaveBeenLastCalledWith(
        documentView({ doc: DOC, block, edition: "fr" }, "content:documents"),
      );
      await about();
      await userEvent.click(await screen.findByRole("tab", { name: "Document" }));
    }
  });

  // A finding about a translation as a whole names no text to go to.
  it("counts and lists the findings that name no text of the file", async () => {
    const missing = READER_WITHOUT_FIXES.blocks[2].findings[1];
    const whole = { ...missing, id: "d0-1", block_id: "", label: "The file is not valid" };
    const german = { ...whole, id: "d0-2", locale: "de" };
    vi.mocked(api.readerFile).mockResolvedValue({
      ...READER_CLEAN,
      findings: 3,
      document: [whole, german],
      blocks: READER_CLEAN.blocks.map((b, i) => ({ ...b, findings: i === 2 ? [missing] : [] })),
    });
    const went = open(documentView({ doc: DOC }));
    await about();
    await waitFor(() => expect(slot("translation-findings")).not.toBeNull());
    expect(slot("translation-findings")).toHaveTextContent(
      /^Findings in the translations3French2German1$/,
    );
    await press(/German/, slot("translation-findings")!);
    expect(went).toHaveBeenLastCalledWith(
      documentView({ doc: DOC, edition: "de" }, "content:documents"),
    );
    await about();
    await waitFor(() =>
      expect(slot("translation-findings")).toHaveTextContent(
        /^Findings in this translation1The file is not valid$/,
      ),
    );
    expect(within(slot("translation-findings")!).queryByRole("button")).toBeNull();
  });

  it("shows what is known about a translation, and takes a wording from memory", async () => {
    vi.mocked(api.getReviewUnit).mockResolvedValue({
      context: {
        point: { path: DOC },
        neighbourhood: { note: "Credits are given every month", window: 2 },
        history: {
          match: { score: 1, source: "Your credits reset today.", target: "Crédits remis à zéro." },
        },
        provenance: {},
      },
    } as unknown as ReviewUnitDetail);
    open(documentView({ doc: DOC, block: "p3", edition: "fr" }));
    await about();
    await waitFor(() => expect(slot("about-text")).toHaveTextContent("Crédits remis à zéro."));
    expect(slot("about-text")).toHaveTextContent("Credits are given every month");
    expect(api.getReviewUnit).toHaveBeenCalledWith("t1", "fr", DOC, "p3");
    await press(/Use/, slot("about-text")!);
    await waitFor(() => expect(api.applyChanges).toHaveBeenCalled());
    expect(sent().ops[0]).toMatchObject({
      op: "set_content",
      at: { doc: DOC, block: "p3", edition: "fr" },
    });
  });

  it("opens on the document for a text of the original", async () => {
    open(documentView({ doc: DOC, block: "p2" }));
    await waitFor(() => expect(place()).toHaveTextContent("Login to see your invoices."));
    await about();
    expect(await screen.findByRole("tab", { name: "Document" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await userEvent.click(screen.getByRole("tab", { name: "This block" }));
    expect(slot("about-text")).not.toBeNull();
    // What is known of a translation is not asked for the original.
    expect(api.getReviewUnit).not.toHaveBeenCalled();
  });
});
