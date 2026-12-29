import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, within } from "storybook/test";
import { DecideView } from "../DecideView";
import { KeptRulesView } from "../KeptRulesView";
import { DecideScreen } from "../screens";
import type { ProjectScreensPort } from "../port";
import {
  ASSIGNED_VIEW,
  DECIDE_MEMBERS,
  DECIDE_IDS,
  DECIDE_VIEW,
  EMPTY_DECIDE_VIEW,
  FORMS_VIEW,
  KEPT_RULES,
  LONG_VIEW,
  MANY_KEPT_RULES,
  NAME_VIEW,
  PROPOSED_VIEW,
  WORD_VIEW,
  MAP_PENDING,
  READER_WITH_FIXES,
  SEVERAL_VIEW,
  UNCOUNTED_VIEW,
  VOICE_REFUSED_VIEW,
  VOICE_VIEW,
  readKapiMart,
} from "./fixtures";

/**
 * Decide: each suggestion waiting for a person as one question. The list on
 * the left holds one row per suggestion; the pane on the right asks the
 * question `kapi rules` asks, with the evidence as its options, what keeping
 * the picked one does, Keep, Not a rule and Later, and each text a check then
 * reports, read in its document.
 */
const meta: Meta<typeof DecideView> = {
  title: "Project screens/Rules",
  component: DecideView,
  tags: ["autodocs"],
  args: {
    view: DECIDE_VIEW,
    passage: readKapiMart,
    keyboard: false,
    onAnswer: fn(async () => undefined),
    navigate: fn(),
  },
  decorators: [
    (Story) => (
      <div className="h-[760px] overflow-hidden rounded-lg border border-border bg-background">
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof DecideView>;

const dark = { globals: { theme: "dark" } };

/** KapiMart with four questions: a disagreement, a name, a word and a note. */
export const ManyQuestions: Story = {};

export const ManyQuestionsDark: Story = { ...dark, name: "Many questions (dark)" };

/** A name with its forms: which one do your files use, the most used first, and Other…. */
export const NameWithForms: Story = {
  args: { view: NAME_VIEW },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(canvas.getByText("Which spelling should the project use?")).toBeInTheDocument();
    const options = canvas.getAllByRole("radio");
    await expect(options).toHaveLength(3);
    await userEvent.click(options[1]);
    await expect(canvasElement.querySelector("[data-slot='decide-consequence']")).toHaveTextContent(
      'If you keep "Quick cast"',
    );
    // The first text the picked form would change is read where it stands.
    await expect(canvas.getByText("1 of the first 10, 13 in all")).toBeInTheDocument();
    await expect(
      await canvas.findByText(/puts your products beside your stream/),
    ).toBeInTheDocument();
  },
};

export const NameWithFormsDark: Story = {
  ...dark,
  name: "Name with forms (dark)",
  args: { view: NAME_VIEW },
};

/** A yes-or-no rule: keep this as a rule, and what keeping it does. */
export const YesOrNoRule: Story = {
  args: { view: WORD_VIEW },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(canvas.getByText("Keep this as a rule?")).toBeInTheDocument();
    await expect(canvas.queryAllByRole("radio")).toHaveLength(0);
  },
};

export const YesOrNoRuleDark: Story = {
  ...dark,
  name: "Yes-or-no rule (dark)",
  args: { view: WORD_VIEW },
};

/** The other forms of the words a rule avoids. A keep adds the ones that are shown. */
export const OtherForms: Story = {
  args: { view: FORMS_VIEW },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(canvas.getByText("plans → packages")).toBeInTheDocument();
    await userEvent.click(canvas.getByRole("button", { name: "Leave out tiers" }));
    await expect(canvas.queryByText("tiers → packages")).toBeNull();
    await userEvent.click(canvas.getByRole("button", { name: "Undo" }));
    await expect(canvas.getByText("tiers → packages")).toBeInTheDocument();
  },
};

export const OtherFormsDark: Story = {
  ...dark,
  name: "Other forms (dark)",
  args: { view: FORMS_VIEW },
};

/** A note, which no check reads: the text it was written about. */
export const Note: Story = {
  args: { view: DECIDE_VIEW, defaultSelected: `suggested:${DECIDE_IDS.tone}` },
};

/** An edit of a voice: each field as the voice reads now and as the change leaves it. */
export const VoiceEdit: Story = {
  args: { view: VOICE_VIEW },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(canvas.getByRole("button", { name: /^Accept/ })).toBeEnabled();
    await expect(canvas.getByRole("button", { name: /^Leave it as it is/ })).toBeEnabled();
  },
};

export const VoiceEditDark: Story = {
  ...dark,
  name: "Voice edit (dark)",
  args: { view: VOICE_VIEW },
};

/** An edit of a voice nobody can accept, with why. */
export const VoiceEditRefused: Story = { args: { view: VOICE_REFUSED_VIEW } };

