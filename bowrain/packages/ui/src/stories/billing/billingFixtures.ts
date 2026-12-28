import type {
  BillingAccount,
  BillingInvoice,
  EditorSeats,
  PaidSubscription,
  PlanChangePreview,
  WorkspaceEditor,
} from "@neokapi/bowrain-client";
import type { BillingActions } from "../../components/billing/BillingView";
import type { BillingOverview, BillingPlansResponse, WorkspaceReadOnly } from "../../types/api";

// The amounts are examples. The server reads the real ones from Stripe.

export const PERIOD_END = "2027-02-01T09:00:00Z";
export const MONTH_END = new Date(Date.now() + 12 * 24 * 60 * 60 * 1000).toISOString();

/** The price and the credits of one editor on Team. */
const SEAT = { price: 2000, credits: 3_000_000 };

export const plans: BillingPlansResponse = {
  plans: [
    {
      id: "team",
      name: "Team",
      monthly_credits: SEAT.credits,
      max_markets: 25,
      max_brands: 3,
      max_editors: -1,
      per_seat: true,
      min_seats: 1,
      purchasable: true,
      current: false,
      price: { amount: SEAT.price, currency: "usd" },
    },
  ],
  credit_pack: { credits: 500_000, purchasable: true, price: { amount: 500, currency: "usd" } },
  publishable_key: "pk_test_story",
};

/** What a server that takes no payments sells. */
export const unsold: BillingPlansResponse = {
  plans: plans.plans.map((plan) => ({ ...plan, purchasable: false, price: null })),
  credit_pack: { ...plans.credit_pack, purchasable: false, price: null },
  publishable_key: "",
};

export const card = { brand: "visa", last4: "4242", expMonth: 4, expYear: 2030 };

export const invoices: BillingInvoice[] = [
  { id: "in_3", number: "BWR-0003", total: 7500, day: "2027-01-01" },
  { id: "in_2", number: "BWR-0002", total: 1240, day: "2026-12-17" },
  { id: "in_1", number: "BWR-0001", total: 5000, day: "2026-12-01" },
].map(({ day, ...invoice }) => ({
  ...invoice,
  status: "paid" as const,
  currency: "usd",
  createdAt: `${day}T09:00:00Z`,
  pageUrl: `https://invoice.stripe.com/i/${invoice.id}`,
}));

const people: WorkspaceEditor[] = [
  { userId: "u-1", name: "Mika Aaltonen", role: "owner", projects: [] },
  {
    userId: "u-2",
    name: "Tove Lund",
    projects: [{ projectId: "p-1", projectName: "Website", role: "Project Admin" }],
  },
  { userId: "u-3", name: "Ada Okafor", role: "admin", projects: [] },
  {
    userId: "u-4",
    name: "Jonas Weber",
    projects: [
      { projectId: "p-1", projectName: "Website", role: "Project Admin", team: "Brand" },
      { projectId: "p-2", projectName: "Help centre", role: "Project Admin", team: "Brand" },
    ],
  },
];

/** The first `count` editors of a workspace with `paidSeats`. */
export function editorSeats(count: number, more: Partial<EditorSeats> = {}): EditorSeats {
  return { editors: people.slice(0, count), trial: false, roles: ["owner", "admin"], ...more };
}

export function overview(
  plan: BillingOverview["subscription"]["plan"],
  subscription: Partial<BillingOverview["subscription"]> = {},
): BillingOverview {
  const trial = subscription.status === "trialing";
  const seats = subscription.seatCount ?? 1;
  const total = plan === "team" && !trial ? SEAT.credits * seats : 0;
  return {
    subscription: { plan, status: "active", seatCount: seats, ...subscription },
    credits: {
      creditsTotal: total,
      creditsUsed: total * 0.35,
      creditsRemaining: total * 0.65,
      resetsAt: MONTH_END,
    },
    spendableCredits: total === 0 ? 140_000 : total * 0.65,
    stripeSubscriptionId: plan === "free" || trial ? undefined : "sub_1",
    paymentOpen: true,
  };
}

/** The page of a workspace that accepts no changes, for `reason`. */
export function readOnly(reason: WorkspaceReadOnly["reason"]): BillingOverview {
  return { ...overview("free"), readOnly: { reason, message: "" } };
}

/** A subscription to Team. The next payment has 25 percent VAT in it. */
export function paid(more: Partial<PaidSubscription> = {}): PaidSubscription {
  const seats = more.seats ?? 1;
  const amount = SEAT.price * seats;
  return {
    plan: "team",
    status: "active",
    seats,
    amount,
    currency: "usd",
    periodEnd: PERIOD_END,
    nextPayment: { at: PERIOD_END, amount: amount * 1.25 },
    ...more,
  };
}

export function account(subscription?: PaidSubscription, editors = 1): BillingAccount {
  return { subscription, card: subscription && card, editors };
}

/**
 * What the server returns for a change of a workspace that pays for `from`, half
 * of the month before the next payment. Stripe adds 25 percent VAT to the amount
 * of today. Before the first payment the VAT is not known.
 */
export function previewOf(from?: PaidSubscription): BillingActions["preview"] {
  return async (choice): Promise<PlanChangePreview> => {
    const amount = SEAT.price * choice.seats;
    const monthlyCredits = SEAT.credits * choice.seats;
    const added = choice.seats - (from?.seats ?? 0);
    const atOnce = added > 0;
    return {
      ...choice,
      atOnce,
      startsAt: atOnce ? "2027-01-16T09:00:00Z" : PERIOD_END,
      dueNow: !atOnce ? 0 : from ? (SEAT.price * added * 1.25) / 2 : amount,
      creditUsed: 0,
      credit: 0,
      creditsNow: !atOnce ? 0 : from ? (SEAT.credits * added) / 2 : monthlyCredits,
      monthlyCredits,
      amount,
      currency: "usd",
      prorationDate: 1_800_000_000,
    };
  };
}
