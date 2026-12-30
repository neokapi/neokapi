import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { useEffect } from "react";
import { Button, Input, PageContainer, PageHeader } from "@neokapi/ui-primitives";
import {
  BillingView,
  type BillingActions,
  type BillingViewProps,
} from "../../components/billing/BillingView";
import { BillingUnavailable } from "../../components/billing/BillingUnavailable";
import type { PaymentFormProps } from "../../components/billing/PaymentPanel";
import { NetworkError } from "../../errors";
import {
  PERIOD_END,
  account,
  editorSeats,
  invoices,
  overview,
  paid,
  plans,
  previewOf,
  purchases,
  offered,
  readOnly,
  tooManyEditors,
  trialPreview,
  trialWithCard,
  trialWithKnownCard,
  unsold,
} from "./billingFixtures";

/** The form in place of Stripe's, which a story cannot load. */
function FormOfStripe({ onReady, onPaid }: PaymentFormProps) {
  useEffect(onReady, [onReady]);
  return (
    <form
      className="grid gap-3 rounded-lg bg-white p-4 text-black"
      onSubmit={(e) => {
        e.preventDefault();
        onPaid();
      }}
    >
      <Input aria-label="Billing address" placeholder="Address" />
      <Input aria-label="Card number" placeholder="1234 1234 1234 1234" />
      <div className="grid grid-cols-2 gap-3">
        <Input aria-label="Expiry" placeholder="MM / YY" />
        <Input aria-label="Security code" placeholder="CVC" />
      </div>
      <Button type="submit">Pay</Button>
    </form>
  );
}

const done = async () => ({ status: "done" as const });

const actions: BillingActions = {
  preview: previewOf(),
  change: fn(done),
  cancel: fn(done),
  keep: fn(done),
  pay: fn(done),
  withdraw: fn(async () => "done" as const),
  openForm: fn(async () => ({ id: "cs_1", clientSecret: "cs_1_secret" })),
  finishForm: fn(done),
  confirmWithBank: fn(async () => {}),
  refresh: fn(async () => true),
  openStripe: fn(async () => {}),
  openInBrowser: fn(async () => {}),
  openPeople: fn(),
};

const meta: Meta<typeof BillingView> = {
  title: "Billing/BillingView",
  component: BillingView,
  tags: ["autodocs"],
  parameters: { layout: "fullscreen" },
  args: { plans, mode: "page", actions, PaymentForm: FormOfStripe },
  decorators: [
    (Story) => (
      <PageContainer width="standard">
        <PageHeader title="Acme · Billing" />
        <div className="flex flex-col gap-8">
          <Story />
        </div>
      </PageContainer>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof BillingView>;

/** The page of a workspace that pays for Team. */
function paying(subscription: ReturnType<typeof paid>, editors = 1): Partial<BillingViewProps> {
  return {
    overview: overview("team", {
      status: subscription.status,
      seatCount: subscription.seats,
      cancelAt: subscription.cancelAt,
    }),
    account: account(subscription, editors),
    seats: editorSeats(editors, { paidSeats: subscription.seats }),
    invoices,
    actions: { ...actions, preview: previewOf(subscription) },
  };
}

/** The workspace is read-only until the owner subscribes. */
export const AfterTheTrial: Story = {
  args: {
    overview: readOnly("trial_ended"),
    account: account(undefined, 3),
    seats: editorSeats(3),
    invoices: [],
  },
};

/** The workspace is read-only until the owner adds seats or removes editors. */
export const TooManyEditors: Story = {
  args: {
    overview: tooManyEditors(3, 1),
    account: account(paid({ seats: 1, amount: 2000 }), 3),
    seats: editorSeats(3, { paidSeats: 1 }),
    actions: { ...actions, preview: previewOf(paid({ seats: 1, amount: 2000 })) },
  },
};

/** A further workspace of an account, as a member sees it. */
export const WithoutASubscription: Story = {
  args: { overview: readOnly("no_subscription"), mode: "member" },
};

/** The server takes no payments yet. */
export const TrialWithoutAnEnd: Story = {
  args: {
    overview: { ...overview("team", { status: "trialing" }), paymentOpen: false },
    seats: editorSeats(2, { trial: true }),
    mode: "unsold",
    plans: unsold,
  },
};

export const Trial: Story = {
  args: {
    overview: overview("team", { status: "trialing", trialEndsAt: "2027-01-24T09:00:00Z" }),
    account: account(undefined, 2),
    seats: editorSeats(2, { trial: true }),
    invoices: [],
  },
};

/** A new workspace: the trial starts when the owner enters a card. */
export const StartTheTrial: Story = {
  args: {
    overview: offered(),
    account: account(undefined, 1),
    seats: editorSeats(1),
    invoices: [],
    actions: { ...actions, preview: trialPreview },
  },
};

export const TrialWithACard: Story = {
  args: { ...trialWithCard(), actions: { ...actions, preview: trialPreview }, invoices: [] },
};

/** The card started a trial in another workspace, so this one has no trial credits. */
export const TrialWithAKnownCard: Story = {
  args: { ...trialWithKnownCard(), actions: { ...actions, preview: trialPreview }, invoices: [] },
};

/** The owner cancelled, and the trial goes on to its last day. */
export const TrialWithACardCancelled: Story = {
  args: { ...trialWithCard({ cancelAt: "2027-01-24T09:00:00Z" }), invoices: [] },
};

/** A workspace that an administrator put into the sandbox of Stripe. */
export const TestMode: Story = {
  args: { overview: { ...overview("team", { status: "trialing" }), testMode: true } },
};

export const Team: Story = { args: paying(paid({ seats: 4 }), 3) };

/** The owner can withdraw from each purchase of the last 14 days. */
export const NewPurchases: Story = {
  args: {
    ...paying(paid({ seats: 3 }), 2),
    purchases,
    user: { name: "Mika Aaltonen", email: "mika@acme.example" },
  },
};

export const WithdrawFromAPurchase: Story = {
  ...NewPurchases,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: /Team, 2 seats/ }));
  },
};

