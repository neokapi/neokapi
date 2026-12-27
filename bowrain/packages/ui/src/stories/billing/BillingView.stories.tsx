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
import { ApiError, NetworkError } from "../../errors";
import {
  PERIOD_END,
  account,
  invoices,
  norwegian,
  overview,
  paid,
  plans,
  plansWithVat,
  previewOf,
} from "./billingFixtures";

/** The form in place of Stripe's, which a story cannot load. */
function FormOfStripe({ onReady, onPaid }: PaymentFormProps) {
  useEffect(onReady, [onReady]);
  return (
    <form
      className="grid gap-3"
      onSubmit={(e) => {
        e.preventDefault();
        onPaid();
      }}
    >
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
  openForm: fn(async () => ({ id: "cs_1", clientSecret: "cs_1_secret" })),
  finishForm: fn(done),
  saveDetails: fn(async () => {}),
  confirmWithBank: fn(async () => {}),
  refresh: fn(async () => true),
  openStripe: fn(async () => {}),
  openInBrowser: fn(async () => {}),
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

/** The page of a workspace that pays for a plan. */
function paying(subscription: ReturnType<typeof paid>, custodians = 1): Partial<BillingViewProps> {
  return {
    overview: overview(subscription.plan as "pro" | "team", {
      status: subscription.status,
      seatCount: subscription.seats,
      cancelAt: subscription.cancelAt,
    }),
    account: account(subscription, custodians),
    invoices,
    actions: { ...actions, preview: previewOf(subscription) },
  };
}

export const Free: Story = {
  args: { overview: overview("free"), account: account(undefined, 0), invoices: [] },
};

export const Trial: Story = {
  args: {
    overview: overview("pro", { status: "trialing", trialEndsAt: "2027-01-24T09:00:00Z" }),
    account: account(undefined, 1),
    invoices: [],
    wanted: "pro",
  },
};

export const Pro: Story = { args: paying(paid("pro")) };

export const Team: Story = { args: paying(paid("team", { seats: 3 }), 2) };

/** More seats: the amount to pay is on the button that confirms. */
export const TeamWithOneSeatMore: Story = {
  ...Team,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "One seat more" }));
    await canvas.findByRole("button", { name: "Change and pay $10.00" });
  },
};

/** Fewer seats than custodians: a note says what happens to them. */
export const TeamWithFewerSeats: Story = {
  ...Team,
  play: async ({ canvas, userEvent }) => {
    const less = canvas.getByRole("button", { name: "One seat less" });
    await userEvent.click(less);
    await userEvent.click(less);
    await canvas.findByRole("button", { name: "Change on February 1, 2027" });
  },
};

export const ScheduledDecrease: Story = {
  args: paying(
    paid("team", {
      seats: 3,
      nextPayment: { at: PERIOD_END, amount: 2000 },
      scheduled: { plan: "team", seats: 1, amount: 2000, at: PERIOD_END },
    }),
  ),
};

export const Cancelled: Story = {
  args: paying(paid("pro", { cancelAt: PERIOD_END, nextPayment: undefined })),
};

export const PaymentFailed: Story = {
  args: {
    ...paying(
      paid("pro", {
        status: "past_due",
        nextPayment: undefined,
        openInvoice: { amount: 2500 },
      }),
    ),
    invoices: [
      {
        ...invoices[2],
        id: "in_4",
        number: "BWR-0004",
        status: "open",
        createdAt: "2027-01-01T09:00:00Z",
      },
      ...invoices.slice(2),
    ],
  },
};

/** A change whose payment the card's bank has not confirmed. */
export const WaitsForTheBank: Story = {
  args: paying(
    paid("team", {
      seats: 2,
      waiting: { plan: "team", seats: 3, amount: 6000, expiresAt: "2027-01-17T09:00:00Z" },
    }),
    2,
  ),
};

export const PaymentFormOpen: Story = {
  ...Free,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("radio", { name: /Team/ }));
    await userEvent.click(await canvas.findByRole("button", { name: "Subscribe for $20.00" }));
    await canvas.findByRole("region", { name: "Subscribe to Team" });
  },
};

/** The page of a workspace on a server that adds VAT. */
function payingWithVat(
  subscription: ReturnType<typeof paid>,
  details = norwegian,
  vat = true,
): Partial<BillingViewProps> {
  const page = paying(subscription, 2);
  return {
    ...page,
    plans: plansWithVat,
    account: { ...account(subscription, 2), details },
    actions: { ...actions, preview: previewOf(subscription, vat) },
  };
}

