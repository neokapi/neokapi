import type { Meta, StoryObj } from "@storybook/react-vite";
import { TrialEndingEmail } from "./trial-ending";
import { EmailPreview } from "./storybook-decorator";

const meta: Meta<typeof TrialEndingEmail> = {
  title: "Emails/TrialEnding",
  component: TrialEndingEmail,
  tags: ["autodocs"],
  parameters: { layout: "padded" },
  decorators: [
    (_, { args }) => (
      <EmailPreview>
        <TrialEndingEmail {...args} />
      </EmailPreview>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof TrialEndingEmail>;

export const Default: Story = {
  args: {
    workspaceName: "Acme Translations",
    endDate: "January 11, 2027",
    price: "$49",
    plan: "Team",
    noMemberLimit: true,
    billingURL: "https://app.bowrain.cloud/acme/settings/billing",
  },
};

/** Pro is for one person. */
export const PlanForOnePerson: Story = {
  args: { ...Default.args, plan: "Pro", price: "$9", noMemberLimit: false },
};
