import type { Meta, StoryObj } from "@storybook/react-vite";
import type { Decorator } from "@storybook/react";
import { fn } from "storybook/test";
import { ChangesView } from "./ChangesView";
import { withContextHub, voiceHubOverrides } from "../../stories/voiceHubFixtures";
import { createProvidersDecorator } from "../../stories/decorators";

const pad: Decorator = (Story) => (
  <div style={{ padding: 24 }}>
    <Story />
  </div>
);

const meta: Meta<typeof ChangesView> = {
  title: "Context/Changes/ChangesView",
  component: ChangesView,
  tags: ["autodocs"],
  parameters: { layout: "fullscreen" },
  args: { onOpenChangeset: fn() },
};

export default meta;
type Story = StoryObj<typeof ChangesView>;

/** Change-sets grouped by lifecycle status. */
export const Default: Story = {
  decorators: [withContextHub, pad],
};

/** A workspace with no change-set. */
export const Empty: Story = {
  decorators: [
    createProvidersDecorator(undefined, { ...voiceHubOverrides, listChangesets: async () => [] }),
    pad,
  ],
};
