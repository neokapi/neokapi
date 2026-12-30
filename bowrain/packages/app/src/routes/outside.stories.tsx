import type { Meta, StoryObj } from "@storybook/react-vite";
import type { AccountDeletion } from "@neokapi/ui";
import { AppPage, drawPage } from "../stories/AppPage";

const meta: Meta<typeof AppPage> = {
  title: "Pages/Before a workspace",
  component: AppPage,
  render: drawPage,
  parameters: { layout: "fullscreen" },
};
export default meta;
type Story = StoryObj<typeof AppPage>;

export const Join: Story = { args: { path: "/join/a-code" } };

export const Claim: Story = { args: { path: "/claim/a-token" } };

export const DeviceVerify: Story = { args: { path: "/device/verify?user_code=ABCD-EFGH" } };

export const DeviceAuthorized: Story = { args: { path: "/device/authorized" } };

export const GithubSetup: Story = {
  args: {
    path: "/github/setup?installation_id=1",
    api: {
      listInstallationRepos: async () => [
        { full_name: "acme/website", default_branch: "main", private: false },
      ],
      detectInstallationRepo: async () => ({
        monorepo_markers: [],
        signals: [{ id: "locale-dir", label: "locale catalogs", dir: "src/locales", files: 2 }],
        proposed_patterns: "src/locales/**/*.json",
        match_count: 2,
        match_preview: ["src/locales/en.json", "src/locales/fr.json"],
        truncated: false,
      }),
    },
  },
};

export const Welcome: Story = { args: { path: "/welcome" } };

/** Somebody who came with an invitation, or whose account is older than the terms. */
export const AcceptTerms: Story = {
  args: {
    path: "/acme",
    api: {
      getCurrentUser: async () => ({
        id: "u-1",
        email: "dana@example.com",
        avatar_url: "",
        onboarded_at: "2026-06-01T00:00:00Z",
        terms: {
          url: "https://example.com/terms",
          privacy_url: "https://example.com/privacy",
          version: "2 June 2026",
          accepted: false,
        },
      }),
    },
  },
};

export const ConfirmEmail: Story = { args: { path: "/account/confirm-email?token=a-token" } };

const workspaces = {
  own: {
    id: "w-1",
    slug: "dana",
    name: "Dana",
    fate: "deleted",
    other_members: 0,
    subscribed: true,
    api_token: false,
  },
  shared: {
    id: "w-2",
    slug: "acme",
    name: "Acme",
    fate: "left",
    other_members: 4,
    subscribed: false,
    api_token: true,
  },
  owned: {
    id: "w-3",
    slug: "fernwell",
    name: "Fernwell",
    fate: "blocks",
    other_members: 2,
    subscribed: false,
    api_token: false,
  },
} as const;

const deletionOf = (...list: AccountDeletion["workspaces"]) => ({
  getAccountDeletion: async () => ({
    email: "dana@example.com",
    workspaces: list,
    sign_in_stays: false,
  }),
});

export const DeleteAccount: Story = {
  args: { path: "/account/delete", api: deletionOf(workspaces.own, workspaces.shared) },
};

export const DeleteAccountBlocked: Story = {
  args: { path: "/account/delete", api: deletionOf(workspaces.owned, workspaces.shared) },
};

export const DeleteAccountFailed: Story = {
  args: { path: "/account/delete?problem=failed", api: deletionOf() },
};

export const AccountDeleted: Story = { args: { path: "/account/deleted" } };

export const SessionEnded: Story = {
  args: { path: "/account/session-ended?return=%2Facme%2Fuser-settings" },
};

export const Pricing: Story = { args: { path: "/pricing" } };

export const NoWorkspace: Story = { args: { path: "/", api: { listWorkspaces: async () => [] } } };
