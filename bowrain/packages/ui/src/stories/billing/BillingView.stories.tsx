import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, screen } from "storybook/test";
import { PageContainer, PageHeader } from "@neokapi/ui-primitives";
import {
  BillingView,
  type BillingActions,
  type BillingViewProps,
} from "../../components/billing/BillingView";
import { BillingUnavailable } from "../../components/billing/BillingUnavailable";
import { ApiError, NetworkError } from "../../errors";
import {
  PERIOD_END,
  account,
  changePreview,
  invoices,
  overview,
  paid,
  plans,
  purchases,
  offered,
  readOnly,
  trialPreview,
  trialPurchase,
  trialWithCard,
  trialWithKnownCard,
  unsold,
} from "./billingFixtures";
import { CardFieldsOfStripe } from "./FormOfStripe";

const done = async () => ({ status: "done" as const });

const actions: BillingActions = {
  preview: changePreview,
  change: fn(done),
  cancel: fn(done),
  keep: fn(done),
  pay: fn(done),
  withdraw: fn(async () => "done" as const),
  buy: fn(),
  openCardForm: fn(async () => ({ id: "cs_1", clientSecret: "cs_1_secret" })),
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
  args: { plans, mode: "page", suggestedPlan: "team", actions, PaymentForm: CardFieldsOfStripe },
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

/** The page of a workspace that pays for a plan. */
function paying(subscription: ReturnType<typeof paid>): Partial<BillingViewProps> {
  return {
    overview: overview(subscription.plan, {
      status: subscription.status,
      cancelAt: subscription.cancelAt,
    }),
    account: account(subscription),
    invoices: invoices.map((invoice) =>
      invoice.total === 6125 && subscription.plan === "pro" ? { ...invoice, total: 1125 } : invoice,
    ),
  };
}

/** The workspace is read-only until the owner subscribes. */
export const AfterTheTrial: Story = {
  args: {
    overview: readOnly("trial_ended"),
    account: account(),
    invoices: [],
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
    mode: "unsold",
    plans: unsold,
  },
};

export const Trial: Story = {
  args: {
    overview: overview("team", { status: "trialing", trialEndsAt: "2027-01-24T09:00:00Z" }),
    account: account(),
    invoices: [],
  },
};

/** A new workspace: the trial starts when the owner enters a card. */
export const StartTheTrial: Story = {
  args: {
    overview: offered(),
    account: account(),
    invoices: [],
  },
};

const mika = { name: "Mika Aaltonen", email: "mika@acme.example" };

export const TrialWithACard: Story = {
  args: {
    ...trialWithCard(),
    invoices: [],
    purchases: [trialPurchase],
    user: mika,
  },
};

/** The owner chooses between the last day of the trial and now. */
export const CancelTheTrial: Story = {
  ...TrialWithACard,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Cancel trial" }));
    await screen.findByRole("radio", { name: "Now" });
  },
};

/** The card started a trial in another workspace, so this one has no trial credits. */
export const TrialWithAKnownCard: Story = {
  args: { ...trialWithKnownCard(), invoices: [] },
};

/** The owner cancelled, and the trial goes on to its last day. */
export const TrialWithACardCancelled: Story = {
  args: { ...trialWithCard({ cancelAt: "2027-01-24T09:00:00Z" }), invoices: [] },
};

/** A workspace that an administrator put into the sandbox of Stripe. */
export const TestMode: Story = {
  args: { overview: { ...overview("team", { status: "trialing" }), testMode: true } },
};

export const Pro: Story = { args: paying(paid({ plan: "pro" })) };

export const Team: Story = { args: paying(paid()) };

/** A higher plan starts today, and its price is less by the rest of the paid month. */
export const ChangeToAHigherPlan: Story = {
  ...Pro,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Change plan" }));
    await userEvent.click(await screen.findByRole("radio", { name: "Team" }));
    await screen.findByTestId("plan-change-facts");
  },
};

/** A lower plan starts at the end of the paid month. */
export const ChangeToALowerPlan: Story = {
  ...Team,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Change plan" }));
    await userEvent.click(await screen.findByRole("radio", { name: "Pro" }));
    await screen.findByTestId("plan-change-facts");
  },
};

/** In a trial, each change starts at once. */
export const ChangeDuringTheTrial: Story = {
  args: { ...trialWithCard(), invoices: [], actions: { ...actions, preview: trialPreview } },
  play: ChangeToALowerPlan.play,
};

