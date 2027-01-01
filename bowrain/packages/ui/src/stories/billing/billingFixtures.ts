import type {
  BillingAccount,
  BillingInvoice,
  PaidSubscription,
  PlanId,
  PlanPreview,
  Purchase,
} from "@neokapi/bowrain-client";
import { NO_PLAN } from "@neokapi/bowrain-client";
import type {
  BillingOverview,
  BillingPlanInfo,
  BillingPlansResponse,
  WorkspaceReadOnly,
} from "../../types/api";

// The amounts are examples. The server reads the real ones from Stripe.

export const PERIOD_END = "2027-02-01T09:00:00Z";
export const PERIOD_START = "2027-01-01T09:00:00Z";

const usd = (amount: number) => ({ amount, currency: "usd" });

export const pro: BillingPlanInfo = {
  id: "pro",
  name: "Pro",
  monthly_credits: 300_000,
  max_members: 1,
  max_markets: 25,
  max_brands: 3,
  purchasable: true,
  current: false,
  price: usd(900),
};

export const team: BillingPlanInfo = {
  id: "team",
  name: "Team",
  monthly_credits: 2_000_000,
  max_members: -1,
  max_markets: 25,
  max_brands: 3,
  purchasable: true,
  current: false,
  price: usd(4900),
};

/** A plan that is sold by hand. */
export const enterprise: BillingPlanInfo = {
  id: "enterprise",
  name: "Enterprise",
  monthly_credits: -1,
  max_members: -1,
  max_markets: -1,
  max_brands: -1,
  purchasable: false,
  current: false,
  price: null,
};

/** A plan with a price, for the calculations of this file. */
function priced(id: PlanId) {
  const { monthly_credits: credits, price } = id === pro.id ? pro : team;
  return { credits, price: price!.amount };
}

export const plans: BillingPlansResponse = {
  plans: [pro, team, enterprise],
  credit_pack: { credits: 1_000_000, purchasable: true, price: usd(1500) },
  publishable_key: "pk_test_story",
  trial: { days: 14, credits: 200_000 },
};

/** What a server that takes no payments sells. */
export const unsold: BillingPlansResponse = {
  plans: plans.plans.map((plan) => ({ ...plan, purchasable: false, price: null })),
  credit_pack: { ...plans.credit_pack, purchasable: false, price: null },
  publishable_key: "",
};

export const card = { brand: "visa", last4: "4242", expMonth: 4, expYear: 2030 };

export const invoices: BillingInvoice[] = [
  { id: "in_3", number: "BWR-0003", total: 6125, day: "2027-01-01" },
  { id: "in_2", number: "BWR-0002", total: 1875, day: "2026-12-17" },
  { id: "in_1", number: "BWR-0001", total: 6125, day: "2026-12-01" },
].map(({ day, ...invoice }) => ({
  ...invoice,
  status: "paid" as const,
  currency: "usd",
  createdAt: `${day}T09:00:00Z`,
  pageUrl: `https://invoice.stripe.com/i/${invoice.id}`,
}));

/** One purchase of each kind that a workspace with a paid plan can have. */
export const purchases: Purchase[] = [
  {
    id: "cs_1",
    kind: "credit_pack" as const,
    credits: 1_000_000,
    paid: 1875,
    usedCredits: 0,
    day: 12,
  },
  {
    id: "in_2",
    kind: "plan" as const,
    plan: "team",
    credits: 0,
    paid: 6125,
    amount: 4900,
    usedCredits: 400_000,
    day: 4,
  },
].map(({ day, ...purchase }) => ({
  amount: purchase.paid,
  ...purchase,
  currency: "usd",
  boughtAt: `2027-01-${String(day).padStart(2, "0")}T09:00:00Z`,
  withdrawUntil: `2027-01-${day + 14}T00:00:00`,
}));

export const trialPurchase: Purchase = {
  ...purchases[1],
  id: "sub_1",
  kind: "trial",
  paid: 0,
  amount: 0,
  usedCredits: 0,
};

