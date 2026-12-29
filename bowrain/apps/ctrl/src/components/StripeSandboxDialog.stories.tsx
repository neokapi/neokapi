import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { StripeSandboxDialog } from "./StripeSandboxDialog";

const meta: Meta<typeof StripeSandboxDialog> = {
  title: "Ctrl/StripeSandboxDialog",
  component: StripeSandboxDialog,
  parameters: { layout: "fullscreen" },
  args: { open: true, onOpenChange: fn(), workspaceId: "ws_acme", sandbox: false },
};

export default meta;
type Story = StoryObj<typeof StripeSandboxDialog>;

export const Start: Story = {};

export const End: Story = { args: { sandbox: true } };
