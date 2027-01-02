import type { Meta, StoryObj } from "@storybook/react-vite";
import { PurchaseEmail } from "./purchase";
import { EmailPreview } from "./storybook-decorator";

const meta: Meta<typeof PurchaseEmail> = {
  title: "Emails/Purchase",
  component: PurchaseEmail,
  tags: ["autodocs"],
  parameters: { layout: "padded" },
  decorators: [
    (_, { args }) => (
      <EmailPreview>
        <PurchaseEmail {...args} />
      </EmailPreview>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof PurchaseEmail>;

const purchase = {
  workspaceName: "Acme Translations",
  boughtOn: "January 11, 2027",
  credits: "1,000,000",
  price: "$49",
  plan: "Team",
  trialEnds: "January 25, 2027",
  withdrawUntil: "January 25, 2027",
  billingURL: "https://app.bowrain.cloud/acme/settings/billing",
};

export const Trial: Story = { args: { ...purchase, kind: "trial", amount: "$0" } };

export const Plan: Story = { args: { ...purchase, kind: "plan", amount: "$61.25" } };

export const CreditPack: Story = { args: { ...purchase, kind: "credit_pack", amount: "$18.75" } };

/** The same values as `purchase`, as the section in Norwegian has them. */
const norwegian = {
  ...purchase,
  boughtOn: "11. januar 2027",
  credits: "1 000 000",
  price: "49 USD",
  trialEnds: "25. januar 2027",
  withdrawUntil: "25. januar 2027",
};

/** A customer in Norway, or one who reads Norwegian, gets the text in Norwegian too. */
export const TrialInNorway: Story = {
  args: { ...Trial.args, norwegian: { ...norwegian, amount: "0 USD" } },
};

export const PlanInNorway: Story = {
  args: { ...Plan.args, norwegian: { ...norwegian, amount: "61,25 USD" } },
};

export const CreditPackInNorway: Story = {
  args: { ...CreditPack.args, norwegian: { ...norwegian, amount: "18,75 USD" } },
};
