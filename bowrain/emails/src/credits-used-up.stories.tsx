import type { Meta, StoryObj } from "@storybook/react-vite";
import { CreditsUsedUpEmail } from "./credits-used-up";
import { EmailPreview } from "./storybook-decorator";

const meta: Meta<typeof CreditsUsedUpEmail> = {
  title: "Emails/CreditsUsedUp",
  component: CreditsUsedUpEmail,
  tags: ["autodocs"],
  parameters: { layout: "padded" },
  decorators: [
    (_, { args }) => (
      <EmailPreview>
        <CreditsUsedUpEmail {...args} />
      </EmailPreview>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof CreditsUsedUpEmail>;

export const Default: Story = {
  args: {
    workspaceName: "Acme Translations",
    billingURL: "https://app.bowrain.cloud/acme/settings/billing",
  },
};
