import type { Meta, StoryObj } from "@storybook/react-vite";
import * as React from "react";
import type { Passage } from "@neokapi/contract-types";
import {
  addTableHeads,
  growPassage,
  PassageAt,
  PassagePlaces,
  PassageRefused,
  PassageView,
  type PassageSide,
  type PassageViewProps,
} from "../../components/passage";
import { Button } from "../../components/ui/button";
import { Input } from "../../components/ui/input";
import { Label } from "../../components/ui/label";
import {
  catalog,
  codeSample,
  component,
  documentPage,
  everyKind,
  form,
  formTranslated,
  formWords,
  guide,
  longTable,
  looseCells,
  numberedSteps,
  passage,
  pluralForms,
  repeatedCell,
  rightToLeft,
  stacked,
  tableStart,
  tableWindow,
  translated,
  unit,
  unread,
  wordsAt,
  wordsGone,
  workbook,
} from "./passages";
import type { Run } from "../../components/preview/types";

const meta = {
  title: "Preview/Passage",
  component: PassageView,
  parameters: {
    docs: {
      description: {
        component:
          "A place in its document: the text around it as the document lays it out, with what is recorded about each part on the words it is about. The place carries a bar and the full ink. A fill marks the words that led there, and a line under words marks something recorded, in a pattern for each kind.",
      },
    },
  },
  decorators: [
    (Story) => (
      <div className="mx-auto max-w-3xl p-6 max-sm:p-3">
        <Story />
      </div>
    ),
  ],
  args: { passage: guide, onShowMore: () => {}, onOpenDocument: () => {} },
} satisfies Meta<typeof PassageView>;

export default meta;
type Story = StoryObj<typeof meta>;

/** A sentence in its paragraph, in its section, under the document's name. The
 *  words that led here are the second "alert", not the first. */
export const InASection: Story = {};

/** Items with the numbers that they have in the document, and bullets among them. */
export const NumberedSteps: Story = { args: { passage: numberedSteps } };

/** The same place in Norwegian, with the English under it. */
export const TranslationBesideItsSource: Story = { args: { passage: translated } };

/** Every unit in both languages, side by side where there is room. */
export const BothLanguages: Story = { args: { passage: translated, reading: "both" } };

/** Each kind of mark, with its own line and its own icon. */
export const EveryKindOfMark: Story = {
  args: { passage: everyKind, onOpenMark: () => {} },
};

/** Several things recorded on the same words: a line for each, and one place
 *  that opens them all. */
export const SeveralMarksOnTheSameWords: Story = { args: { passage: stacked } };

/** Voice is never kept here, and the notes could not be read this time. */
export const NotEverythingWasChecked: Story = { args: { passage: unread } };

/** The words of the link are no longer in the text. The block is still the place. */
export const WordsNoLongerThere: Story = { args: { passage: wordsGone } };

export const RightToLeft: Story = { args: { passage: rightToLeft } };

/** Both forms of a plural, because a mistake can sit in one of them. */
export const Plural: Story = { args: { passage: pluralForms } };

/** A long table scrolls in a box of its own, and opens on its cell. */
export const LongTable: Story = { args: { passage: longTable } };

/** A sheet of cells, one text in three of them, and what is hidden or on no sheet. */
export const Workbook: Story = { args: { passage: workbook, onPlace: () => {} } };

/** A link to a cell that shows the text of another. */
export const RepeatedCell: Story = { args: { passage: repeatedCell, onPlace: () => {} } };

/** The middle of a table: its headings are not in the answer, so none are drawn. */
export const PartOfATable: Story = { args: { passage: tableWindow } };

/** The same part, with the headings its host asked for. The rows between them
 *  and the part are still to be read, and the button stands where they belong. */
export const PartOfATableWithHeadings: Story = {
  args: { passage: addTableHeads(tableWindow, tableStart) },
};

/** Cells from a reader that records no place for them. */
export const CellsWithNoPlace: Story = { args: { passage: looseCells } };

/** A code sample stays the same in every language. */
export const CodeSample: Story = { args: { passage: codeSample } };

/** The strings of an interface component, each as what it is on the screen. */
export const ComponentStrings: Story = {
  name: "Component strings",
  args: { passage: component },
};

function RunningForm(): React.ReactElement {
  return (
    <div className="flex flex-col gap-3 p-5">
      <p className="text-base font-semibold">New alert</p>
      <p className="text-sm text-muted-foreground">The person on duty sees it at once.</p>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="who">Who gets it</Label>
        <Input id="who" defaultValue="Ada" />
      </div>
      <div className="flex gap-2">
        <Button className="ring-2 ring-ring ring-offset-2">Alert Ada</Button>
        <Button variant="outline">Cancel</Button>
      </div>
    </div>
  );
}

/** The component running, with the words of the place and their marks beneath. */
export const Live: Story = {
  name: "Live in the app",
  args: { passage: component, drawers: { live: () => <RunningForm /> } },
};

const RENDERED: Passage = {
  ...guide,
  rung: "rendered",
  ladder: [
    { rung: "live", reached: false, why: "no_component" },
    { rung: "rendered", reached: true, url: "/preview/main?item=docs/guide/alerts.md" },
    { rung: "laid_out", reached: true },
    { rung: "neighbours", reached: true },
  ],
};

