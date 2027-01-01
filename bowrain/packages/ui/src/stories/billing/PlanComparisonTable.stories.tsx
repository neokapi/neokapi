import type { Meta, StoryObj } from "@storybook/react-vite";
import { PlanComparisonTable } from "../../components/billing/PlanComparisonTable";
import type { ComparisonFeature } from "../../components/billing/PlanComparisonTable";
import { plans } from "./billingFixtures";

const meta: Meta<typeof PlanComparisonTable> = {
  title: "Billing/PlanComparisonTable",
  component: PlanComparisonTable,
  tags: ["autodocs"],
  args: { plans: plans.plans },
};

export default meta;
type Story = StoryObj<typeof PlanComparisonTable>;

const features: ComparisonFeature[] = [
  {
    label: "Price",
    values: { pro: "$9 a month", team: "$49 a month", enterprise: "Agreed with you" },
  },
  {
    label: "AI credits",
    values: { pro: "300K each month", team: "2M each month", enterprise: "Agreed with you" },
  },
  { label: "Members", values: { pro: "1", team: "Unlimited", enterprise: "Unlimited" } },
  { label: "Markets", values: { pro: "25", team: "25", enterprise: "Unlimited" } },
  { label: "Brands", values: { pro: "3", team: "3", enterprise: "Unlimited" } },
  { label: "Git connectors", values: { pro: true, team: true, enterprise: true } },
  { label: "Single sign-on", values: { pro: false, team: false, enterprise: true } },
];

export const Default: Story = { args: { features, recommendedPlan: "team" } };

export const EnterpriseRecommended: Story = { args: { features, recommendedPlan: "enterprise" } };
