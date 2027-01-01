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

const team = {
  plan: "team" as const,
  name: "Team",
  price: "$49",
  period: "a month for each workspace",
  credits: "2M AI credits each month, shared by the workspace",
  features: [
    { label: "Everyone included", included: true },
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
  credits: "Additional AI credits",
  ctaLabel: "Contact sales",
  features: [
    { label: "Everything in Team", included: true },
    { label: "Single sign-on", included: true },
    { label: "Dedicated support", included: true },
  ],
};

export const TeamRecommended: Story = {
  args: { ...team, description: "Plus VAT where it applies", recommended: true },
};

export const Enterprise: Story = {
  args: { ...enterprise, description: "For large organizations" },
};

export const CurrentPlan: Story = { args: { ...team, current: true } };

export const AllPlans: Story = {
  render: () => (
    <div style={{ display: "grid", gridTemplateColumns: "repeat(2, 1fr)", gap: 16, maxWidth: 640 }}>
      <PlanCard {...team} recommended />
      <PlanCard {...enterprise} />
    </div>
  ),
};
