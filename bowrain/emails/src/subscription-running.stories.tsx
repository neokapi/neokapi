import type { Meta, StoryObj } from "@storybook/react-vite";
import { SubscriptionRunningEmail } from "./subscription-running";
import { EmailPreview } from "./storybook-decorator";

const meta: Meta<typeof SubscriptionRunningEmail> = {
  title: "Emails/SubscriptionRunning",
  component: SubscriptionRunningEmail,
  tags: ["autodocs"],
  parameters: { layout: "padded" },
  decorators: [
    (_, { args }) => (
      <EmailPreview>
        <SubscriptionRunningEmail {...args} />
      </EmailPreview>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof SubscriptionRunningEmail>;

export const Default: Story = {
  args: {
    workspaceName: "Acme Translations",
    plan: "Team",
    price: "$49",
    nextPayment: "July 11, 2027",
    billingURL: "https://app.bowrain.cloud/acme/settings/billing",
  },
};

/** The owner has chosen a lower plan, which starts with the next payment. */
export const WithAnotherPlanNext: Story = {
  args: { ...Default.args, nextPayment: "July 11, 2027 (Pro, $9)" },
};

/** A customer in Norway, or one who reads Norwegian, gets the text in Norwegian too. */
export const InNorway: Story = {
  args: {
    ...Default.args,
    norwegian: {
      workspaceName: "Acme Translations",
      plan: "Team",
      price: "49 USD",
      nextPayment: "11. juli 2027",
    },
  },
};