/** One seat more: the amount to pay is on the button that confirms. */
export const OneSeatMore: Story = {
  ...Team,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "One seat more" }));
    await userEvent.click(await canvas.findByRole("checkbox", { name: /^Start right away/ }));
    await canvas.findByRole("button", { name: "Change and pay $12.50" });
  },
};

/** Fewer seats, down to one for each editor. */
export const FewerSeats: Story = {
  ...Team,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "One seat less" }));
    await canvas.findByRole("button", { name: "Change on February 1, 2027" });
  },
};

/** More editors than seats, after a change of the seats at Stripe. */
export const MoreEditorsThanSeats: Story = { args: paying(paid({ seats: 2 }), 3) };

/** An earlier credit pays a part of the change. */
export const WithACredit: Story = {
  args: {
    ...Team.args,
    actions: {
      ...actions,
      preview: async (choice) => {
        const preview = await previewOf(paid({ seats: 4 }))(choice);
        return { ...preview, creditUsed: 312, dueNow: preview.dueNow - 312 };
      },
    },
  },
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "One seat more" }));
    await canvas.findByRole("button", { name: "Change and pay $9.38" });
  },
};

export const ScheduledDecrease: Story = {
  args: paying(
    paid({
      seats: 3,
      nextPayment: { at: PERIOD_END, amount: 2500 },
      scheduled: { plan: "team", seats: 1, amount: 2000, at: PERIOD_END },
    }),
  ),
};

export const Cancelled: Story = {
  args: paying(paid({ cancelAt: PERIOD_END, nextPayment: undefined })),
};

export const PaymentNeedsConfirmation: Story = {
  args: {
    ...paying(
      paid({
        status: "past_due",
        nextPayment: undefined,
        openInvoice: { amount: 2500, confirm: true },
      }),
    ),
  },
};

export const PaymentFailed: Story = {
  args: {
    ...paying(paid({ status: "past_due", nextPayment: undefined, openInvoice: { amount: 2500 } })),
    invoices: [
      { ...invoices[0], id: "in_4", number: "BWR-0004", status: "open", total: 2500 },
      ...invoices.slice(1),
    ],
  },
};

/** A change whose payment the card's bank has not confirmed. */
export const WaitsForTheBank: Story = {
  args: paying(
    paid({
      seats: 2,
      waiting: { plan: "team", seats: 3, amount: 6000, expiresAt: "2027-01-17T09:00:00Z" },
    }),
    2,
  ),
};

/** Before the form opens, the owner asks for a start before the days for a withdrawal are over. */
export const PaymentBeforeTheForm: Story = {
  ...AfterTheTrial,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "Continue to payment" }));
    await canvas.findByRole("checkbox", { name: /^Start right away/ });
  },
};

/** The payment form for the first payment, with the seller above it. */
export const PaymentFormOpen: Story = {
  ...AfterTheTrial,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "Continue to payment" }));
    await userEvent.click(await canvas.findByRole("checkbox", { name: /^Start right away/ }));
    await canvas.findByRole("textbox", { name: "Card number" });
  },
};

/** Stripe has the card and shares none of its details. */
export const CardAtStripe: Story = {
  args: { ...paying(paid()), account: { subscription: paid(), editors: 1 } },
};

/** A member who is not the owner. */
export const Member: Story = {
  args: {
    overview: overview("team", { seatCount: 3 }),
    seats: editorSeats(3, { paidSeats: 3 }),
    mode: "member",
  },
};

/** A server without the key of the payment form. The owner pays on Stripe's pages. */
export const OnStripesPages: Story = {
  args: {
    ...paying(paid({ seats: 2 }), 2),
    mode: "stripe",
    plans: { ...plans, publishable_key: "" },
  },
};

/** The desktop app. The owner changes the plan in the browser. */
export const DesktopApp: Story = {
  args: { ...paying(paid({ seats: 3 }), 2), mode: "browser" },
};

/** A server that puts every workspace on one plan. */
export const NothingToBuy: Story = {
  args: {
    overview: { ...overview("enterprise"), stripeSubscriptionId: undefined, paymentOpen: false },
    seats: editorSeats(1),
    mode: "unsold",
    plans: unsold,
  },
};

export const Loading: Story = { args: { overview: overview("team") } };

/** The connection ended after the page had opened. */
export const Offline: Story = {
  args: { overview: overview("team"), accountError: new NetworkError("Failed to fetch") },
};

export const ServerWithoutBilling: Story = { render: () => <BillingUnavailable /> };

export const OfflineFromTheStart: Story = {
  render: () => <BillingUnavailable error={new NetworkError("Failed to fetch")} onRetry={fn()} />,
};
