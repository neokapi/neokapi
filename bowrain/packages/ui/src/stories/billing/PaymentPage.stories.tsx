import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { PaymentPage, type Order } from "../../components/billing/PaymentPage";
import { NetworkError } from "../../errors";
import { planPreview, plans, pro, team, trialPreview } from "./billingFixtures";
import { FormOfStripe } from "./FormOfStripe";

const trial: Order = {
  kind: "plan",
  plan: team,
  preview: await trialPreview("team"),
};

const meta: Meta<typeof PaymentPage> = {
  title: "Billing/PaymentPage",
  component: PaymentPage,
  tags: ["autodocs"],
  parameters: { layout: "fullscreen" },
  args: {
    order: trial,
    publishableKey: "pk_test_1",
    open: fn(async () => ({ id: "cs_1", clientSecret: "cs_1_secret" })),
    finish: fn(async () => ({ status: "done" as const })),
    onFinished: fn(),
    onBack: fn(),
    onOtherPlan: fn(),
    Form: FormOfStripe,
  },
};

export default meta;
type Story = StoryObj<typeof PaymentPage>;

/** Before the form opens, the owner asks for a start before the days for a withdrawal are over. */
export const StartTheTrial: Story = {};

export const FormOpen: Story = {
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("checkbox", { name: /^Start right away/ }));
    await canvas.findByRole("textbox", { name: "Card number" });
  },
};

export const SubscribeToTeam: Story = {
  args: {
    order: {
      kind: "plan",
      plan: team,
      preview: await planPreview("team"),
    },
  },
};

export const SubscribeToPro: Story = {
  args: { order: { kind: "plan", plan: pro, preview: await planPreview("pro") } },
};

export const CreditPack: Story = {
  args: { onOtherPlan: undefined, order: { kind: "credit_pack", pack: plans.credit_pack } },
};

/** A workspace that an administrator put into the sandbox of Stripe. */
export const TestMode: Story = { args: { testMode: true } };

export const Offline: Story = {
  args: {
    open: fn(async () => {
      throw new NetworkError("Failed to fetch");
    }),
  },
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("checkbox", { name: /^Start right away/ }));
    await canvas.findByRole("alert");
  },
};
