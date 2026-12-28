import type { Meta, StoryObj } from "@storybook/react-vite";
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

export const GithubSetup: Story = { args: { path: "/github/setup?installation_id=1" } };

export const Welcome: Story = { args: { path: "/welcome" } };

export const ConfirmEmail: Story = { args: { path: "/account/confirm-email?token=a-token" } };

export const Pricing: Story = { args: { path: "/pricing" } };

export const NoWorkspace: Story = { args: { path: "/", api: { listWorkspaces: async () => [] } } };
