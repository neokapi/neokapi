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

const pro = {
  name: "Pro",
  price: "$9",
  period: "a month plus VAT",
  credits: "300K AI credits each month",
  features: [
    { label: "1 person", included: true },
    { label: "25 markets", included: true },
    { label: "3 brands", included: true },
    { label: "Git and custom connectors", included: true },
    { label: "Single sign-on", included: false },
  ],
};

const team = {
  name: "Team",
  price: "$49",
  period: "a month plus VAT",
  credits: "2M AI credits each month",
  features: [
    { label: "Everyone included", included: true },
    { label: "25 markets", included: true },
    { label: "3 brands", included: true },
    { label: "Git and custom connectors", included: true },
    { label: "Single sign-on", included: false },
  ],
};

const enterprise = {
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

export const Pro: Story = { args: { ...pro, description: "For one person" } };

export const TeamRecommended: Story = {
  args: { ...team, description: "For everyone in a workspace", recommended: true },
};

export const Enterprise: Story = {
  args: { ...enterprise, description: "For large organizations" },
};

export const CurrentPlan: Story = { args: { ...team, current: true } };

export const AllPlans: Story = {
  render: () => (
    <div style={{ display: "grid", gridTemplateColumns: "repeat(3, 1fr)", gap: 16, maxWidth: 960 }}>
      <PlanCard {...pro} />
      <PlanCard {...team} recommended />
      <PlanCard {...enterprise} />
    </div>
  ),
};
