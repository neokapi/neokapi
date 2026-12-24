import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { EmailSwitches } from "../../components/EmailSwitches";

const channels = { web: true, email: true, push: true, desktop: true };

const meta: Meta<typeof EmailSwitches> = {
  title: "Components/EmailSwitches",
  component: EmailSwitches,
  tags: ["autodocs"],
  args: { onChange: fn() },
  decorators: [
    (Story) => (
      <div style={{ padding: 24, maxWidth: 720 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof EmailSwitches>;

export const Default: Story = {
  args: {
    preferences: [
      { category: "task", channels, sends_email: true },
      { category: "quality", channels: { ...channels, email: false }, sends_email: true },
      { category: "automation", channels, sends_email: true },
      { category: "review", channels, sends_email: false },
    ],
  },
};
