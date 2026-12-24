import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { ProposeSourceChangeDialog } from "../../components/review/ProposeSourceChangeDialog";
import { withProviders } from "../decorators";
import { waitingBlock } from "../reviewFixtures";

const meta: Meta<typeof ProposeSourceChangeDialog> = {
  title: "Review/ProposeSourceChangeDialog",
  component: ProposeSourceChangeDialog,
  decorators: [withProviders],
  args: {
    open: true,
    onOpenChange: fn(),
    projectId: "proj-1",
    block: waitingBlock({
      source: "Colour picker",
      source_runs: [
        { text: "Colour " },
        { pcOpen: { id: "1", type: "fmt:bold", data: "<b>", equiv: "" } },
        { text: "picker" },
        { pcClose: { id: "1", type: "fmt:bold", data: "</b>", equiv: "" } },
      ],
    }),
    itemName: "ui.json",
    sourceLocale: "en-US",
    foundInLocale: "fr-FR",
    localeCount: 3,
    onDone: fn(),
  },
};
export default meta;
type Story = StoryObj<typeof ProposeSourceChangeDialog>;

/** The back-to-source lane: propose a source fix while reviewing a target. */
export const Default: Story = {};

/** Proposing for a project with a single target locale. */
export const SingleLocale: Story = {
  args: { localeCount: 1 },
};
