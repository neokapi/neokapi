import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { ReadOnlyNotice } from "../../components/ReadOnlyNotice";

const meta: Meta<typeof ReadOnlyNotice> = {
  title: "Components/ReadOnlyNotice",
  component: ReadOnlyNotice,
  tags: ["autodocs"],
  parameters: { layout: "fullscreen" },
  args: { reason: "trial_ended", owner: true, onSubscribe: fn(), onOpenPeople: fn() },
};

export default meta;
type Story = StoryObj<typeof ReadOnlyNotice>;

export const TheOwner: Story = {};

export const TheOwnerOnBilling: Story = { args: { onSubscribe: undefined } };

export const AMember: Story = { args: { owner: false } };

export const AFailedPayment: Story = { args: { reason: "payment_failed" } };

export const TrialNotStarted: Story = { args: { reason: "trial_offered" } };

export const NoSubscription: Story = { args: { reason: "no_subscription" } };

/** The owner adds seats, or removes editors. */
export const TooManyEditors: Story = {
  args: { reason: "too_many_editors", editors: 4, seats: 1 },
};

export const TooManyEditorsForAMember: Story = {
  args: { reason: "too_many_editors", editors: 4, seats: 1, owner: false },
};
