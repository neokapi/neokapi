import type { Meta, StoryObj } from "@storybook/react-vite";
import { PaymentConfirmEmail } from "./payment-confirm";
import { EmailPreview } from "./storybook-decorator";

const meta: Meta<typeof PaymentConfirmEmail> = {
  title: "Emails/PaymentConfirm",
  component: PaymentConfirmEmail,
  tags: ["autodocs"],
  parameters: { layout: "padded" },
  decorators: [
    (_, { args }) => (
      <EmailPreview>
        <PaymentConfirmEmail {...args} />
      </EmailPreview>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof PaymentConfirmEmail>;

export const Default: Story = {
  args: {
    workspaceName: "Acme Translations",
    billingURL: "https://app.bowrain.cloud/acme/settings/billing",
  },
};
