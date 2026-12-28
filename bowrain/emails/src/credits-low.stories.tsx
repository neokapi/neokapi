import type { Meta, StoryObj } from "@storybook/react-vite";
import { CreditsLowEmail } from "./credits-low";
import { EmailPreview } from "./storybook-decorator";

const meta: Meta<typeof CreditsLowEmail> = {
  title: "Emails/CreditsLow",
  component: CreditsLowEmail,
  tags: ["autodocs"],
  parameters: { layout: "padded" },
  decorators: [
    (_, { args }) => (
      <EmailPreview>
        <CreditsLowEmail {...args} />
      </EmailPreview>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof CreditsLowEmail>;

export const Default: Story = {
  args: {
    workspaceName: "Acme Translations",
    usedPercent: "82",
    resetDate: "January 1, 2027",
    billingURL: "https://app.bowrain.cloud/acme/settings/billing",
  },
};
