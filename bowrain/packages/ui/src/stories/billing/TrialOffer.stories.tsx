import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { TrialOffer } from "../../components/billing/TrialOffer";
import { plans, pro } from "./billingFixtures";

/** What the owner of a new workspace sees on Home until the trial starts. */
const meta: Meta<typeof TrialOffer> = {
  title: "Billing/TrialOffer",
  component: TrialOffer,
  tags: ["autodocs"],
  parameters: { layout: "fullscreen" },
  args: {
    plans,
    suggested: "team",
    onStart: fn(),
    onOtherPlan: fn(),
    now: new Date("2027-01-10T09:00:00Z"),
  },
};

export default meta;
type Story = StoryObj<typeof TrialOffer>;

export const Offer: Story = {};

/** A server that sells one plan, for one person. */
export const OnePlan: Story = { args: { plans: { ...plans, plans: [pro] } } };
