// The paid plan of a workspace (/:ws/billing): what it costs, the next payment and
// the card. The price is for the workspace, with everybody in it. The server reads
// the payments from Stripe, which sells the plan and adds the VAT. This file maps
// its responses. An amount is in the smallest unit of its currency, such as cents.

/**
 * The id of a plan. The server has the list of the plans with their names, prices and
 * limits, so the app has no list of its own.
 */
export type PlanId = string;

/** The plan of a workspace without one. */
export const NO_PLAN: PlanId = "free";

/** The payment at the end of the paid period. */
export interface NextPayment {
  at: string;
  /** The total, with its VAT. */
  amount: number;
}

/** Another plan from the end of the paid period. */
export interface ScheduledPlan {
  plan: PlanId;
  at: string;
  /** The price per month, without VAT. */
  amount: number;
  currency: string;
}

/** Another plan that starts when its payment is complete. */
export interface WaitingPlan {
  plan: PlanId;
  /** The amount to pay, with its VAT. */
  due: number;
  /** The card's bank waits for the buyer to confirm the payment. */
  confirm: boolean;
  /** The time after which the change is dropped. */
  expiresAt: string;
}

/** The subscription a workspace pays for. */
export interface PaidSubscription {
  plan: PlanId;
  status: "active" | "trialing" | "past_due" | "unpaid" | "paused";
  /** The price per month, without VAT. */
  amount: number;
  currency: string;
  /** The end of the paid period. */
  periodEnd?: string;
  /** Absent when no payment follows, or when it could not be calculated. */
  nextPayment?: NextPayment;
  /** The date the plan ends, after a cancellation. */
  cancelAt?: string;
  /**
   * An invoice whose payment failed. With `confirm`, the payment waits until the
   * buyer confirms it at the bank.
   */
  openInvoice?: { amount: number; confirm?: boolean };
  scheduled?: ScheduledPlan;
  /** Its payment is not in `openInvoice`. */
  waiting?: WaitingPlan;
}

/** The card for the next payment. `brand` is the type of another payment method. */
export interface PaymentCard {
  brand: string;
  last4?: string;
  expMonth?: number;
  expYear?: number;
}

/** What the owner of a workspace reads about the paid plan. */
export interface BillingAccount {
  /** Absent for a workspace that pays for no plan. */
  subscription?: PaidSubscription;
  /** Absent when Stripe shares no card, also for a workspace that has one. */
  card?: PaymentCard;
}

export interface ServerBillingAccount {
  subscription?: {
    plan: PlanId;
    status: PaidSubscription["status"];
    amount: number;
    currency: string;
    period_end?: string;
    next_payment?: NextPayment | null;
    cancel_at?: string | null;
    open_invoice?: { amount: number; confirm?: boolean } | null;
    scheduled?: ScheduledPlan | null;
    waiting?: { plan: PlanId; due: number; confirm?: boolean; expires_at: string } | null;
  } | null;
  card?: { brand: string; last4?: string; exp_month?: number; exp_year?: number } | null;
}

export function billingAccountFromServer(body: ServerBillingAccount): BillingAccount {
  const sub = body.subscription;
  const card = body.card;
  const waiting = sub?.waiting;
  return {
    subscription: sub
      ? {
          plan: sub.plan,
          status: sub.status,
          amount: sub.amount,
          currency: sub.currency,
          periodEnd: sub.period_end,
          nextPayment: sub.next_payment ?? undefined,
          cancelAt: sub.cancel_at ?? undefined,
          openInvoice: sub.open_invoice ?? undefined,
          scheduled: sub.scheduled ?? undefined,
          waiting: waiting
            ? {
                plan: waiting.plan,
                due: waiting.due,
                confirm: waiting.confirm ?? false,
                expiresAt: waiting.expires_at,
              }
            : undefined,
        }
      : undefined,
    card: card
      ? { brand: card.brand, last4: card.last4, expMonth: card.exp_month, expYear: card.exp_year }
      : undefined,
  };
}

/**
 * What a plan costs the workspace, when it starts, and what it gives: the first plan, or
 * another one in place of the present one.
 */
export interface PlanPreview {
  plan: PlanId;
  /** The plan starts with the confirmation. Another one starts at `startsAt`. */
  atOnce: boolean;
  startsAt: string;
  /** The amount to pay today. It is 0 in a trial, and for a plan that starts later. */
  dueNow: number;
  /** `dueNow` has its VAT. For a first plan, the payment form adds it. */
  vatIncluded: boolean;
  /** The money for the rest of the month already paid. `dueNow` is less by it. */
  credit: number;
  /** The price per month, without VAT. */
  amount: number;
  currency: string;
  /** The AI credits that the workspace gets when the plan starts. */
  creditsNow: number;
  /** The AI credits of each month. */
  monthlyCredits: number;
  /** The end of a trial with a card, and the day of its first payment. */
  trialEndsAt?: string;
}

export interface ServerPlanPreview {
  plan: PlanId;
  at_once: boolean;
  starts_at: string;
  due_now: number;
  vat_included: boolean;
  credit: number;
  amount: number;
  currency: string;
  credits_now: number;
  monthly_credits: number;
  trial_ends_at?: string;
}

