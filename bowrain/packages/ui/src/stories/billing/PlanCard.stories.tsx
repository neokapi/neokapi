import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { PlanCard } from "../../components/billing/PlanCard";

const meta: Meta<typeof PlanCard> = {
  title: "Billing/PlanCard",
  component: PlanCard,
  tags: ["autodocs"],
  args: { onSelect: fn() },
};

export default meta;
type Story = StoryObj<typeof PlanCard>;

const free = {
  plan: "free" as const,
  name: "Free",
  price: "$0",
  credits: "200K trial credits, once for each account",
  features: [
    { label: "One editor, the owner", included: true },
    { label: "Your own AI key", included: true },
    { label: "Git connectors", included: false },
  ],
};

const team = {
  plan: "team" as const,
  name: "Team",
  price: "$20",
  period: "editor/mo",
  credits: "3M credits a month for each editor",
  features: [
    { label: "25 markets", included: true },
    { label: "3 brands", included: true },
    { label: "Git and custom connectors", included: true },
    { label: "Single sign-on", included: false },
  ],
};

const enterprise = {
  plan: "enterprise" as const,
  name: "Enterprise",
  price: "Custom",
  credits: "Custom credits",
  ctaLabel: "Contact sales",
  features: [
    { label: "Everything in Team", included: true },
    { label: "Single sign-on", included: true },
    { label: "Dedicated support", included: true },
  ],
};

export const Free: Story = {
  args: { ...free, description: "For one person who sets the voice and the terms" },
};

export const TeamRecommended: Story = {
  args: { ...team, description: "For teams with one editor or more", recommended: true },
};

export const Enterprise: Story = {
  args: { ...enterprise, description: "For large organizations" },
};

export const CurrentPlan: Story = { args: { ...team, current: true } };

export const AllPlans: Story = {
  render: () => (
    <div style={{ display: "grid", gridTemplateColumns: "repeat(3, 1fr)", gap: 16, maxWidth: 900 }}>
      <PlanCard {...free} />
      <PlanCard {...team} recommended />
      <PlanCard {...enterprise} />
    </div>
  ),
};
