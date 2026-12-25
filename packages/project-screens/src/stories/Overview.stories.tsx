import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { OverviewView } from "../OverviewView";
import { OverviewScreen } from "../screens";
import type { OverviewPort } from "../port";
import {
  MAP_ALL_KEPT,
  MAP_EMPTY,
  MAP_PARTLY_READ,
  MAP_PENDING,
  MAP_SOURCE_ONLY_UNCHECKED,
  MAP_SUGGESTED_ONLY,
  READER_WITH_FIXES,
  DECIDE_VIEW,
  readKapiMart,
} from "./fixtures";

/**
 * The Overview of a project as a preview shows it: four counts, the suggestions
 * and the files. A suggestion opens its question; a file opens as a document.
 */
const meta: Meta<typeof OverviewView> = {
  title: "Project screens/Overview",
  component: OverviewView,
  tags: ["autodocs"],
  args: {
    projectName: "Fernwell",
    summary: MAP_PENDING,
    navigate: fn(),
  },
  parameters: { layout: "fullscreen" },
};

export default meta;
type Story = StoryObj<typeof OverviewView>;

/** An assistant suggested names, words and a way of writing; one disagreement waits. */
export const SuggestionsPending: Story = {};

/** Suggestions and no disagreement: the Decide button carries the count alone. */
export const SuggestionsOnly: Story = { args: { summary: MAP_SUGGESTED_ONLY } };

/** kapi read fewer files than the project has, so the line under the title names how many. */
export const PartlyRead: Story = { args: { summary: MAP_PARTLY_READ } };

/** A new project whose collections match no file yet. */
export const Empty: Story = { args: { projectName: "Untitled", summary: MAP_EMPTY } };

/** Every suggestion kept: the rules hold and no file has a finding. */
export const AllKept: Story = { args: { summary: MAP_ALL_KEPT } };

/** A source-only project not checked yet. */
export const NotCheckedYet: Story = { args: { summary: MAP_SOURCE_ONLY_UNCHECKED } };

/** A first project: its steps, with what each has left, above the suggestions. */
export const FirstSteps: Story = {
  args: {
    summary: {
      ...MAP_PENDING,
      steps: [
        { id: "decide", done: false, count: MAP_PENDING.awaiting },
        { id: "check", done: true },
        { id: "fix", done: false, count: 2 },
        { id: "connect", done: true },
        { id: "share", done: false },
      ],
    },
  },
};

/** A port with the reads alone: no check action, and nothing the host does not open. */
const READ_ONLY: OverviewPort = {
  overviewSummary: async () => MAP_PENDING,
  readerFile: async () => READER_WITH_FIXES,
  decideView: async () => DECIDE_VIEW,
  passage: readKapiMart,
};

/** A read-only preview: drawn through a port with no actions, opening only a document. */
export const ReadOnly: StoryObj<typeof OverviewScreen> = {
  render: () => (
    <OverviewScreen
      port={READ_ONLY}
      projectName="Fernwell"
      navigate={fn()}
      canNavigate={(target) => target.kind === "reader"}
    />
  ),
};
