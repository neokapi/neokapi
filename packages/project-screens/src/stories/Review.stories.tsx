import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { expect, fn, userEvent, within } from "storybook/test";
import { Button, ListDetailPane } from "@neokapi/ui-primitives";
import { PassageAt } from "@neokapi/ui-primitives/passage";
import { DecisionBar } from "../DecisionBar";
import { ReviewView, type ReviewViewProps } from "../ReviewView";
import { queueKey, type QueueEntry, type QueueFilter } from "../queue";
import { QuestionScreen } from "../screens";
import type { ProjectScreensPort } from "../port";
import type { RuleDecision } from "../types";
import {
  DECIDE_VIEW,
  MAP_PENDING,
  NOTE_DECISION,
  QUEUE_CHANGE,
  QUEUE_COUNTS,
  QUEUE_ENTRIES,
  QUEUE_SOURCE,
  QUEUE_TRANSLATIONS,
  READER_WITH_FIXES,
  readKapiMart,
  reportedIn,
} from "./fixtures";

/** Notes a tool recorded over some weeks, none of them seen in a document. */
const NOTES: RuleDecision[] = Array.from({ length: 31 }, (_, i) => ({
  ...NOTE_DECISION,
  id: `0nk${i}`,
  short: `0nk${i}`,
  sentence: `Terminology from the shared workspace: ${61 + i} concepts in the project's terms store`,
  label: `Terminology from the shared workspace: ${61 + i} concepts in the project's terms store`,
  seen: undefined,
  seen_at: undefined,
  recorded_by: { kind: "tool", name: "kapi" },
  times: i + 1,
  last_at: "2026-11-15T09:12:00Z",
}));

const PORT: ProjectScreensPort = {
  readerFile: async () => READER_WITH_FIXES,
  decideView: async () => ({
    ...DECIDE_VIEW,
    decisions: [...DECIDE_VIEW.decisions, ...NOTES],
  }),
  decide: async () => ({ answer: "keep" as const, kept: 1, dropped: 0, later: 0 }),
  passage: readKapiMart,
};

const [READ_AT] = reportedIn("shop").places;

/** A host of the queue: it keeps the filter and the open item, and draws the pane. */
function Queue({ entries, selected, filter: given, ...props }: ReviewViewProps) {
  const [filter, setFilter] = useState<QueueFilter>(given);
  const shown = (entries ?? []).filter(
    (e) =>
      (!filter.kind || e.kind === filter.kind) &&
      (!filter.locale || e.locale === filter.locale) &&
      (!filter.assigned || e.assignee?.me),
  );
  const [picked, setPicked] = useState(selected);
  const open = shown.find((e) => queueKey(e) === picked) ?? shown[0];
  return (
    <ReviewView
      {...props}
      entries={entries && shown}
      filter={filter}
      onFilter={setFilter}
      onShowAll={() => setFilter({})}
      selected={open ? queueKey(open) : null}
      onSelect={setPicked}
      detail={open && <Pane entry={open} />}
    />
  );
}

/** A suggestion as the host draws it, and every other kind as a place with two acts. */
function Pane({ entry }: { entry: QueueEntry }) {
  if (entry.kind === "suggestion") {
    return (
      <QuestionScreen
        port={PORT}
        id={entry.id}
        onAnswered={fn()}
        gone={<p className="p-6">It no longer waits.</p>}
        keyboard={false}
      />
    );
  }
  return (
    <ListDetailPane
      toolbar={
        <DecisionBar
          title={<span translate="no">{entry.line}</span>}
          keyboard={false}
          actions={[
            { id: "reject", label: "Reject", role: "refuse", shortcut: "r", onAct: fn() },
            { id: "approve", label: "Approve", role: "confirm", shortcut: "a", onAct: fn() },
          ]}
        />
      }
    >
      <PassageAt at={READ_AT} read={readKapiMart} />
    </ListDetailPane>
  );
}

/**
 * Review: everything that waits for a person's decision, in one list. The kinds
 * are filters over it, and the pane beside it reads the open item in its
 * document and holds the acts that decide it.
 */
