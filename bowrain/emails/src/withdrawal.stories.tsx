import type { Meta, StoryObj } from "@storybook/react-vite";
import { WithdrawalEmail } from "./withdrawal";
import { EmailPreview } from "./storybook-decorator";

const meta: Meta<typeof WithdrawalEmail> = {
  title: "Emails/Withdrawal",
  component: WithdrawalEmail,
  tags: ["autodocs"],
  parameters: { layout: "padded" },
  decorators: [
    (_, { args }) => (
      <EmailPreview>
        <WithdrawalEmail {...args} />
      </EmailPreview>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof WithdrawalEmail>;

const purchase = {
  workspaceName: "Acme Translations",
  boughtOn: "January 11, 2027",
  plan: "Team",
  credits: "1,000,000",
  withdrawnAt: "January 14, 2027, 09:30 UTC",
};

export const Trial: Story = { args: { ...purchase, kind: "trial", amount: "$0" } };

export const Plan: Story = { args: { ...purchase, kind: "plan", amount: "$61.25" } };

export const CreditPack: Story = { args: { ...purchase, kind: "credit_pack", amount: "$18.75" } };
