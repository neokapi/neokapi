import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, within } from "storybook/test";
import { UserDetails } from "./UserDetails";
import { sampleUserDetail } from "../ctrl-fixtures";

const meta: Meta<typeof UserDetails> = {
  title: "Ctrl/UserDetails",
  component: UserDetails,
  parameters: { layout: "padded" },
  args: { detail: sampleUserDetail, onInternalAccountChange: fn() },
  decorators: [
    (Story) => (
      <div className="w-full max-w-4xl">
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof UserDetails>;

export const Default: Story = {
  play: async ({ args, canvasElement }) => {
    await userEvent.click(within(canvasElement).getByRole("switch"));
    await expect(args.onInternalAccountChange).toHaveBeenCalledWith(true);
  },
};

export const InternalAccount: Story = {
  args: {
    detail: { ...sampleUserDetail, user: { ...sampleUserDetail.user, internal_account: true } },
  },
  play: async ({ args, canvasElement }) => {
    const mark = within(canvasElement).getByRole("switch", { name: "Internal or test account" });
    await expect(mark).toBeChecked();
    await userEvent.click(mark);
    await expect(args.onInternalAccountChange).toHaveBeenCalledWith(false);
  },
};

export const NotSaved: Story = {
  args: { error: "The mark was not saved. Try again." },
};

export const NoWorkspaces: Story = {
  args: { detail: { ...sampleUserDetail, workspaces: null } },
};
