import type { Meta, StoryObj } from "@storybook/react-vite";
import { useMemo, useState } from "react";
import { ErrorProvider } from "../components/ErrorBanner";
import { ChecksPanel } from "../components/ChecksPanel";
import type { CheckRunResult } from "../types/api";
import type { ChangePort } from "@neokapi/editor";
import type { PassageUnit, Run } from "@neokapi/contract-types";
import { MemoryChanges, type MemoryBlock } from "./memoryChanges";
import { memoryPassages, memoryUnit, placeAt, type MemoryDocument } from "./memoryPassages";

const STRINGS = "src/locales/en.json";
const GUIDE = "docs/guide/credits.md";

const variable = (id: string, name: string): Run => ({
  ph: { id, type: "code:variable", data: `{${name}}`, equiv: name },
});
const german = (runs: Run[]): PassageUnit["edition"] => ({
  rev: `r:${JSON.stringify(runs)}`,
  runs,
  status: "translated",
  waiting: true,
});

const UTILIZE = "Please utilize the dashboard to review your credits.";
const RESET: Run[] = [
  { text: "Your credits reset on " },
  variable("1", "date"),
  { text: ". Leverage them before then." },
];

/** The checked files, as the Passage binding reads them. */
const DOCUMENTS: MemoryDocument[] = [
  {
    doc: GUIDE,
    title: "Credits",
    format: "markdown",
    section: "When credits reset",
    units: [
      memoryUnit(GUIDE, "h1", "heading", "When credits reset", { level: 2 }),
      memoryUnit(
        GUIDE,
        "p1",
        "paragraph",
        "Each plan comes with a number of credits for the month. A translation or a check by a model uses some of them.",
      ),
      memoryUnit(GUIDE, "blk-3", "paragraph", RESET),
      memoryUnit(GUIDE, "l1", "list_item", "Credits you have bought stay until you use them."),
      memoryUnit(GUIDE, "l2", "list_item", "Credits from your plan do not carry over."),
      memoryUnit(
        GUIDE,
        "blk-5",
        "paragraph",
        "Kindly proceed to the billing area at your earliest convenience.",
      ),
    ],
  },
  {
    doc: STRINGS,
    title: "en.json",
    format: "json",
    units: [
      memoryUnit(STRINGS, "home.title", "text", "Overview", {
        name: "home.title",
        edition: german([{ text: "Übersicht" }]),
      }),
      memoryUnit(STRINGS, "blk-1", "text", "Welcome to Acme Cloud, where your team ships faster.", {
        name: "home.welcome",
        edition: german([{ text: "Willkommen bei Acme Wolke, wo Ihr Team schneller liefert." }]),
      }),
      memoryUnit(STRINGS, "blk-2", "text", UTILIZE, {
        name: "home.credits",
        edition: german([{ text: "Bitte nutzen Sie das Dashboard, um Ihr Guthaben zu prüfen." }]),
      }),
      memoryUnit(
        STRINGS,
        "blk-4",
        "text",
        [{ text: "You have " }, variable("1", "count"), { text: " new messages" }],
        { name: "home.messages", edition: german([{ text: "Sie haben neue Nachrichten" }]) },
      ),
    ],
  },
];

/** The blocks with a fix, as the change service reads them. */
const CHECKED_BLOCKS: MemoryBlock[] = [
  { doc: STRINGS, block: "blk-2", text: UTILIZE },
  {
    doc: GUIDE,
    block: "blk-3",
    text: 'Your credits reset on <x id="1/"/>. Leverage them before then.',
    codes: { "1/": { kind: "placeholder", type: "code:variable", equiv: "date" } },
  },
];
const READER = new MemoryChanges(CHECKED_BLOCKS);

/** A finding's fix: the replace_text the check carries, under the revision it read. */
function fixFor(block: string, start: number, end: number, run: number, text: string): string {
  const b = CHECKED_BLOCKS.find((x) => x.block === block)!;
  return JSON.stringify({
    op: "replace_text",
    at: { doc: b.doc, block },
    if_match: READER.rev(b),
    edits: [{ range: { start: { run, offset: start }, end: { run, offset: end } }, text }],
  });
}

const PASSING: CheckRunResult = {
  pass: true,
  verdict: "passed",
  score: 100,
  files: [{ path: "src/locales/en.json", doc: "src/locales/en.json", findings: [] }],
};

