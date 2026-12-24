import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { Badge } from "../../components/ui/badge";
import { PlaceTabs } from "../../components/ui/place-tabs";

const meta: Meta<typeof PlaceTabs> = {
  title: "Navigation/PlaceTabs",
  component: PlaceTabs,
  tags: ["autodocs"],
  args: {
    label: "Review",
    active: "translations",
    onSelect: fn(),
    tabs: [
      { id: "translations", label: "Translations" },
      { id: "suggestions", label: "Suggestions" },
      { id: "changes", label: "Changes", count: 3 },
      { id: "voice-rules", label: "Voice rules" },
    ],
  },
  parameters: { layout: "fullscreen" },
};
export default meta;
type Story = StoryObj<typeof PlaceTabs>;

export const Default: Story = {};

export const One: Story = {
  args: { tabs: [{ id: "translations", label: "Translations" }] },
};

/** A count past two digits reads 99+. */
export const LargeCount: Story = {
  args: {
    tabs: [
      { id: "translations", label: "Translations", count: 1204 },
      { id: "changes", label: "Changes", count: 0 },
    ],
  },
};

/** The page covers the whole workspace while one project is picked. */
export const WithANote: Story = {
  args: {
    active: "changes",
    trailing: <Badge variant="secondary">Shared by all projects</Badge>,
  },
};

/** On a phone the row scrolls, starts at the open tab, and the note goes under it. */
export const Phone: Story = {
  args: { ...WithANote.args, active: "voice-rules" },
  decorators: [
    (Story) => (
      <div className="w-[320px] border">
        <Story />
      </div>
    ),
  ],
};
