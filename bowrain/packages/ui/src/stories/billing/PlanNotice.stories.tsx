import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { PlanNotice } from "../../components/billing/PlanNotice";

const meta: Meta<typeof PlanNotice> = {
  title: "Billing/PlanNotice",
  component: PlanNotice,
  tags: ["autodocs"],
  args: { onOpen: fn() },
};

export default meta;
type Story = StoryObj<typeof PlanNotice>;

const inDays = (days: number) => new Date(Date.now() + days * 86_400_000).toISOString();

export const Trial: Story = { args: { notice: { trial_ends_at: inDays(9) } } };

export const LastDay: Story = { args: { notice: { trial_ends_at: inDays(0.5) } } };

export const PaymentFailed: Story = { args: { notice: { payment_failed: true } } };