const PASSING_WITH_WARNINGS: CheckRunResult = {
  ...PASSING,
  warnings: [
    {
      code: "voice.unknown_key",
      message:
        'unknown key "vocab" (line 9) is ignored when the profile loads; check its spelling and the section it sits under',
      source: ".kapi/voice.yaml",
      key: "channels.docs.vocabulary",
    },
  ],
};

const NOTHING_TO_CHECK: CheckRunResult = {
  pass: false,
  verdict: "did_not_run",
  did_not_run_cause: "nothing_to_check",
  did_not_run: ["no content blocks were checked"],
  score: 100,
  files: [{ path: "src/locales/en.json", doc: "src/locales/en.json", findings: [] }],
};

/** A deck of charts: kapi reads its title and none of its text. */
const NO_TEXT: CheckRunResult = {
  pass: false,
  verdict: "did_not_run",
  did_not_run_cause: "nothing_to_check",
  did_not_run: [
    "decks/revenue.pptx holds no text kapi can read, only properties such as its title",
  ],
  no_content: [{ path: "decks/revenue.pptx", properties: true }],
  score: 100,
  files: [{ path: "decks/revenue.pptx", doc: "decks/revenue.pptx", findings: [] }],
};

const PASSING_WITH_NO_CONTENT: CheckRunResult = {
  ...PASSING,
  no_content: [
    { path: "decks/revenue.pptx", properties: true },
    { path: "docs/draft.md", empty: true },
    { path: "src/locales/limits.json" },
  ],
};

const CHECKER_INVALID: CheckRunResult = {
  pass: false,
  verdict: "did_not_run",
  did_not_run_cause: "checker_invalid",
  did_not_run: ["placeholder reported no finding on its canary on src/locales/en.json (de)"],
  score: 100,
  files: [{ path: "src/locales/en.json", doc: "src/locales/en.json", findings: [] }],
};

const FAILING: CheckRunResult = {
  pass: false,
  verdict: "failed",
  score: 58,
  files: [
    {
      path: GUIDE,
      doc: GUIDE,
      findings: [
        {
          category: "vocabulary",
          rule: "terms.vocabulary",
          fails: false,
          message: 'Forbidden term "Leverage" found',
          suggestion: 'Use "use" instead',
          original_text: "Leverage",
          replacement: "Use",
          point: "support/docs",
          block_id: "blk-3",
          field: "source",
          locale: "en",
          fix: fixFor("blk-3", 2, 10, 2, "Use"),
          position: { kind: "range", start: { run: 2, offset: 2 }, end: { run: 2, offset: 10 } },
          source_runs: RESET,
          ...placeAt(DOCUMENTS, { doc: GUIDE, block: "blk-3", words: "Leverage", occurrence: 1 }),
        },
        {
          category: "register",
          rule: "voice.register",
          fails: false,
          message: "Tone reads more formal than the brand's casual register",
          block_id: "blk-5",
          field: "source",
          locale: "en",
          source_runs: [
            { text: "Kindly proceed to the billing area at your earliest convenience." },
          ],
          ...placeAt(DOCUMENTS, { doc: GUIDE, block: "blk-5" }),
        },
      ],
    },
    {
      path: STRINGS,
      doc: STRINGS,
      findings: [
        {
          category: "do-not-translate",
          rule: "terms.do-not-translate",
          fails: true,
          message:
            'Do-not-translate term "Acme Cloud" is missing from the de target: it appears to have been translated or altered',
          suggestion: 'Keep "Acme Cloud" verbatim in the target',
          original_text: "Acme Cloud",
          block_id: "blk-1",
          field: "target",
          locale: "de",
          position: { kind: "range", start: { run: 0, offset: 11 }, end: { run: 0, offset: 21 } },
          source_runs: [{ text: "Welcome to Acme Cloud, where your team ships faster." }],
          target_runs: [{ text: "Willkommen bei Acme Wolke, wo Ihr Team schneller liefert." }],
          ...placeAt(DOCUMENTS, { doc: STRINGS, block: "blk-1", edition: "de" }),
        },
        {
          category: "vocabulary",
          rule: "terms.vocabulary",
          fails: true,
          message: 'Forbidden term "utilize" found',
          suggestion: 'Use "use" instead',
          original_text: "utilize",
          replacement: "use",
          block_id: "blk-2",
          field: "source",
          locale: "en",
          fix: fixFor("blk-2", 7, 14, 0, "use"),
          position: { kind: "range", start: { run: 0, offset: 7 }, end: { run: 0, offset: 14 } },
          source_runs: [{ text: UTILIZE }],
          ...placeAt(DOCUMENTS, { doc: STRINGS, block: "blk-2", words: "utilize", occurrence: 1 }),
        },
        {
          category: "vocabulary",
          rule: "terms.vocabulary",
          fails: false,
          suggested: true,
          message: 'Prefer "overview" to "dashboard" in product copy',
          suggestion: 'Use "overview" instead',
          original_text: "dashboard",
          replacement: "overview",
          block_id: "blk-2",
          field: "source",
          locale: "en",
          fix: fixFor("blk-2", 19, 28, 0, "overview"),
          position: { kind: "range", start: { run: 0, offset: 19 }, end: { run: 0, offset: 28 } },
          source_runs: [{ text: UTILIZE }],
          ...placeAt(DOCUMENTS, {
            doc: STRINGS,
            block: "blk-2",
            words: "dashboard",
            occurrence: 1,
          }),
        },
        {
          category: "placeholder",
          rule: "placeholder.missing",
          fails: true,
          message: "Placeholder {count} is missing from the de target",
          original_text: "{count}",
          block_id: "blk-4",
          field: "target",
          locale: "de",
          target_runs: [{ text: "Sie haben neue Nachrichten" }],
          ...placeAt(DOCUMENTS, { doc: STRINGS, block: "blk-4", edition: "de" }),
        },
      ],
    },
    {
      path: "src/billing/reset.go",
      doc: "src/billing/reset.go",
      findings: [
        {
          category: "hygiene",
          rule: "hygiene.doubled-word",
          fails: false,
          message: 'Content contains a doubled word: "the"',
          original_text: "the the",
          block_id: "func/NextReset",
          field: "source",
          locale: "en",
          lines: { first: 41, last: 42 },
          position: { kind: "range", start: { run: 0, offset: 25 }, end: { run: 0, offset: 32 } },
          source_runs: [
            { text: "NextReset is the date of the the next reset, in the time zone of the team." },
          ],
        },
      ],
    },
  ],
};
const PASSAGES = memoryPassages(DOCUMENTS, FAILING);

