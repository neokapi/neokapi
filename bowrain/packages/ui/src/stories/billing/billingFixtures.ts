import type {
  BillingAccount,
  BillingDetails,
  BillingInvoice,
  PaidSubscription,
  PlanChangePreview,
} from "@neokapi/bowrain-client";
import type { BillingActions } from "../../components/billing/BillingView";
import type { BillingOverview, BillingPlansResponse } from "../../types/api";

// The amounts are examples. The server reads the real ones from Stripe.

export const PERIOD_END = "2027-02-01T09:00:00Z";
export const MONTH_END = new Date(Date.now() + 12 * 24 * 60 * 60 * 1000).toISOString();

export const plans: BillingPlansResponse = {
  plans: [
    {
      id: "free",
      name: "Free",
      monthly_credits: 0,
      max_markets: 2,
      max_brands: 1,
      max_custodians: 0,
      per_seat: false,
      purchasable: false,
      current: false,
      price: null,
    },
    {
      id: "pro",
      name: "Pro",
      monthly_credits: 2_000_000,
      max_markets: 5,
      max_brands: 1,
      max_custodians: 1,
      per_seat: false,
      purchasable: true,
      current: false,
      price: { amount: 2500, currency: "usd" },
    },
    {
      id: "team",
      name: "Team",
      monthly_credits: 8_000_000,
      max_markets: 25,
      max_brands: 3,
      max_custodians: 5,
      per_seat: true,
      purchasable: true,
      current: false,
      price: { amount: 2000, currency: "usd" },
    },
  ],
  credit_pack: { credits: 200_000, purchasable: true, price: { amount: 500, currency: "usd" } },
  publishable_key: "pk_test_story",
};

/** The plans of a server that adds VAT to its prices. */
export const plansWithVat: BillingPlansResponse = { ...plans, adds_vat: true };

/** The rate of the examples. The server reads the amounts from Stripe. */
const VAT_PERCENT = 25;

export const norwegian: BillingDetails = {
  name: "Fjord AS",
  address: {
    line1: "Bryggen 2",
    line2: "",
    postalCode: "5003",
    city: "Bergen",
    state: "",
    country: "NO",
  },
  taxNumber: "987654321MVA",
  addressNeeded: false,
};

export const card = { brand: "visa", last4: "4242", expMonth: 4, expYear: 2030 };

export const invoices: BillingInvoice[] = [
  { id: "in_3", number: "BWR-0003", status: "paid", total: 6000, currency: "usd", day: "01-01" },
  { id: "in_2", number: "BWR-0002", status: "paid", total: 1984, currency: "usd", day: "12-17" },
  { id: "in_1", number: "BWR-0001", status: "paid", total: 2500, currency: "usd", day: "12-01" },
].map(({ day, ...invoice }) => ({
  ...invoice,
  status: "paid" as const,
  createdAt: `${day.startsWith("01") ? "2027" : "2026"}-${day}T09:00:00Z`,
  pdfUrl: `https://pay.stripe.com/invoice/${invoice.id}/pdf`,
}));

export function overview(
  plan: BillingOverview["subscription"]["plan"],
  subscription: Partial<BillingOverview["subscription"]> = {},
): BillingOverview {
  const total = { free: 0, pro: 2_000_000, team: 8_000_000, enterprise: 0 }[plan];
  const trial = subscription.status === "trialing";
  return {
    subscription: { plan, status: "active", seatCount: 1, ...subscription },
    credits: {
      creditsTotal: trial ? 0 : total,
      creditsUsed: trial ? 0 : total * 0.35,
      creditsRemaining: trial ? 0 : total * 0.65,
      resetsAt: MONTH_END,
    },
    spendableCredits: trial || plan === "free" ? 140_000 : total * 0.65,
    stripeSubscriptionId: plan === "free" || trial ? undefined : "sub_1",
  };
}

export function paid(plan: "pro" | "team", more: Partial<PaidSubscription> = {}): PaidSubscription {
  const seats = more.seats ?? 1;
  const amount = plan === "team" ? 2000 * seats : 2500;
  return {
    plan,
    status: "active",
    seats,
    amount,
    currency: "usd",
    periodEnd: PERIOD_END,
    nextPayment: { at: PERIOD_END, amount },
    ...more,
  };
}

export function account(subscription?: PaidSubscription, custodians = 1): BillingAccount {
  return { subscription, card: subscription && card, custodians };
}

/**
 * What the server returns for a change of a workspace that pays for `from`. With
 * VAT it is `true` for a customer who pays it, `false` for one who pays none, and
 * `"unknown"` before the first payment.
 */
export function previewOf(
  from?: PaidSubscription,
  vat?: boolean | "unknown",
): BillingActions["preview"] {
  const vatOf = (amount: number) => (vat === true ? Math.round((amount * VAT_PERCENT) / 100) : 0);
  return async (choice): Promise<PlanChangePreview> => {
    const amount = choice.plan === "team" ? 2000 * choice.seats : 2500;
    const atOnce =
      !from || (choice.plan === from.plan ? choice.seats > from.seats : choice.plan === "team");
    const now = from ? Math.round((amount - from.amount) / 2) : amount;
    const due = atOnce ? Math.max(now, 0) : 0;
    const credit = atOnce ? Math.max(-now, 0) : 0;
    return {
      ...choice,
      atOnce,
      startsAt: atOnce ? "2027-01-16T09:00:00Z" : PERIOD_END,
      dueNow: due + vatOf(due),
      creditUsed: 0,
      credit: credit + vatOf(credit),
      amount,
      currency: "usd",
      tax:
        vat === undefined
          ? undefined
          : { known: vat !== "unknown", due: vatOf(due), monthly: vatOf(amount) },
      prorationDate: 1_800_000_000,
    };
  };
}
