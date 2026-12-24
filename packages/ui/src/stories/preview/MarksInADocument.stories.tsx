import type { Meta, StoryObj } from "@storybook/react-vite";
import FormatPreview from "../../components/preview/FormatPreview";
import type { ContentTree, Run } from "../../components/preview/types";

const meta: Meta = {
  title: "Preview/Marks in a document",
  parameters: {
    docs: {
      description: {
        component:
          "The rendered form of a document, with the marks of each block on its words: in a heading, in bold, in a link, on an inline code and in a table.",
      },
    },
  },
};

export default meta;
type Story = StoryObj;

const text = (t: string): Run => ({ text: t });
const span = (run: number, start: number, end: number) => ({
  kind: "range",
  start: { run, offset: start },
  end: { run, offset: end },
});
const term = (range: unknown) => ({
  type: "term",
  side: "source",
  spans: [{ range, text: "partner", props: { term: "partner" } }],
});
const finding = (range: unknown, props: Record<string, string>) => ({
  type: "qa",
  side: "source",
  spans: [{ range, props }],
});
const word = { category: "voice-vocabulary", replacement: "partner" };

const blocks: { id: string; role: string; level?: number; runs: Run[]; overlays?: unknown[] }[] = [
  {
    id: "title",
    role: "heading",
    level: 1,
    runs: [text("Partner handbook")],
    overlays: [term(span(0, 0, 7))],
  },
  {
    id: "bold",
    role: "paragraph",
    runs: [
      text("Every new "),
      { pcOpen: { id: "1", type: "fmt:bold" } },
      text("seller"),
      { pcClose: { id: "1", type: "fmt:bold" } },
      text(" signs in at the "),
      { pcOpen: { id: "2", type: "link:hyperlink", attrs: { href: "#portal" } } },
      text("seller portal"),
      { pcClose: { id: "2", type: "link:hyperlink" } },
      text("."),
    ],
    overlays: [finding(span(2, 0, 6), word), finding(span(6, 0, 6), word)],
  },
  {
    id: "code",
    role: "paragraph",
    runs: [text("Welcome, "), { ph: { id: "3", type: "code:variable", equiv: "name" } }, text("!")],
    overlays: [finding({ kind: "run", runId: "3" }, { message: "Say who is greeted" })],
  },
  { id: "one", role: "list-item", runs: [text("Send the contract.")] },
  {
    id: "two",
    role: "list-item",
    runs: [text("Open a partner account.")],
    overlays: [term(span(0, 7, 14))],
  },
];
const cells = [
  { id: "c1", runs: [text("Plan")], header: true },
  { id: "c2", runs: [text("Who it is for")], header: true },
  { id: "c3", runs: [text("Starter")] },
  { id: "c4", runs: [text("A new seller")], overlays: [finding(span(0, 6, 12), word)] },
];
const cell = ({ id, runs, header }: (typeof cells)[number]) => ({
  role: header ? "table-header" : "table-cell",
  blockId: id,
  runs,
  header,
});

const tree = {
  format: "openxml",
  stats: { layers: 0, groups: 0, blocks: 9, data: 0, media: 0, runs: 0 },
  root: [...blocks, ...cells].map(({ id, runs, overlays }) => ({
    kind: "block",
    id,
    source: runs,
    overlays,
  })),
  render: {
    role: "document",
    children: [
      ...blocks.map(({ id, role, level, runs }) => ({ role, level, runs, blockId: id })),
      {
        role: "table",
        children: [
          { role: "table-row", children: cells.slice(0, 2).map(cell) },
          { role: "table-row", children: cells.slice(2).map(cell) },
        ],
      },
    ],
  },
} as unknown as ContentTree;

/** Terms, findings and a finding on an inline code, with one block selected. */
export const OnItsWords: Story = {
  render: () => (
    <FormatPreview tree={tree} surface="app" selectedBlockId="bold" className="max-w-xl p-4" />
  ),
};

/** The same document for a host that turns the marks off. */
export const TurnedOff: Story = {
  render: () => (
    <FormatPreview tree={tree} surface="app" annotations={false} className="max-w-xl p-4" />
  ),
};

const kinds = [
  ["term", {}],
  ["qa", word],
  ["qa", { message: "Two spaces" }],
  ["entity", {}],
  ["segmentation", {}],
  ["alignment", {}],
  ["annotation", {}],
  ["language", { lang: "la" }],
] as const;
const everyKind = {
  format: "markdown",
  stats: { layers: 0, groups: 0, blocks: kinds.length, data: 0, media: 0, runs: 0 },
  root: kinds.map(([type, props], i) => ({
    kind: "block",
    id: `k${i}`,
    source: [text(`Invite every partner to the ${type} portal.`)],
    overlays: [{ type, side: "source", spans: [{ range: span(0, 13, 20), props }] }],
  })),
} as unknown as ContentTree;

/**
 * Every kind of mark on the white page a document has by default. The page
 * stays white in a dark app, so a mark takes the ink of the page and never one
 * picked for the theme.
 */
export const OnThePage: Story = {
  render: () => (
    <div className="flex max-w-xl flex-col gap-4 p-4">
      <FormatPreview tree={everyKind} />
      <FormatPreview tree={tree} />
    </div>
  ),
};