/** Selects the finding at an index of the list. */
async function choose(canvas: HTMLElement, index: number) {
  canvas.querySelectorAll<HTMLElement>('[data-testid="finding-row"]')[index]?.click();
}

const meta: Meta<typeof ChecksPanel> = {
  title: "Pages/ChecksPanel",
  component: ChecksPanel,
  tags: ["autodocs"],
  decorators: [
    (Story) => (
      <ErrorProvider>
        <div style={{ height: 760 }}>
          <Story />
        </div>
      </ErrorProvider>
    ),
  ],
  parameters: {
    docs: {
      description: {
        component:
          "Runs content checks (do-not-translate, placeholder integrity, brand vocabulary) over a project's files like tests over code. The findings are a list by file, and the one selected is read in its document, with a one-click fix where it carries a safe structured replacement.",
      },
    },
  },
};

export default meta;
type Story = StoryObj<typeof ChecksPanel>;

/** A clean run — everything passes. */
export const Passing: Story = {
  args: { tabID: "story", result: PASSING },
};

/**
 * A passing run whose voice profile carries configuration to fix. The warnings
 * sit apart from the findings, and the verdict and score are the clean run's.
 */
export const PassingWithWarnings: Story = {
  args: { tabID: "story", result: PASSING_WITH_WARNINGS },
};

/**
 * A failing run over a guide, a string catalog and a source file. The first
 * finding is read in its section, with the words marked.
 */
export const Failing: Story = {
  args: { tabID: "story", result: FAILING, passages: PASSAGES },
};
export const FailingDark: Story = {
  args: Failing.args,
  globals: { theme: "dark" },
};

/** A finding on a translation: the whole translation is marked, beside its source. */
export const OnATranslation: Story = {
  args: Failing.args,
  play: ({ canvasElement }) => choose(canvasElement, 2),
};

/** A finding on a comment in code has no place in a document's text, so its lines are named. */
export const OnAComment: Story = {
  args: Failing.args,
  play: ({ canvasElement }) => choose(canvasElement, 6),
};

/** The text was edited after the run: the finding stays, and the place says so. */
export const ChangedSince: Story = {
  args: {
    ...Failing.args,
    passages: memoryPassages(
      DOCUMENTS.map((d) => ({
        ...d,
        units: d.units.map((u) =>
          u.ref.block === "blk-3"
            ? memoryUnit(d.doc, "blk-3", u.role, "Your credits reset on the first of the month.")
            : u,
        ),
      })),
    ),
  },
};

