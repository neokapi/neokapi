import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Button } from "../../components/ui/button";
import { StepList } from "../../components/ui/step-list";
import type { StepItem } from "../../components/ui/step-list";

/**
 * A task of a few steps, one line each, with one step open at a time. A line has
 * a title and at most one short fact. The next step is open, and its button is
 * the one main button.
 */
const meta: Meta<typeof StepList> = {
  title: "Patterns/StepList",
  component: StepList,
  parameters: { layout: "padded" },
  decorators: [
    (Story) => (
      <div className="max-w-md">
        <Story />
      </div>
    ),
  ],
};
export default meta;

type Story = StoryObj<typeof StepList>;

const STEPS: StepItem[] = [
  { id: "files", title: "Choose the files", state: "done", fact: "144 files" },
  {
    id: "terms",
    title: "Terms and rules",
    state: "next",
    fact: "14 to decide",
    children: <Button size="sm">Review terms and rules</Button>,
  },
  {
    id: "checks",
    title: "Failed checks",
    state: "open",
    fact: "28 to fix",
    children: (
      <Button size="sm" variant="outline">
        Open the failed checks
      </Button>
    ),
  },
  { id: "rest", title: "Approve the rest", state: "waiting", fact: "1,220 after step 2" },
];

export const Default: Story = { args: { steps: STEPS, progress: true } };

/** A step that was done and has changed since. */
export const AStepChanged: Story = {
  args: {
    steps: [{ ...STEPS[0], state: "attention", fact: "3 new files" }, ...STEPS.slice(1)],
    progress: true,
  },
};

export const AllDone: Story = {
  args: { steps: STEPS.map((s) => ({ ...s, state: "done", fact: undefined })), progress: true },
};

/** Long titles are cut off, and the facts stay whole. */
export const LongTitles: Story = {
  args: {
    steps: STEPS.map((s) => ({
      ...s,
      title: `${s.title} in every product, channel and language of the workspace`,
    })),
  },
};

/** When a step is done, the next one opens by itself. */
export const Moving: Story = {
  render: function Moving() {
    const [done, setDone] = useState(0);
    const titles = ["Connect a repository", "Choose the languages", "Invite your team"];
    return (
      <StepList
        progress
        steps={titles.map((title, i) => ({
          id: title,
          title,
          state: i < done ? "done" : i === done ? "next" : "open",
          children: (
            <Button size="sm" onClick={() => setDone(i + 1)}>
              Done
            </Button>
          ),
        }))}
      />
    );
  },
};
