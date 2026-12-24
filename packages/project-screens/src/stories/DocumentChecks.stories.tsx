import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { DocumentChecks } from "../DocumentChecks";
import type { ProjectScreensPort } from "../port";
import type { ReaderFile } from "../types";
import {
  DECIDE_VIEW,
  MAP_PENDING,
  READER_CLEAN,
  READER_NOT_CHECKED,
  READER_WITH_FIXES,
  READER_WITH_MANY,
  readKapiMart,
} from "./fixtures";

const over = (file: ReaderFile): ProjectScreensPort => ({
  overviewSummary: async () => MAP_PENDING,
  readerFile: async () => file,
  decideView: async () => DECIDE_VIEW,
  passage: readKapiMart,
});

/**
 * What stands beside a document: what the checks found in it, each finding
 * leading to its text, and the rules at its place.
 */
const meta: Meta<typeof DocumentChecks> = {
  title: "Project screens/Document checks",
  component: DocumentChecks,
  args: {
    port: over(READER_WITH_FIXES),
    path: "docs/billing.md",
    onPlace: fn(),
    navigate: fn(),
  },
  decorators: [
    (Story) => (
      <div className="w-72 p-4">
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof DocumentChecks>;

/** A reader who may not change the document. */
export const FindingsAndRules: Story = {};

/** Every fix of the document in one go. */
export const FixAll: Story = {
  args: { fixAll: { how: "write", send: async () => ({ status: "written", outdated: 4 }) } },
};

/** The same for a reader who suggests changes to somebody who may write them. */
export const SuggestAll: Story = {
  args: { fixAll: { how: "propose", send: async () => ({ status: "proposed" }) } },
};

export const ManyFindings: Story = { args: { port: over(READER_WITH_MANY) } };

export const NothingFound: Story = { args: { port: over(READER_CLEAN) } };

/** No voice is set, so no check ran. It reads as neither clean nor broken. */
export const NothingChecked: Story = { args: { port: over(READER_NOT_CHECKED) } };

/** Beside a translation, the findings are of the original. */
export const BesideATranslation: Story = { args: { translation: "nb" } };
