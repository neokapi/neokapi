// The paid plan of a workspace (/:ws/billing): what it costs, the next payment,
// the card, the editors who take its seats, and a change with its price. The
// server reads the payments from Stripe, which sells the plan and adds the VAT,
// and sets when a change starts. This file maps its responses. An amount is in
// the smallest unit of its currency, such as cents.

/** A plan with a price that the owner subscribes to in the app. */
export type PaidPlan = "team";

/** A plan of a workspace. `free` is the value of a workspace without a plan. */
export type PlanId = "free" | PaidPlan | "enterprise";

/** The payment at the end of the paid period. */
export interface NextPayment {
  at: string;
  /** The total, with its VAT. */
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
  /** The price per month, for all seats and without VAT. */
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
  /**
   * An invoice whose payment failed. With `confirm`, the payment waits until the
   * buyer confirms it at the bank.
   */
  openInvoice?: { amount: number; confirm?: boolean };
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
  /** The number of editors, each of whom takes a seat. */
  editors: number;
}

/** The people who take an editor's seat, and the seats that the workspace pays for. */
export interface EditorSeats {
  editors: WorkspaceEditor[];
  /** The seats the workspace pays for. Absent for one that pays for none, such as in a trial. */
  paidSeats?: number;
  /**
   * The smaller number of seats from the next period on. Absent when no such change
   * is planned. A new editor needs a seat in it already.
   */
  plannedSeats?: number;
  /** The workspace is in the trial, in which a seat costs nothing. */
  trial: boolean;
  /** The workspace roles that make a person an editor. */
  roles: string[];
}

/** A person who may change the voice or the terms, with the roles that allow it. */
export interface WorkspaceEditor {
  userId: string;
  name: string;
  /** The workspace role that allows it. Absent when only project roles do. */
  role?: string;
  projects: { projectId: string; projectName: string; role: string; team?: string }[];
}

export interface ServerEditorSeats {
  editors?: {
    user_id: string;
    name: string;
    role?: string;
    projects?: { project_id: string; project_name: string; role: string; team?: string }[];
  }[];
  paid_seats?: number | null;
  planned_seats?: number | null;
  trial?: boolean;
  roles?: string[];
}

export function editorSeatsFromServer(body: ServerEditorSeats): EditorSeats {
  return {
    editors: (body.editors ?? []).map((e) => ({
      userId: e.user_id,
      name: e.name,
      role: e.role || undefined,
      projects: (e.projects ?? []).map((p) => ({
        projectId: p.project_id,
        projectName: p.project_name,
        role: p.role,
        team: p.team || undefined,
      })),
    })),
    paidSeats: body.paid_seats ?? undefined,
    plannedSeats: body.planned_seats ?? undefined,
    trial: body.trial ?? false,
    roles: body.roles ?? [],
  };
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
    open_invoice?: { amount: number; confirm?: boolean } | null;
  } | null;
  card?: { brand: string; last4?: string; exp_month?: number; exp_year?: number } | null;
  editors?: number;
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
    editors: body.editors ?? 0,
  };
}

/** A plan and its seats. */
export interface PlanChoice {
  plan: PaidPlan;
  seats: number;
}

/** What a change costs and when it starts. */
export interface PlanChangePreview extends PlanChoice {
  /** The change starts when it is confirmed and paid. Another one starts at `startsAt`. */
  atOnce: boolean;
  startsAt: string;
  /** The amount to pay for the change to start, with its VAT. */
  dueNow: number;
  /** The part of the change that a credit from before pays. */
  creditUsed: number;
  /** An amount already paid that lowers the next payments, with its VAT. */
  credit: number;
  /** The AI credits that the workspace gets when the change starts. */
  creditsNow: number;
  /** The AI credits of each month after the change. */
  monthlyCredits: number;
  /** The price per month after the change, for all seats and without VAT. */
  amount: number;
  currency: string;
  /** The time the amounts are for. The change needs it to cost the same. */
  prorationDate: number;
  /** The end of a trial with a card, and the day of its first payment. */
  trialEndsAt?: string;
}

export interface ServerPlanChangePreview extends PlanChoice {
  at_once: boolean;
  starts_at: string;
  due_now: number;
  credit_used?: number;
  credit: number;
  credits_now?: number;
  monthly_credits?: number;
  amount: number;
  currency: string;
  proration_date: number;
  trial_ends_at?: string;
}

export function planChangePreviewFromServer(body: ServerPlanChangePreview): PlanChangePreview {
  return {
    plan: body.plan,
    seats: body.seats,
    atOnce: body.at_once,
    startsAt: body.starts_at,
    dueNow: body.due_now,
    creditUsed: body.credit_used ?? 0,
    credit: body.credit,
    creditsNow: body.credits_now ?? 0,
    monthlyCredits: body.monthly_credits ?? 0,
    amount: body.amount,
    currency: body.currency,
    prorationDate: body.proration_date,
    trialEndsAt: body.trial_ends_at,
  };
}

/** The body that makes a change as the owner confirmed it. */
/**
 * The body of a change. `startNow` is the person's request for a start before the days for
 * a withdrawal are over, which the server needs for more seats.
 */
export function planChangeToServer(confirmed: PlanChangePreview, startNow: boolean) {
  return {
    plan: confirmed.plan,
    seats: confirmed.seats,
    proration_date: confirmed.prorationDate,
    due_now: confirmed.dueNow,
    start_now: startNow,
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

/**
 * What a payment form is for: the first payment of a plan, a credit pack, or a new
 * card for the paid plan. The form for a card takes no money.
 */
export type PaymentFormRequest = PurchaseRequest | { kind: "card" };

/** A payment form in which the owner buys something. */
export type PurchaseRequest = ({ kind: "plan" } & PlanChoice) | { kind: "credit_pack" };

/** What makes Stripe's form match the page around it. Stripe sets what is absent. */
export interface FormLook {
  /** The color behind the form, such as "#0f1117". */
  background?: string;
  /** The language of the page, such as "en". */
  language?: string;
}

/**
 * The body that opens a payment form. The server needs `startNow` (planChangeToServer) for
 * every form but the one for a card.
 */
export function paymentFormToServer(
  request: PaymentFormRequest,
  returnUrl: string,
  startNow: boolean,
  look: FormLook = {},
) {
  const form = { kind: request.kind, return_url: returnUrl, start_now: startNow, look };
  return request.kind === "plan" ? { ...form, plan: request.plan, seats: request.seats } : form;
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
  /**
   * `trial` is a subscription before its first payment, `plan` one with it, and `seats`
   * are seats that were added to it.
   */
  kind: "trial" | "plan" | "seats" | "credit_pack";
  boughtAt: string;
  /** The last day for a withdrawal, as the start of that day where the person is. */
  withdrawUntil: string;
  /** The seats of the subscription, or the number that was added. */
  seats: number;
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
  bought_at: string;
  withdraw_until: string;
  seats?: number;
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
    boughtAt: body.bought_at,
    // A date without a time is midnight in UTC, which is the day before in America.
    withdrawUntil: `${body.withdraw_until}T00:00:00`,
    seats: body.seats ?? 0,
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
  /** The amount changed after the preview, or the preview is too old. */
  previewOutdated: "preview_outdated",
} as const;
