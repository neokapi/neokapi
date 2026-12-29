import type { Meta, StoryObj } from "@storybook/react-vite";
import { DeleteWorkspaceDialog } from "../components/DeleteWorkspaceDialog";

const meta: Meta<typeof DeleteWorkspaceDialog> = {
  title: "Workspace/DeleteWorkspaceDialog",
  component: DeleteWorkspaceDialog,
  args: {
    open: true,
    pending: false,
    deletion: { name: "Acme", projects: 3, other_members: 4, subscribed: true },
    onConfirm: () => {},
    onClose: () => {},
  },
};
export default meta;
type Story = StoryObj<typeof DeleteWorkspaceDialog>;

export const WithSubscription: Story = {};

export const Empty: Story = {
  args: { deletion: { name: "Ada's workspace", projects: 0, other_members: 0, subscribed: false } },
};

export const Loading: Story = { args: { deletion: undefined } };

export const Failed: Story = {
  args: { error: new Error("The server could not be reached.") },
};
