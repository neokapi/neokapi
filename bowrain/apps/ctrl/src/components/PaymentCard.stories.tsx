import type { Meta, StoryObj } from "@storybook/react-vite";
import { PaymentSwitch } from "./PaymentCard";

const meta: Meta<typeof PaymentSwitch> = {
  title: "Ctrl/Payment switch",
  component: PaymentSwitch,
  args: {
    state: { open: false, trials: 12, trial_days: 14, test_mode: false },
    onChange: (_open, done) => done(),
  },
};

export default meta;
type Story = StoryObj<typeof PaymentSwitch>;

export const Closed: Story = {};

export const NotReady: Story = {
  args: {
    state: {
      open: false,
      trials: 12,
      trial_days: 14,
      test_mode: false,
      not_ready: "the server has no Stripe key",
    },
  },
};

export const TestMode: Story = {
  args: { state: { open: false, trials: 12, trial_days: 14, test_mode: true } },
};

export const Open: Story = {
  args: {
    state: {
      open: true,
      opened_at: "2027-01-04T09:00:00Z",
      trials: 3,
      trial_days: 14,
      test_mode: false,
    },
  },
};