const teamWithVat = paid("team", {
  seats: 3,
  nextPayment: { at: PERIOD_END, amount: 7500, tax: 1500 },
});

/** A company in Norway pays VAT: the amounts today and each month have it on a row. */
export const WithVat: Story = {
  args: payingWithVat(teamWithVat),
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "One seat more" }));
    await canvas.findByRole("button", { name: "Change and pay $12.50" });
  },
};

/** Fewer seats: nothing is due today. */
export const WithVatAndFewerSeats: Story = {
  args: payingWithVat(teamWithVat),
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "One seat less" }));
    await canvas.findByRole("button", { name: "Change on February 1, 2027" });
  },
};

/** An earlier credit pays a part of the change. */
export const WithVatAndACredit: Story = {
  args: {
    ...payingWithVat(teamWithVat),
    actions: {
      ...actions,
      preview: async (choice) => {
        const preview = await previewOf(teamWithVat, true)(choice);
        return { ...preview, creditUsed: 312, dueNow: preview.dueNow - 312 };
      },
    },
  },
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "One seat more" }));
    await canvas.findByRole("button", { name: "Change and pay $9.38" });
  },
};

/** A company in a country where the server's company adds no VAT. */
export const AbroadWithoutVat: Story = {
  args: payingWithVat(
    paid("team", { seats: 3 }),
    {
      ...norwegian,
      name: "Fluss GmbH",
      address: {
        ...norwegian.address,
        line1: "Am Kai 3",
        postalCode: "20457",
        city: "Hamburg",
        country: "DE",
      },
      taxNumber: "DE123456789",
    },
    false,
  ),
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "One seat more" }));
    await canvas.findByRole("button", { name: "Change and pay $10.00" });
  },
};

/** Before the first payment the address, and so the VAT, is not known. */
export const FirstPaymentWithVat: Story = {
  args: {
    overview: overview("free"),
    account: account(undefined, 1),
    invoices: [],
    plans: plansWithVat,
    actions: { ...actions, preview: previewOf(undefined, "unknown") },
  },
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("radio", { name: /Team/ }));
    await canvas.findByRole("button", { name: "Continue to payment" });
  },
};

const withoutAddress: Partial<BillingViewProps> = {
  ...payingWithVat(paid("team", { seats: 3 }), {
    ...norwegian,
    name: "fjord",
    address: { line1: "", line2: "", postalCode: "", city: "", state: "", country: "" },
    taxNumber: "",
    addressNeeded: true,
  }),
  actions: {
    ...actions,
    preview: async () => {
      throw new ApiError({
        status: 409,
        message: "the address is needed",
        code: "address_needed",
        bodyText: "",
      });
    },
  },
};

/** A subscription without an address: a change needs it first. */
export const AddressMissing: Story = {
  args: withoutAddress,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "One seat more" }));
    await canvas.findByTestId("address-needed");
  },
};

/** The form for the company on the invoices. */
export const BillingDetailsForm: Story = {
  args: payingWithVat(teamWithVat),
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Edit billing details" }));
  },
};

/** A member who is not the owner. */
export const Member: Story = {
  args: { overview: overview("team", { seatCount: 3 }), mode: "member" },
};

/** A server without the key of the payment form. The owner pays on Stripe's pages. */
export const OnStripesPages: Story = {
  args: { ...paying(paid("pro")), mode: "stripe", plans: { ...plans, publishable_key: "" } },
};

/** The desktop app. The owner changes the plan in the browser. */
export const DesktopApp: Story = {
  args: { ...paying(paid("team", { seats: 3 }), 2), mode: "browser" },
};

/** A server that sells no plans. */
export const NothingToBuy: Story = {
  args: {
    overview: overview("free"),
    mode: "unsold",
    plans: {
      plans: plans.plans.map((p) => ({ ...p, purchasable: false, price: null })),
      credit_pack: { credits: 200_000, purchasable: false },
    },
  },
};

export const Loading: Story = { args: { overview: overview("pro") } };

/** The connection ended after the page had opened. */
export const Offline: Story = {
  args: { overview: overview("pro"), accountError: new NetworkError("Failed to fetch") },
};

export const ServerWithoutBilling: Story = { render: () => <BillingUnavailable /> };

export const OfflineFromTheStart: Story = {
  render: () => <BillingUnavailable error={new NetworkError("Failed to fetch")} onRetry={fn()} />,
};
