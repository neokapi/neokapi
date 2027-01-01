import type { Meta, StoryObj } from "@storybook/react-vite";
import { offered, trialPreview } from "@neokapi/ui/stories/billing/billingFixtures";
import { AppPage, drawPage } from "../../stories/AppPage";

const meta: Meta<typeof AppPage> = {
  title: "Pages/Settings",
  component: AppPage,
  render: drawPage,
  parameters: { layout: "fullscreen" },
};
export default meta;
type Story = StoryObj<typeof AppPage>;

export const Workspace: Story = { args: { path: "/acme/settings" } };

export const Project: Story = { args: { path: "/acme/settings?project=help" } };

export const Archived: Story = { args: { path: "/acme/settings/archived" } };

export const People: Story = { args: { path: "/acme/settings/people" } };

export const Roles: Story = { args: { path: "/acme/settings/people/roles" } };

export const Governance: Story = { args: { path: "/acme/settings/people/governance" } };

export const AuditLog: Story = { args: { path: "/acme/settings/people/audit-log" } };

export const Connections: Story = { args: { path: "/acme/settings/connections" } };

export const Assistant: Story = { args: { path: "/acme/settings/connections/assistant" } };

export const Billing: Story = { args: { path: "/acme/settings/billing" } };

export const StartTrial: Story = {
  args: {
    path: "/acme/settings/billing/pay?seats=1",
    api: {
      billingGetOverview: async () => offered(),
      billingPreviewChange: async (_ws, choice) => trialPreview(choice),
    },
  },
};

export const BuyCredits: Story = { args: { path: "/acme/settings/billing/pay" } };

export const Automations: Story = { args: { path: "/acme/settings/automations?project=help" } };

export const Account: Story = { args: { path: "/acme/user-settings" } };

export const AccountEmailCode: Story = {
  args: {
    path: "/acme/user-settings",
    api: {
      getEmailChange: async () => ({
        available: true,
        pending: {
          new_email: "dana@new.example",
          proof: "code",
          expires_at: "2027-01-04T10:00:00Z",
        },
      }),
    },
  },
};

/** The owner sees the days left of the trial in the top bar. */
export const InATrial: Story = {
  args: {
    path: "/acme/settings/people",
    api: {
      getWorkspacePermissions: async () => ({
        permissions: [],
        languages: [],
        suggests_voices: false,
        plan_notice: { trial_ends_at: new Date(Date.now() + 8.5 * 86_400_000).toISOString() },
      }),
    },
  },
};
