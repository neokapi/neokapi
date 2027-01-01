import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, screen } from "storybook/test";
import { InviteManager } from "../../components/InviteManager";
import { ApiProvider } from "../../context/ApiContext";
import { ApiError } from "../../errors";
import { createMockAdapter } from "../mock-adapter";
import { withProviders } from "../decorators";
import { sampleWorkspace, viewerWorkspace } from "./fixtures";

const meta: Meta<typeof InviteManager> = {
  title: "Workspace/Access/InviteManager",
  component: InviteManager,
  tags: ["autodocs"],
  decorators: [
    withProviders,
    (Story) => (
      <div style={{ maxWidth: 800, padding: 24 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof InviteManager>;

/** Owner view with full access. */
export const OwnerView: Story = {
  args: { workspace: sampleWorkspace },
};

/** A server that sends no emails: the invitation is a link to copy. */
export const ServerSendsNoEmails: Story = {
  args: { workspace: sampleWorkspace, sendsEmail: false },
};

const full = {
  error: "Pro is for one person.",
  code: "member_limit",
  plan: "Pro",
  max_members: 1,
  members: 1,
};

/** The plan has no room for another person. The owner can change it on Billing. */
export const PlanIsFull: Story = {
  args: { workspace: sampleWorkspace, onOpenBilling: fn() },
  decorators: [
    (Story) => (
      <ApiProvider
        adapter={{
          ...createMockAdapter(),
          createInvite: async () => {
            throw new ApiError({
              message: full.error,
              status: 409,
              body: full,
              bodyText: JSON.stringify(full),
            });
          },
        }}
      >
        <Story />
      </ApiProvider>
    ),
  ],
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByTestId("invite-open-dialog-btn"));
    await userEvent.type(await screen.findByTestId("invite-email-input"), "mika@acme.example");
    await userEvent.click(screen.getByTestId("invite-submit-btn"));
    await screen.findByRole("button", { name: "Open Billing" });
  },
};

/** Viewer — component returns null since role is not owner/admin. */
export const ViewerHidden: Story = {
  args: { workspace: viewerWorkspace },
};