const meta: Meta<typeof ReviewView> = {
  title: "Project screens/Review",
  parameters: { layout: "fullscreen" },
  component: ReviewView,
  tags: ["autodocs"],
  args: {
    entries: QUEUE_ENTRIES,
    counts: QUEUE_COUNTS,
    filter: {},
    selected: null,
    onFilter: fn(),
    onShowAll: fn(),
    onSelect: fn(),
    showProjects: true,
    keyboard: false,
  },
  render: (args) => <Queue {...args} />,
  decorators: [
    (Story) => (
      <div className="h-[760px] overflow-hidden rounded-lg border border-border bg-background">
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof ReviewView>;

const dark = { globals: { theme: "dark" } };

/** Every kind waits, over two projects. */
export const Many: Story = {
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.click(canvas.getByRole("button", { name: /^Suggestions/ }));
    await expect(canvas.getAllByRole("option")).toHaveLength(4);
    await expect(await canvas.findByText("Keep this as a rule?")).toBeInTheDocument();
  },
};

export const ManyDark: Story = { ...dark, name: "Many (dark)" };

/** Many of one kind that no document holds, opened from an address on one far down. */
export const ManyWithoutAPlace: Story = {
  args: {
    entries: NOTES.map((d) => ({
      id: d.id!,
      kind: "suggestion" as const,
      project: "p-shop",
      project_name: "KapiMart",
      line: d.sentence,
    })),
    counts: { kinds: [{ kind: "suggestion", waiting: NOTES.length }], languages: [] },
    filter: { kind: "suggestion" },
    selected: queueKey({ kind: "suggestion", project: "p-shop", id: "0nk27" }),
    showProjects: false,
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(
      await canvas.findByText("No document was named with this suggestion."),
    ).toBeInTheDocument();
    await expect(canvas.getAllByRole("option")[27]).toHaveAttribute("aria-selected", "true");
  },
};

/** One item, which opens by itself. */
export const One: Story = {
  args: {
    entries: [QUEUE_CHANGE],
    counts: { kinds: [{ kind: "change", waiting: 1 }], languages: [] },
    showProjects: false,
  },
};

/** A proposed change to the source whose text has changed since. */
export const OutOfDate: Story = {
  args: {
    entries: [{ ...QUEUE_SOURCE, outdated: "changed" }],
    counts: { kinds: [{ kind: "source", waiting: 1 }], languages: [] },
    showProjects: false,
  },
};

const NONE: Partial<ReviewViewProps> = { entries: [], counts: { kinds: [], languages: [] } };

/** Nothing waits, and the way on. */
export const Empty: Story = {
  args: {
    ...NONE,
    emptyAction: (
      <Button size="sm" variant="outline">
        Read what changed
      </Button>
    ),
  },
};

export const EmptyDark: Story = { ...dark, name: "Empty (dark)", args: Empty.args };

/** Nothing waits under a filter: the way back is the whole queue. */
export const EmptyUnderFilter: Story = {
  args: { entries: QUEUE_TRANSLATIONS, counts: QUEUE_COUNTS, filter: { kind: "source" } },
};

/** The address names a kind that the reader may not decide. */
export const KindNotAllowed: Story = {
  args: {
    entries: QUEUE_TRANSLATIONS,
    counts: { ...QUEUE_COUNTS, kinds: QUEUE_COUNTS.kinds.filter((k) => k.kind !== "change") },
    filter: { kind: "change" },
  },
};

export const KindNotAllowedDark: Story = {
  ...dark,
  name: "Kind not allowed (dark)",
  args: KindNotAllowed.args,
};

/** The reader put some items off, and narrowed the queue to one document. */
export const LeftForLater: Story = {
  args: {
    later: { count: 3, onShow: fn() },
    notice: "Approved.",
    scopes: [{ id: "document", what: "Document", label: "docs/tracking.md", onClear: fn() }],
  },
};

/** Lines, names and a path that run long, and a language written from the right. */
export const LongContent: Story = {
  args: {
    entries: [
      {
        ...QUEUE_CHANGE,
        own: true,
        line: "Write “order confirmation message”, not “purchase acknowledgement e-mail”, in every channel",
      },
      {
        ...QUEUE_TRANSLATIONS[0],
        locale: "ar",
        assignee: { id: "u-1", name: "Aleksandra Wiśniewska-Kowalczyk", me: false },
        line: "Track every parcel from one page, whichever carrier brings it and whatever country it leaves from.",
      },
    ],
    scopes: [
      {
        id: "document",
        what: "Document",
        label: "docs/guides/shipping/international/tracking-a-parcel-from-one-page.md",
        onClear: fn(),
      },
    ],
  },
};

/** The queue could not be read. */
export const NotRead: Story = {
  args: { entries: null, error: new Error("The server did not answer."), onRetry: fn() },
};