export function planPreviewFromServer(body: ServerPlanPreview): PlanPreview {
  return {
    plan: body.plan,
    atOnce: body.at_once,
    startsAt: body.starts_at,
    dueNow: body.due_now,
    vatIncluded: body.vat_included,
    credit: body.credit,
    amount: body.amount,
    currency: body.currency,
    creditsNow: body.credits_now,
    monthlyCredits: body.monthly_credits,
    trialEndsAt: body.trial_ends_at,
  };
}

/**
 * The body that makes the change which the owner confirmed. The server makes none that
 * costs more than the preview. `startNow` is the person's request for a start before the
 * days for a withdrawal are over, which the server needs when something is due.
 */
export function planChangeToServer(confirmed: PlanPreview, startNow: boolean) {
  return { plan: confirmed.plan, due_now: confirmed.dueNow, start_now: startNow };
}

/**
 * What is left to do for a payment: nothing, a confirmation in the page of the
 * card's bank with `clientSecret`, or a wait for its result.
 */
export interface PaymentOutcome {
  status: "done" | "confirm" | "processing";
  clientSecret?: string;
}

export interface ServerPaymentOutcome {
  status: PaymentOutcome["status"];
  client_secret?: string;
}

export function paymentOutcomeFromServer(body: ServerPaymentOutcome): PaymentOutcome {
  return { status: body.status, clientSecret: body.client_secret };
}

/**
 * What a payment form is for: the first payment of a plan, a credit pack, or a new
 * card for the paid plan. The form for a card takes no money.
 */
export type PaymentFormRequest = PurchaseRequest | { kind: "card" };

/** A payment form in which the owner buys something. */
export type PurchaseRequest = { kind: "plan"; plan: PlanId } | { kind: "credit_pack" };

/** What makes Stripe's form match the page around it. Stripe sets what is absent. */
export interface FormLook {
  /** The color behind the form, such as "#0f1117". */
  background?: string;
  /** The language of the page, such as "en". */
  language?: string;
}

/**
 * The body that opens a payment form. `startNow` is the person's request for a start before
 * the days for a withdrawal are over. The server needs it for every form but the one for a
 * card.
 */
export function paymentFormToServer(
  request: PaymentFormRequest,
  returnUrl: string,
  startNow: boolean,
  look?: FormLook,
) {
  const form = { kind: request.kind, return_url: returnUrl, start_now: startNow, look };
  return request.kind === "plan" ? { ...form, plan: request.plan } : form;
}

/** A payment form of Stripe that the page shows. */
export interface PaymentForm {
  id: string;
  clientSecret: string;
}

export interface ServerPaymentForm {
  id: string;
  client_secret: string;
}

export function paymentFormFromServer(body: ServerPaymentForm): PaymentForm {
  return { id: body.id, clientSecret: body.client_secret };
}

/** An invoice of the workspace. */
export interface BillingInvoice {
  id: string;
  number: string;
  status: "open" | "paid" | "uncollectible";
  /** The amount of the invoice. A credit is below zero. */
  total: number;
  currency: string;
  createdAt: string;
  /** Stripe's page of the invoice, with its PDF and its receipt. */
  pageUrl?: string;
}

export interface ServerBillingInvoice {
  id: string;
  number: string;
  status: BillingInvoice["status"];
  total: number;
  currency: string;
  /** Unix seconds. */
  created: number;
  hosted_url?: string;
}

export function billingInvoiceFromServer(body: ServerBillingInvoice): BillingInvoice {
  return {
    id: body.id,
    number: body.number,
    status: body.status,
    total: body.total,
    currency: body.currency,
    createdAt: new Date(body.created * 1000).toISOString(),
    pageUrl: body.hosted_url || undefined,
  };
}

/** Something that the workspace bought, and from which its owner can withdraw. */
export interface Purchase {
  id: string;
  /** `trial` is a subscription before its first payment, and `plan` one with it. */
  kind: "trial" | "plan" | "credit_pack";
  /** The plan that was bought. Absent for a credit pack. */
  plan?: PlanId;
  boughtAt: string;
  /** The last day for a withdrawal, as the start of that day where the person is. */
  withdrawUntil: string;
  /** The credits of a pack. */
  credits: number;
  /** What the customer paid and has not got back, with VAT. */
  paid: number;
  /** The part of it that comes back: without the price of `usedCredits`. */
  amount: number;
  currency: string;
  usedCredits: number;
}

export interface ServerPurchase {
  id: string;
  kind: Purchase["kind"];
  plan?: PlanId;
  bought_at: string;
  withdraw_until: string;
  credits?: number;
  paid: number;
  amount: number;
  currency: string;
  used_credits?: number;
}

export function purchaseFromServer(body: ServerPurchase): Purchase {
  return {
    id: body.id,
    kind: body.kind,
    plan: body.plan || undefined,
    boughtAt: body.bought_at,
    // A date without a time is midnight in UTC, which is the day before in America.
    withdrawUntil: `${body.withdraw_until}T00:00:00`,
    credits: body.credits ?? 0,
    paid: body.paid,
    amount: body.amount,
    currency: body.currency,
    usedCredits: body.used_credits ?? 0,
  };
}

/** Whether a withdrawal is complete, or the money follows later. */
export type WithdrawalStatus = "done" | "received";

/** The error codes that the Billing page handles. */
export const BILLING_REFUSALS = {
  /** The card's bank declined the payment. The message is for the owner. */
  cardDeclined: "card_declined",
  /** The plan costs more than the preview that the owner confirmed. */
  previewOutdated: "preview_outdated",
} as const;