const PAGE = `<body style="font:16px/1.6 Georgia,serif;margin:24px;max-width:40em">
<h2>Send an alert</h2><p>The person on duty reads alerts first.</p>
<p style="background:#e7f3ea">An alert reaches one person. Send an alert to <i>name</i> when the
<a href="#">nightly export</a> stops, and <b>say what to do next</b>.</p>
<ul><li>Keep it under two sentences.</li></ul></body>`;

/** The document as its format renders it. */
export const Rendered: Story = {
  name: "As published",
  args: {
    passage: RENDERED,
    drawers: {
      rendered: () => (
        <iframe title="Alerts" srcDoc={PAGE} className="block h-72 w-full border-0 bg-white" />
      ),
    },
  },
};

/** Nothing records a heading or a component, so the text around it is what there
 *  is. A catalog reads as its keys and their texts. */
export const Neighbours: Story = {
  name: "Nearby text, a catalog",
  args: { passage: catalog },
};

/** One paragraph and nothing around it. It is a paragraph, not a title. */
export const OneParagraph: Story = {
  args: {
    passage: passage({
      units: [unit("p1", "paragraph", "An alert reaches one person.")],
      container: { kind: "document", title: "Alerts", more_before: false, more_after: false },
    }),
  },
};

function Growing({ passage: start, ...props }: PassageViewProps): React.ReactElement {
  const [shown, setShown] = React.useState(start);
  const [loading, setLoading] = React.useState<Partial<Record<PassageSide, boolean>>>({});
  const more = (side: PassageSide, cursor: string) => {
    setLoading({ [side]: true });
    setTimeout(() => {
      const at = Number(cursor);
      const page =
        side === "before"
          ? documentPage(Math.max(1, at - 5), at)
          : documentPage(at, Math.min(31, at + 5));
      setShown((now) => growPassage(now, page, side));
      setLoading({});
    }, 300);
  };
  return <PassageView {...props} passage={shown} loadingMore={loading} onShowMore={more} />;
}

/** A whole document, opened on its place. It grows outwards, and the place stays
 *  where it is on the screen. */
export const WholeDocument: Story = {
  args: { passage: documentPage(13, 18) },
  render: (args) => <Growing {...args} />,
};

const onAPhone: Story["decorators"] = [
  (Story) => (
    <div className="mx-auto w-[390px] border-x border-border">
      <Story />
    </div>
  ),
];

/** The text was edited after somebody recorded this place. */
export const ChangedSince: Story = { args: { rev: "r:1111111111111111" } };

const readGuide = () => Promise.resolve(guide);
/** One step of the long document, with its words found. */
const readStep: React.ComponentProps<typeof PassagePlaces>["read"] = async ({ ref }) => {
  const at = Number(ref.block!.slice("doc-p".length));
  const page = documentPage(at, at + 1);
  const said = page.units[1].source;
  return {
    ...page,
    ref,
    container: { ...page.container, kind: "section" },
    words: { found: true, count: 1, span: wordsAt(said.runs as Run[], ref.words!) },
  };
};
const neverHere = () => new Promise<Passage>(() => {});
const blockGone = () =>
  Promise.reject(
    new PassageRefused({ code: "not_found", field: "block", message: "no such block" }),
  );
const offline = () => Promise.reject(new Error("The server did not answer."));

/**
 * What a screen that holds only an address shows: the shape of a paragraph
 * while the text is read, a place that is gone, and a reading that failed.
 */
export const ReadFromItsAddress: Story = {
  render: () => (
    <div className="flex flex-col gap-8">
      <PassageAt at={guide.ref} read={readGuide} onOpenDocument={() => {}} />
      <PassageAt at={guide.ref} read={neverHere} />
      <PassageAt at={guide.ref} read={blockGone} onOpenDocument={() => {}} />
      <PassageAt at={guide.ref} read={offline} />
    </div>
  ),
};

/** Three places read one at a time, where a list names more of them than it holds. */
export const SeveralPlaces: Story = {
  render: () => (
    <PassagePlaces
      label="What becomes a finding"
      places={["doc-p3", "doc-p9", "doc-p21"].map((block) => ({
        doc: guide.ref.doc,
        block,
        words: "The person on duty",
      }))}
      total={4046}
      read={readStep}
      onOpenDocument={() => {}}
    />
  ),
};

/** A form with the colours, sizes and edges of its Word file. The place is in a
 *  cell with a colour, and what is recorded there stays readable. */
export const InItsOwnColours: Story = { args: { passage: form } };

/** The words asked for stand out from a highlight of the document's. */
export const WordsOnAHighlight: Story = { args: { passage: formWords } };

/** A translation takes the look of the whole text, and its original keeps the
 *  look of single words. */
export const ColoursInBothLanguages: Story = {
  args: { passage: formTranslated, reading: "both" },
};

export const PhoneWidthColours: Story = { args: { passage: form }, decorators: onAPhone };

/** A phone's width, with the translation over its source. */
export const PhoneWidth: Story = { args: { passage: translated }, decorators: onAPhone };

/** A table on a phone scrolls in its box, and the page does not. */
export const PhoneWidthWorkbook: Story = {
  args: { passage: workbook, onPlace: () => {} },
  decorators: onAPhone,
};
export const PhoneWidthTable: Story = { args: { passage: longTable }, decorators: onAPhone };

/** A catalog on a phone puts each key above its text. */
export const PhoneWidthCatalog: Story = { args: { passage: catalog }, decorators: onAPhone };
