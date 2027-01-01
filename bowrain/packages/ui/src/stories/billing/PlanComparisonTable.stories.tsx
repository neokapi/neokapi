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
    label: "Price",
    values: { team: "$49 a month for each workspace", enterprise: "Agreed with you" },
  },
  { label: "AI credits", values: { team: "2M each month", enterprise: "Agreed with you" } },
  { label: "Members", values: { team: "Unlimited", enterprise: "Unlimited" } },
  { label: "Markets", values: { team: "25", enterprise: "Unlimited" } },
  { label: "Brands", values: { team: "3", enterprise: "Unlimited" } },
  { label: "Git connectors", values: { team: true, enterprise: true } },
  { label: "Custom connectors", values: { team: true, enterprise: true } },
  { label: "Your own AI key", values: { team: true, enterprise: true } },
  { label: "Single sign-on", values: { team: false, enterprise: true } },
];

export const Default: Story = { args: { features } };

export const EnterpriseRecommended: Story = { args: { features, recommendedPlan: "enterprise" } };
