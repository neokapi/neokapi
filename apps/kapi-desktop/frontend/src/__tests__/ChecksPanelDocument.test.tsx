import { act, fireEvent, render, screen, within, waitFor } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, it, expect, vi } from "vite-plus/test";
import type { ContentTree } from "@neokapi/ui-primitives/preview";
import { ChecksPanel } from "../components/ChecksPanel";
import { ErrorProvider } from "../components/ErrorBanner";
import { findingHighlights, findingSide } from "../lib/findingHighlights";
import {
  memoryPassages,
  memoryRev,
  memoryUnit,
  placeAt,
  type MemoryDocument,
} from "../stories/memoryPassages";
import type { CheckRunResult, DesktopFinding } from "../types/api";

// The file the findings were raised on, as InspectFileAnnotated returns it. The
// blocks are named by the reader (the key path), which is how the preview
// addresses a unit; the findings name them by id.
const tree: ContentTree = {
  format: "json",
  root: [
    {
      kind: "block",
      id: "b1",
      name: "greeting",
      type: "text",
      translatable: true,
      sourceLocale: "en",
      source: [{ text: "Please utilize the dashboard" }],
      targets: { de: [{ text: "Bitte nutzen Sie das Dashboard" }] },
    },
    {
      kind: "block",
      id: "b2",
      name: "welcome",
      type: "text",
      translatable: true,
      sourceLocale: "en",
      source: [
        { text: "Hello " },
        { ph: { id: "name", type: "var", data: "{name}", equiv: "name" } },
      ],
      targets: { de: [{ text: "Hallo" }] },
    },
  ],
  stats: { layers: 0, groups: 0, blocks: 2, data: 0, media: 0, runs: 3 },
};

const vocab: DesktopFinding = {
  category: "vocabulary",
  fails: true,
  message: 'Forbidden term "utilize" found',
  suggestion: 'Use "use" instead',
  original_text: "utilize",
  replacement: "use",
  block_id: "b1",
  field: "source",
  locale: "en",
  position: { kind: "range", start: { run: 0, offset: 7 }, end: { run: 0, offset: 14 } },
  source_runs: [{ text: "Please utilize the dashboard" }],
};

const dnt: DesktopFinding = {
  category: "do-not-translate",
  fails: true,
  message: 'Do-not-translate term "dashboard" is missing from the de target',
  original_text: "dashboard",
  block_id: "b1",
  field: "target",
  locale: "de",
  position: { kind: "range", start: { run: 0, offset: 19 }, end: { run: 1 } },
  source_runs: [{ text: "Please utilize the dashboard" }],
  target_runs: [{ text: "Bitte nutzen Sie das Dashboard" }],
};

const placeholder: DesktopFinding = {
  category: "placeholder",
  fails: true,
  message: "Placeholder {name} is missing from the de target",
  original_text: "{name}",
  block_id: "b2",
  field: "target",
  locale: "de",
  source_runs: [
    { text: "Hello " },
    { ph: { id: "name", type: "var", data: "{name}", equiv: "name" } },
  ],
  target_runs: [{ text: "Hallo" }],
};

const quotedOnly: DesktopFinding = {
  category: "register",
  fails: false,
  message: "Tone reads more formal than the brand's register",
  original_text: "Please",
  block_id: "b1",
  field: "source",
};

/** The documents the findings were raised on, as the Passage binding reads them. */
const GUIDE = "docs/start.md";
const STRINGS = "locales/en.json";
const german = (text: string) => ({ rev: memoryRev([{ text }]), runs: [{ text }] });
const documents: MemoryDocument[] = [
  {
    doc: GUIDE,
    title: "Start",
    format: "markdown",
    section: "Open the app",
    units: [
      memoryUnit(GUIDE, "h", "heading", "Open the app", { level: 2 }),
      memoryUnit(GUIDE, "p", "paragraph", "The dashboard opens first."),
      memoryUnit(GUIDE, "b1", "paragraph", "Please utilize the dashboard"),
    ],
  },
  {
    doc: STRINGS,
    title: "en.json",
    format: "json",
    units: [
      memoryUnit(
        STRINGS,
        "b2",
        "text",
        [
          { text: "Hello " },
          { ph: { id: "name", type: "code:variable", data: "{name}", equiv: "name" } },
        ],
        { name: "welcome", edition: german("Hallo") },
      ),
      memoryUnit(STRINGS, "b3", "text", "Open the dashboard", {
        name: "open",
        edition: german("Übersicht öffnen"),
      }),
    ],
  },
];