/** The workspace has more members than the plan is for. */
export const ChangeWithTooManyMembers: Story = {
  args: {
    ...paying(paid()),
    actions: {
      ...actions,
      preview: async () => {
        const body = {
          error: "Pro is for one person, and this workspace has 3 members.",
          code: "member_limit",
          plan: "Pro",
          max_members: 1,
          members: 3,
          choosing: true,
        };
        throw new ApiError({
          message: body.error,
          status: 409,
          body,
          bodyText: JSON.stringify(body),
        });
      },
    },
  },
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Change plan" }));
    await userEvent.click(await screen.findByRole("radio", { name: "Pro" }));
    await screen.findByRole("alert");
  },
};

/** The bank declined the card for the higher plan. */
export const ChangeWithADeclinedCard: Story = {
  args: {
    ...paying(paid({ plan: "pro" })),
    actions: {
      ...actions,
      change: async () => {
        const body = { error: "card_declined", message: "Your card has insufficient funds." };
        throw new ApiError({
          message: body.message,
          status: 402,
          code: body.error,
          body,
          bodyText: JSON.stringify(body),
        });
      },
    },
  },
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Change plan" }));
    await userEvent.click(await screen.findByRole("radio", { name: "Team" }));
    await userEvent.click(await screen.findByRole("checkbox", { name: /^Start right away/ }));
    await userEvent.click(screen.getByRole("button", { name: /^Change and pay/ }));
    await screen.findByRole("alert");
  },
};

/** A lower plan starts at the end of the paid month. */
export const ChangePlanned: Story = {
  args: paying(
    paid({
      scheduled: { plan: "pro", at: PERIOD_END, amount: 900, currency: "usd" },
      nextPayment: { at: PERIOD_END, amount: 1125 },
    }),
  ),
};

const waiting = { plan: "team", due: 5563, confirm: false, expiresAt: "2027-01-17T08:00:00Z" };

/** A higher plan starts when its payment is complete. */
export const ChangeWaitsForThePayment: Story = {
  args: paying(paid({ plan: "pro", waiting })),
};

export const ChangeWaitsForTheBank: Story = {
  args: paying(paid({ plan: "pro", waiting: { ...waiting, confirm: true } })),
};

/** The owner can withdraw from each purchase of the last 14 days. */
export const NewPurchases: Story = {
  args: {
    ...paying(paid()),
    purchases,
    user: mika,
  },
};

/** The plan ends on its last day, or now with the money back. */
export const CancelThePlan: Story = {
  ...NewPurchases,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Cancel plan" }));
    await userEvent.click(await screen.findByRole("radio", { name: "Now, with $49.00 back" }));
  },
};

export const WithdrawFromTheContract: Story = {
  ...NewPurchases,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: /^Withdraw from contract/ }));
    await screen.findByRole("button", { name: "Confirm withdrawal" });
  },
};

export const WithdrawFromACreditPack: Story = {
  ...NewPurchases,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: /1M credits/ }));
    await screen.findByRole("button", { name: "Confirm withdrawal" });
  },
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
        openInvoice: { amount: 6125, confirm: true },
      }),
    ),
  },
};

export const PaymentFailed: Story = {
  args: {
    ...paying(paid({ status: "past_due", nextPayment: undefined, openInvoice: { amount: 6125 } })),
    invoices: [
      { ...invoices[0], id: "in_4", number: "BWR-0004", status: "open", total: 6125 },
      ...invoices.slice(1),
    ],
  },
};

/** The owner has paid on the payment page. */
export const TrialHasStarted: Story = {
  args: { ...TrialWithACard.args, bought: "trial" },
};

/** The form for a new card opens above the page. */
export const NewCard: Story = {
  ...Team,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Change card" }));
    await screen.findByRole("textbox", { name: "Card number" });
  },
};

/** Stripe has the card and shares none of its details. */
export const CardAtStripe: Story = {
  args: { ...paying(paid()), account: { subscription: paid() } },
};

/** A member who is not the owner. */
export const Member: Story = {
  args: {
    overview: overview("team"),
    mode: "member",
  },
};

/** A server without the key of the payment form. The owner pays on Stripe's pages. */
export const OnStripesPages: Story = {
  args: {
    ...paying(paid()),
    mode: "stripe",
    plans: { ...plans, publishable_key: "" },
  },
};

/** The desktop app. The owner manages the plan in the browser. */
export const DesktopApp: Story = {
  args: { ...paying(paid()), mode: "browser" },
};

/** A server that puts every workspace on one plan. */
export const NothingToBuy: Story = {
  args: {
    overview: { ...overview("enterprise"), stripeSubscriptionId: undefined, paymentOpen: false },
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
