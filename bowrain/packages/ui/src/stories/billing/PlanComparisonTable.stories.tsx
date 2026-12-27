import type { Meta, StoryObj } from "@storybook/react-vite";
import { PlanComparisonTable } from "../../components/billing/PlanComparisonTable";
import type { ComparisonFeature } from "../../components/billing/PlanComparisonTable";

const meta: Meta<typeof PlanComparisonTable> = {
  title: "Billing/PlanComparisonTable",
  component: PlanComparisonTable,
  tags: ["autodocs"],
};

export default meta;
type Story = StoryObj<typeof PlanComparisonTable>;

const features: ComparisonFeature[] = [
  {
    label: "Monthly AI credits",
    values: { free: "200K once", team: "3M for each editor", enterprise: "Custom" },
  },
  { label: "Editors", values: { free: "The owner", team: "Unlimited", enterprise: "Unlimited" } },
  { label: "Markets", values: { free: "2", team: "25", enterprise: "Unlimited" } },
  { label: "Brands", values: { free: "1", team: "3", enterprise: "Unlimited" } },
  { label: "Git connectors", values: { free: false, team: true, enterprise: true } },
  { label: "Custom connectors", values: { free: false, team: true, enterprise: true } },
  { label: "Your own AI key", values: { free: true, team: true, enterprise: true } },
  { label: "Single sign-on", values: { free: false, team: false, enterprise: true } },
];

export const Default: Story = { args: { features } };

export const EnterpriseRecommended: Story = { args: { features, recommendedPlan: "enterprise" } };
