import type { Meta, StoryObj } from "@storybook/react-vite";
import { ShipReadiness } from "../../components/ShipReadiness";
import { complianceDashboardStats, shipStateDashboardStats } from "../fixtures";

const meta: Meta<typeof ShipReadiness> = {
  title: "Components/ShipReadiness",
  component: ShipReadiness,
  tags: ["autodocs"],
  args: { onOpenLanguage: () => {} },
  decorators: [
    (Story) => (
      <div style={{ maxWidth: 560, padding: 24 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof ShipReadiness>;

export const Default: Story = {
  args: { localeStats: shipStateDashboardStats.locale_stats },
};

/** With how much of each language keeps to the project's rules. */
export const WithComplianceRates: Story = {
  args: { localeStats: complianceDashboardStats.locale_stats },
};

export const SingleLanguage: Story = {
  args: { localeStats: shipStateDashboardStats.locale_stats.slice(0, 1) },
};
