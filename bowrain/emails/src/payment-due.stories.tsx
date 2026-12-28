import type { Meta, StoryObj } from "@storybook/react-vite";
import { PaymentDueEmail } from "./payment-due";
import { EmailPreview } from "./storybook-decorator";

const meta: Meta<typeof PaymentDueEmail> = {
  title: "Emails/PaymentDue",
  component: PaymentDueEmail,
  tags: ["autodocs"],
  parameters: { layout: "padded" },
  decorators: [
    (_, { args }) => (
      <EmailPreview>
        <PaymentDueEmail {...args} />
      </EmailPreview>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof PaymentDueEmail>;

export const Default: Story = {
  args: {
    workspaceName: "Acme Translations",
    billingURL: "https://app.bowrain.cloud/acme/settings/billing",
  },
};