/** The document says the sentence more than once, so no place is shown. */
export const PlaceNotKnown: Story = { args: { view: SEVERAL_VIEW } };

/** Two assistants disagree: each side with its own uses and what keeping it does. */
export const Disagreement: Story = {
  args: { view: DECIDE_VIEW, defaultSelected: `conflict:${DECIDE_IDS.store}` },
};

const COUNTING = { view: null, status: "reading" as const };

/** The question and its document are there while the texts it changes are counted. */
export const Counting: Story = {
  args: {
    view: UNCOUNTED_VIEW,
    counts: COUNTING,
    defaultSelected: `suggested:${DECIDE_IDS.quickcast}`,
  },
};

/** While it is counted, a disagreement is kept once a side is picked. */
export const CountingDisagreement: Story = {
  args: {
    view: UNCOUNTED_VIEW,
    counts: COUNTING,
    defaultSelected: `conflict:${DECIDE_IDS.store}`,
  },
};

/** The count did not come. The question can be decided without it. */
export const CouldNotCount: Story = {
  args: {
    view: UNCOUNTED_VIEW,
    counts: { view: null, status: "failed", again: fn() },
    defaultSelected: `conflict:${DECIDE_IDS.store}`,
  },
};

/** Nothing waits: the rules count and the way back to the Overview. */
export const NothingToDecide: Story = {
  args: { view: EMPTY_DECIDE_VIEW },
  play: async ({ canvasElement, args }) => {
    const canvas = within(canvasElement);
    await expect(canvas.getByText("Nothing to decide.")).toBeInTheDocument();
    await userEvent.click(canvas.getByRole("button", { name: "Open the Overview" }));
    await expect(args.navigate).toHaveBeenCalledWith({ kind: "overview" });
  },
};

export const NothingToDecideDark: Story = {
  ...dark,
  name: "Nothing to decide (dark)",
  args: { view: EMPTY_DECIDE_VIEW },
};

/** Forms, a quote and a path that run long. */
export const LongContent: Story = { args: { view: LONG_VIEW } };

/** Rules teammates already kept, whose keeps wait for approval. */
export const Proposed: Story = {
  args: { view: PROPOSED_VIEW },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(canvas.getByText("Proposed by")).toBeInTheDocument();
    await expect(canvas.getByText("Mira Holt")).toBeInTheDocument();
  },
};

/** A host that assigns questions: who holds each, the picker, and Assigned to me. */
export const Assigned: Story = {
  args: {
    view: ASSIGNED_VIEW,
    members: DECIDE_MEMBERS,
    onAssign: fn(async () => undefined),
    defaultSelected: `suggested:${DECIDE_IDS.business}`,
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(canvas.getByRole("combobox", { name: "Assigned to" })).toHaveTextContent(
      "Mira Holt",
    );
    await userEvent.click(canvas.getByRole("button", { name: /Assigned to me/ }));
    await expect(canvasElement.querySelectorAll("[data-slot='decide-item']")).toHaveLength(1);
  },
};

export const AssignedDark: Story = {
  ...dark,
  name: "Assigned (dark)",
  args: { ...Assigned.args },
};

/** Opened on the questions assigned to the reader. */
export const AssignedToMe: Story = {
  args: { ...Assigned.args, defaultSelected: undefined, defaultAssignedToMe: true },
};

/** A port with the reads alone. */
const READ_ONLY: ProjectScreensPort = {
  readerFile: async () => READER_WITH_FIXES,
  decideView: async () => DECIDE_VIEW,
  passage: readKapiMart,
};

/** A read-only preview: each question and its evidence, and no Keep, Not a rule or Later. */
export const ReadOnly: StoryObj<typeof DecideScreen> = {
  render: () => (
    <DecideScreen port={READ_ONLY} keyboard={false} navigate={fn()} canNavigate={() => false} />
  ),
};

/** Kept by: each rule in force with who kept it, the day and where it holds. */
export const KeptBy: StoryObj<typeof KeptRulesView> = {
  render: () => (
    <div className="p-6">
      <KeptRulesView rules={KEPT_RULES} />
    </div>
  ),
};

export const KeptByDark: StoryObj<typeof KeptRulesView> = {
  ...dark,
  name: "Kept by (dark)",
  render: KeptBy.render,
};

/** Kept by with nothing kept. */
export const KeptByEmpty: StoryObj<typeof KeptRulesView> = {
  render: () => (
    <div className="p-6">
      <KeptRulesView rules={[]} />
    </div>
  ),
};

/** Kept by with more rules than fit one list: a heading per kind, each the newest first. */
export const KeptByGrouped: StoryObj<typeof KeptRulesView> = {
  render: () => (
    <div className="p-6">
      <KeptRulesView rules={MANY_KEPT_RULES} />
    </div>
  ),
};

export const KeptByGroupedDark: StoryObj<typeof KeptRulesView> = {
  ...dark,
  name: "Kept by, grouped (dark)",
  render: KeptByGrouped.render,
};