const onGuide: DesktopFinding = {
  ...vocab,
  ...placeAt(documents, { doc: GUIDE, block: "b1", words: "utilize", occurrence: 1 }),
};
const onTranslation: DesktopFinding = {
  ...placeholder,
  ...placeAt(documents, { doc: STRINGS, block: "b2", edition: "de" }),
};
const onComment: DesktopFinding = {
  category: "hygiene",
  fails: false,
  message: 'Content contains a doubled word: "the"',
  original_text: "the the",
  block_id: "func/Next",
  field: "source",
  lines: { first: 4, last: 4 },
  position: { kind: "range", start: { run: 0, offset: 8 }, end: { run: 0, offset: 15 } },
  source_runs: [{ text: "Next is the the next one." }],
};

const result: CheckRunResult = {
  pass: false,
  verdict: "failed",
  score: 40,
  files: [
    { path: "/p/docs/start.md", doc: "docs/start.md", findings: [onGuide] },
    { path: "/p/locales/en.json", doc: "locales/en.json", findings: [onTranslation, quotedOnly] },
    { path: "/p/next.go", doc: "next.go", findings: [onComment] },
  ],
};

function renderPanel(props: Partial<React.ComponentProps<typeof ChecksPanel>> = {}) {
  return render(
    <ErrorProvider>
      <ChecksPanel
        tabID="t1"
        result={result}
        passages={memoryPassages(documents, result)}
        previewTree={tree}
        {...props}
      />
    </ErrorProvider>,
  );
}

const choose = (i: number) => userEvent.click(screen.getAllByTestId("finding-row")[i]);
const detail = () => screen.getByTestId("finding-detail");
const marks = (root: ParentNode) =>
  Array.from(root.querySelectorAll<HTMLElement>('mark[data-overlay-type="finding"]'));

describe("ChecksPanel: the finding in its document", () => {
  it("reads the finding in its section, under the document's title", async () => {
    renderPanel();
    expect(await screen.findByText("The dashboard opens first.")).toBeInTheDocument();
    const text = within(detail()).getByRole("region", { name: "Start" });
    expect(within(text).getByRole("heading", { name: "Open the app" })).toBeInTheDocument();
    expect(text).toHaveTextContent("Please utilize the dashboard");
    expect(within(text).getByRole("button", { name: /utilize/ })).toBeInTheDocument();
  });

  describe("gathering the marks", () => {
    const check = { extent: "container", marks: ["term", "finding", "voice"] };
    const settle = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
    beforeEach(() => void vi.useFakeTimers());
    afterEach(() => void vi.useRealTimers());

    it("asks for the place the check gave, with the marks a check records", async () => {
      const read = vi.fn(memoryPassages(documents, result));
      renderPanel({ passages: read });
      await settle(300);
      expect(read).toHaveBeenLastCalledWith({ ref: JSON.parse(onGuide.place!), ...check });
    });

    it("checks the document of the last finding only when j is held through ten", async () => {
      const units = Array.from({ length: 11 }, (_, i) =>
        memoryUnit(GUIDE, `p${i}`, "paragraph", `Please utilize step ${i}`),
      );
      const long: MemoryDocument[] = [{ ...documents[0], units }];
      const findings = units.map((_, i) => ({
        ...vocab,
        ...placeAt(long, { doc: GUIDE, block: `p${i}`, words: "utilize", occurrence: 1 }),
      }));
      const held = {
        ...result,
        files: [{ path: "/p/docs/start.md", doc: "docs/start.md", findings }],
      };
      const read = vi.fn(memoryPassages(long, held));
      renderPanel({ result: held, passages: read });
      for (let i = 0; i < 10; i++) {
        await settle(33);
        fireEvent.keyDown(document.body, { key: "j", repeat: i > 0 });
      }
      await settle(300);
      const checks = read.mock.calls.map(([r]) => r).filter((r) => r.marks?.length !== 0);
      expect(checks).toEqual([{ ref: JSON.parse(findings[10].place!), ...check }]);
    });
  });

  it("reads a finding on a translation in the translation, beside its source", async () => {
    renderPanel();
    await choose(1);
    const text = await screen.findByRole("region", { name: "en.json" });
    expect(text).toHaveTextContent("Hallo");
    // The placeholder the translation lost is there to see in the source.
    expect(text).toHaveTextContent(/Hello\s*name/);
    expect(text).toHaveTextContent("Übersicht öffnen");
  });

  it("says when the text has changed since the check read it", async () => {
    const edited = documents.map((d) => ({
      ...d,
      units: d.units.map((u) =>
        u.ref.block === "b1"
          ? memoryUnit(d.doc, "b1", u.role, "Please utilize the new dashboard")
          : u,
      ),
    }));
    renderPanel({ passages: memoryPassages(edited, result) });
    expect(await screen.findByText("This block has changed since")).toBeInTheDocument();
  });

  it("says nothing of a change where the text is as the check read it", async () => {
    renderPanel();
    await screen.findByText("The dashboard opens first.");
    expect(screen.queryByText("This block has changed since")).not.toBeInTheDocument();
  });

  it("says when the block is no longer in the document", async () => {
    const without = documents.map((d) => ({
      ...d,
      units: d.units.filter((u) => u.ref.block !== "b1"),
    }));
    renderPanel({ passages: memoryPassages(without, result) });
    expect(await screen.findByText("start.md no longer contains this text.")).toBeInTheDocument();
  });

  it("opens the document at the finding's block, from the button and with o", async () => {
    const onOpenDocument = vi.fn();
    renderPanel({ onOpenDocument });
    await userEvent.click(await screen.findByRole("button", { name: "Open the document" }));
    expect(onOpenDocument).toHaveBeenCalledWith(JSON.parse(onGuide.place!), "content:checks");
    await choose(1);
    await userEvent.keyboard("o");
    expect(onOpenDocument).toHaveBeenLastCalledWith(
      expect.objectContaining({ doc: STRINGS, block: "b2", edition: "de" }),
      "content:checks",
    );
    // A finding that names no text opens the document it is in.
    await choose(2);
    await userEvent.keyboard("o");
    expect(onOpenDocument).toHaveBeenLastCalledWith({ doc: STRINGS }, "content:checks");
  });

  it("falls back to the quoted text for a finding with no place", async () => {
    renderPanel();
    await choose(2);
    const quote = within(detail()).getByTestId("finding-quote");
    expect(quote).toHaveTextContent("Please");
    expect(marks(quote)).toHaveLength(1);
  });

  it("reads a finding on a comment in the comment, and opens the file at its lines", async () => {
    const onOpenDocument = vi.fn();
    renderPanel({ onOpenDocument });
    await choose(3);
    const quote = within(detail()).getByTestId("finding-quote");
    expect(quote).toHaveTextContent("Next is the the next one.");
    expect(marks(quote)[0]).toHaveTextContent("the the");

    await userEvent.click(within(detail()).getByTestId("finding-open-document"));
    const sheet = await screen.findByRole("dialog");
    const back = within(sheet).getByRole("button", { name: /Back to checks/ });
    expect(onOpenDocument).not.toHaveBeenCalled();
    // Back returns to the finding, which stayed mounted behind the sheet.
    await userEvent.click(back);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getAllByTestId("finding-row")[3]).toHaveAttribute("aria-selected", "true");
  });

  it("opens the preview at the block, with the span in focus, where the page opens no document", async () => {
    renderPanel({ passages: memoryPassages(documents, result) });
    await userEvent.click(await screen.findByRole("button", { name: "Open the document" }));
    const sheet = await screen.findByRole("dialog");
    const focusRow = sheet.querySelector('[data-slot="file-preview-focus"]') as HTMLElement;
    // The block is addressed by its unit key, mapped from the finding's block id.
    expect(within(focusRow).getByText("greeting")).toBeInTheDocument();
    expect(within(focusRow).getByText('Forbidden term "utilize" found')).toBeInTheDocument();
    const focus = marks(sheet).filter((m) => m.getAttribute("data-emphasis") === "focus");
    expect(focus.map((m) => m.textContent)).toEqual(["utilize"]);
  });
});

