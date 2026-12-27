// The paid plan of a workspace (/:ws/billing): what it costs, the next payment,
// the card, and a change with its price. The server reads them from Stripe and
// sets what a change costs and when it starts. This file maps its responses. An
// amount is in the smallest unit of its currency, such as cents.

/** A plan with a price that the owner subscribes to in the app. */
export type PaidPlan = "pro" | "team";

/** A plan of a workspace. */
export type PlanId = "free" | PaidPlan | "enterprise";

/** The payment at the end of the paid period. */
export interface NextPayment {
  at: string;
  amount: number;
}

/** A change that starts at the end of the paid period. */
export interface PlannedPlanChange {
  plan: PlanId;
  seats: number;
  /** The price per month after the change, for all seats. */
  amount: number;
  at: string;
}

/** A change that starts when its payment is complete. */
export interface WaitingPlanChange {
  plan: PlanId;
  seats: number;
  amount: number;
  expiresAt: string;
}

/** The subscription a workspace pays for. */
export interface PaidSubscription {
  plan: PlanId;
  status: "active" | "trialing" | "past_due" | "unpaid" | "paused";
  seats: number;
  /** The price per month, for all seats. */
  amount: number;
  currency: string;
  /** The end of the paid period. */
  periodEnd?: string;
  /** Absent when no payment follows, or when it could not be calculated. */
  nextPayment?: NextPayment;
  /** The date the plan ends, after a cancellation. */
  cancelAt?: string;
  scheduled?: PlannedPlanChange;
  waiting?: WaitingPlanChange;
  /** An invoice whose payment failed. */
  openInvoice?: { amount: number };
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
  card?: PaymentCard;
  /** The members who take a paid seat now. */
  custodians: number;
}

export interface ServerBillingAccount {
  subscription?: {
    plan: PlanId;
    status: PaidSubscription["status"];
    seats: number;
    amount: number;
    currency: string;
    period_end?: string;
    next_payment?: NextPayment | null;
    cancel_at?: string | null;
    scheduled?: PlannedPlanChange | null;
    waiting?: { plan: PlanId; seats: number; amount: number; expires_at: string } | null;
    open_invoice?: { amount: number } | null;
  } | null;
  card?: { brand: string; last4?: string; exp_month?: number; exp_year?: number } | null;
  custodians?: number;
}

export function billingAccountFromServer(body: ServerBillingAccount): BillingAccount {
  const sub = body.subscription;
  const card = body.card;
  return {
    subscription: sub
      ? {
          plan: sub.plan,
          status: sub.status,
          seats: sub.seats,
          amount: sub.amount,
          currency: sub.currency,
          periodEnd: sub.period_end,
          nextPayment: sub.next_payment ?? undefined,
          cancelAt: sub.cancel_at ?? undefined,
          scheduled: sub.scheduled ?? undefined,
          waiting: sub.waiting
            ? {
                plan: sub.waiting.plan,
                seats: sub.waiting.seats,
                amount: sub.waiting.amount,
                expiresAt: sub.waiting.expires_at,
              }
            : undefined,
          openInvoice: sub.open_invoice ?? undefined,
        }
      : undefined,
    card: card
      ? { brand: card.brand, last4: card.last4, expMonth: card.exp_month, expYear: card.exp_year }
      : undefined,
    custodians: body.custodians ?? 0,
  };
}

/** A plan and its seats. A plan without a price per seat has one seat. */
export interface PlanChoice {
  plan: PaidPlan;
  seats: number;
}

/** What a change costs and when it starts. */
export interface PlanChangePreview extends PlanChoice {
  /** The change starts when it is confirmed and paid. Another one starts at `startsAt`. */
  atOnce: boolean;
  startsAt: string;
  /** The amount to pay for the change to start. */
  dueNow: number;
  /** An amount already paid that lowers the next payments. */
  credit: number;
  /** The price per month after the change, for all seats. */
  amount: number;
  currency: string;
  /** The time the amounts are for. The change needs it to cost the same. */
  prorationDate: number;
}

export interface ServerPlanChangePreview extends PlanChoice {
  at_once: boolean;
  starts_at: string;
  due_now: number;
  credit: number;
  amount: number;
  currency: string;
  proration_date: number;
}

export function planChangePreviewFromServer(body: ServerPlanChangePreview): PlanChangePreview {
  return {
    plan: body.plan,
    seats: body.seats,
    atOnce: body.at_once,
    startsAt: body.starts_at,
    dueNow: body.due_now,
    credit: body.credit,
    amount: body.amount,
    currency: body.currency,
    prorationDate: body.proration_date,
  };
}

/** The body that makes a change as the owner confirmed it. */
export function planChangeToServer(confirmed: PlanChangePreview) {
  return {
    plan: confirmed.plan,
    seats: confirmed.seats,
    proration_date: confirmed.prorationDate,
    due_now: confirmed.dueNow,
  };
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

/** What a payment form is for: the first payment of a plan, a credit pack, or a new card. */
export type PaymentFormRequest =
  | ({ kind: "plan" } & PlanChoice)
  | { kind: "credit_pack" }
  | { kind: "card" };

/** The body that opens a payment form. */
export function paymentFormToServer(request: PaymentFormRequest, returnUrl: string) {
  return request.kind === "plan"
    ? { kind: request.kind, plan: request.plan, seats: request.seats, return_url: returnUrl }
    : { kind: request.kind, return_url: returnUrl };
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
  /** The address of the PDF. */
  pdfUrl?: string;
}

export interface ServerBillingInvoice {
  id: string;
  number: string;
  status: BillingInvoice["status"];
  total: number;
  currency: string;
  /** Unix seconds. */
  created: number;
  invoice_pdf?: string;
}

export function billingInvoiceFromServer(body: ServerBillingInvoice): BillingInvoice {
  return {
    id: body.id,
    number: body.number,
    status: body.status,
    total: body.total,
    currency: body.currency,
    createdAt: new Date(body.created * 1000).toISOString(),
    pdfUrl: body.invoice_pdf || undefined,
  };
}

/** The error codes that the Billing page handles. */
export const BILLING_REFUSALS = {
  /** The card's bank declined the payment. The message is for the owner. */
  cardDeclined: "card_declined",
  /** The amount changed after the preview, or the preview is too old. */
  previewOutdated: "preview_outdated",
} as const;