export function overview(
  plan: BillingOverview["subscription"]["plan"],
  subscription: Partial<BillingOverview["subscription"]> = {},
): BillingOverview {
  const trial = subscription.status === "trialing";
  const sold = plans.plans.find((p) => p.id === plan && p.purchasable);
  // The server grants this number for a plan without a limit.
  const without = plan === NO_PLAN || trial ? 0 : 2 ** 62;
  const total = sold && !trial ? sold.monthly_credits : without;
  return {
    subscription: { plan, status: "active", ...subscription },
    credits: {
      creditsTotal: total,
      creditsUsed: total * 0.35,
      creditsRemaining: total * 0.65,
      from: PERIOD_START,
      nextAt: total === 0 || subscription.cancelAt ? undefined : PERIOD_END,
      until: total === 0 ? undefined : subscription.cancelAt,
    },
    spendableCredits: total === 0 ? 140_000 : total * 0.65,
    stripeSubscriptionId: plan === NO_PLAN || trial ? undefined : "sub_1",
    paymentOpen: true,
  };
}

/** The page of a workspace that accepts no changes, for `reason`. */
export function readOnly(reason: WorkspaceReadOnly["reason"]): BillingOverview {
  return { ...overview(NO_PLAN), readOnly: { reason, message: "" } };
}

const TRIAL_END = "2027-01-24T09:00:00Z";

/** A new workspace whose trial starts when its owner enters a card. */
export function offered(): BillingOverview {
  const view = readOnly("trial_offered");
  return {
    ...view,
    subscription: { ...view.subscription, status: "trial_offered" },
    spendableCredits: 0,
  };
}

/** What the server returns for a plan that starts with a trial. */
export async function trialPreview(plan: PlanId): Promise<PlanPreview> {
  return {
    ...(await planPreview(plan)),
    dueNow: 0,
    creditsNow: 200_000,
    trialEndsAt: TRIAL_END,
  };
}

/** The page of a trial with a card, before its first payment. */
export function trialWithCard(more: Partial<PaidSubscription> = {}) {
  const { cancelAt } = more;
  return {
    overview: {
      ...overview("team", { status: "trialing", trialEndsAt: TRIAL_END, cancelAt }),
      stripeSubscriptionId: "sub_1",
    },
    account: account(
      paid({
        status: "trialing",
        periodEnd: TRIAL_END,
        nextPayment: cancelAt ? undefined : { at: TRIAL_END, amount: 6125 },
        ...more,
      }),
    ),
  };
}

/** A trial whose card started another one before. The next credits are those of the plan. */
export function trialWithKnownCard(more: Partial<PaidSubscription> = {}) {
  const trial = trialWithCard(more);
  const credits = more.cancelAt
    ? { ...trial.overview.credits, nextAt: undefined }
    : { ...trial.overview.credits, nextAt: TRIAL_END };
  return {
    ...trial,
    overview: { ...trial.overview, credits, spendableCredits: 0, trialCredits: 0 },
  };
}

/** A subscription, to Team when `more` has no other plan. The next payment has 25 percent VAT. */
export function paid(more: Partial<PaidSubscription> = {}): PaidSubscription {
  const plan = more.plan ?? team.id;
  const { price } = priced(plan);
  return {
    plan,
    status: "active",
    amount: price,
    currency: "usd",
    periodEnd: PERIOD_END,
    nextPayment: { at: PERIOD_END, amount: price * 1.25 },
    ...more,
  };
}

export function account(subscription?: PaidSubscription): BillingAccount {
  return { subscription, card: subscription && card };
}

/** What the server returns for the first payment of a plan, whose VAT is not known yet. */
export async function planPreview(plan: PlanId): Promise<PlanPreview> {
  const { price, credits } = priced(plan);
  return {
    plan,
    atOnce: true,
    startsAt: "2027-01-16T09:00:00Z",
    dueNow: price,
    vatIncluded: false,
    credit: 0,
    creditsNow: credits,
    monthlyCredits: credits,
    amount: price,
    currency: "usd",
  };
}

/**
 * What the server returns for another plan, in the middle of a paid month: a higher one
 * starts at once, and a lower one at the end of the month.
 */
export async function changePreview(plan: PlanId): Promise<PlanPreview> {
  const preview = await planPreview(plan);
  return plan === pro.id
    ? { ...preview, atOnce: false, startsAt: PERIOD_END, dueNow: 0, creditsNow: 0 }
    : { ...preview, dueNow: 5563, vatIncluded: true, credit: 562 };
}