describe("findingHighlights", () => {
  it("draws a source finding's span on the source, in focus, and the rest dimmed", () => {
    const out = findingHighlights([vocab, dnt, placeholder], vocab);
    expect(out.b1).toEqual([
      {
        side: "source",
        anchor: vocab.position,
        tone: "destructive",
        label: vocab.message,
        emphasis: "focus",
      },
      {
        side: "de",
        anchor: { kind: "block" },
        tone: "destructive",
        label: dnt.message,
        emphasis: "dim",
      },
      {
        side: "source",
        anchor: dnt.position,
        tone: "destructive",
        label: dnt.message,
        emphasis: "dim",
      },
    ]);
    // A target finding with no position marks its block whole on its locale.
    expect(out.b2).toEqual([
      {
        side: "de",
        anchor: { kind: "block" },
        tone: "destructive",
        label: placeholder.message,
        emphasis: "dim",
      },
    ]);
  });

  it("marks a source finding with no position on its block, and skips a finding with no block", () => {
    const out = findingHighlights(
      [quotedOnly, { ...quotedOnly, block_id: undefined, message: "unreadable" }],
      null,
    );
    expect(Object.keys(out)).toEqual(["b1"]);
    expect(out.b1).toEqual([
      { side: "source", anchor: { kind: "block" }, tone: "warning", label: quotedOnly.message },
    ]);
  });

  it("names the side a finding opens on", () => {
    expect(findingSide(vocab)).toBe("source");
    expect(findingSide(dnt)).toBe("de");
    expect(findingSide({ ...dnt, locale: undefined })).toBe("source");
  });
});