/** The block was deleted after the run. */
export const Gone: Story = {
  args: {
    ...Failing.args,
    passages: memoryPassages(
      DOCUMENTS.map((d) => ({ ...d, units: d.units.filter((u) => u.ref.block !== "blk-3") })),
    ),
  },
};

/** A run with nothing in scope: it did not run, and never reads as passing. */
export const DidNotRun: Story = {
  args: { tabID: "story", result: NOTHING_TO_CHECK },
};

/** The only file is a deck of charts: kapi reads its title, and says that it read no text. */
export const NoTextKapiCanRead: Story = {
  args: { tabID: "story", result: NO_TEXT },
};

/** A passing run that names the files it found no text in. */
export const PassingWithNoContent: Story = {
  args: { tabID: "story", result: PASSING_WITH_NO_CONTENT },
  play: ({ canvasElement }) => {
    canvasElement.querySelector<HTMLElement>('[data-testid="check-no-content"] button')?.click();
  },
};

/** The same files above a list of findings. */
export const FailingWithNoContent: Story = {
  args: {
    ...Failing.args,
    result: { ...FAILING, no_content: PASSING_WITH_NO_CONTENT.no_content },
  },
};

/** A run whose checker missed its canary: nothing it reported can be trusted. */
export const CheckerInvalid: Story = {
  args: { tabID: "story", result: CHECKER_INVALID },
};
export const CheckerInvalidDark: Story = {
  args: CheckerInvalid.args,
  globals: { theme: "dark" },
};

/** The loading/skeleton state while a run is in flight. */
export const Loading: Story = {
  args: { tabID: "story", forceLoading: true },
};

/**
 * Interactive: Apply fix sends the finding's fix to the change service, and the
 * finding leaves the list once it lands. The in-memory service stands in for
 * the bindings.
 */
export const InteractiveFix: StoryObj<typeof ChecksPanel> = {
  render: () => {
    function Wrapper() {
      const [result, setResult] = useState<CheckRunResult>(FAILING);
      const [changes] = useState<ChangePort>(() => {
        const memory = new MemoryChanges(CHECKED_BLOCKS);
        return {
          read: (r) => memory.read(r),
          describe: () => memory.describe(),
          history: (r) => memory.history(r),
          apply: async (set) => {
            const res = await memory.apply(set);
            if (res.status === "applied") {
              const fixed = new Set(set.ops.map((op) => ("at" in op ? op.at.block : "")));
              setResult((prev) => {
                const files = prev.files.map((f) => ({
                  ...f,
                  findings: f.findings.filter((x) => !(x.fix && fixed.has(x.block_id ?? ""))),
                }));
                const failing = files.some((f) => f.findings.some((x) => x.fails));
                return { ...prev, pass: !failing, verdict: failing ? "failed" : "passed", files };
              });
            }
            return res;
          },
        };
      });
      const passages = useMemo(() => memoryPassages(DOCUMENTS, result), [result]);
      return <ChecksPanel tabID="story" result={result} changes={changes} passages={passages} />;
    }
    return <Wrapper />;
  },
};

/**
 * The block changed after the check read it. Apply fix writes nothing, shows
 * the text as it stands and asks before applying the fix to it.
 */
export const StaleFix: Story = {
  name: "Fix: changed since the check",
  play: ({ canvasElement }) => choose(canvasElement, 3),
  args: {
    tabID: "story",
    result: FAILING,
    passages: PASSAGES,
    changes: (() => {
      const memory = new MemoryChanges(CHECKED_BLOCKS);
      memory.touch(
        "src/locales/en.json",
        "blk-2",
        "Please do utilize the dashboard before your credits reset.",
      );
      return memory;
    })(),
  },
};

/**
 * The block changed after the check read it, and its words now have a bold
 * span among them. The fix's plain-text replacement would delete the bold, so
 * after Apply fix the prompt says why and offers only to keep the text.
 */
export const StaleFixOverFormatting: Story = {
  name: "Fix: words now span formatting",
  play: ({ canvasElement }) => choose(canvasElement, 3),
  args: {
    tabID: "story",
    result: FAILING,
    passages: PASSAGES,
    changes: (() => {
      const memory = new MemoryChanges(CHECKED_BLOCKS);
      memory.touch(
        "src/locales/en.json",
        "blk-2",
        'Please util<x id="1"/>ize<x id="/1"/> the dashboard to review your credits.',
      );
      return memory;
    })(),
  },
};
