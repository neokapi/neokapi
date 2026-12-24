import type { Meta, StoryObj } from "@storybook/react-vite";
import type { Decorator } from "@storybook/react";
import { FindingsDiff } from "./FindingsDiff";
import { withContextHub } from "../../stories/voiceHubFixtures";

const pad: Decorator = (Story) => (
  <div style={{ maxWidth: 720, padding: 24 }}>
    <Story />
  </div>
);

const meta: Meta<typeof FindingsDiff> = {
  title: "Context/Changes/FindingsDiff",
  component: FindingsDiff,
  tags: ["autodocs"],
  decorators: [withContextHub, pad],
  args: {
    changesetId: "cs-1",
    projectId: "p-web",
    stream: "main",
    projectName: "Marketing Website",
  },
};

export default meta;
type Story = StoryObj<typeof FindingsDiff>;

/** The mock adapter answers with one raised and one cleared finding. */
export const Default: Story = {};
