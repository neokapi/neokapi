import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from "react";
import { ExternalLink } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  BILLING_REFUSALS,
  type BillingAccount,
  type BillingDetails,
  type BillingInvoice,
  type CompanyDetails,
  type PaidPlan,
  type PaidSubscription,
  type PaymentCard,
  type PaymentForm,
  type PaymentFormRequest,
  type PaymentOutcome,
  type PlanChangePreview,
  type PlanChoice,
} from "@neokapi/bowrain-client";
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  Card,
  CardContent,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  SectionHeading,
  Skeleton,
} from "@neokapi/ui-primitives";
import type { BillingOverview, BillingPlan, BillingPlansResponse } from "../../types/api";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { ApiError } from "../../errors/ApiError";
import { BillingDetailsDialog } from "./BillingDetailsDialog";
import { countryName } from "./countries";
import { formatCredits, formatDay, formatMoney, monthText } from "./format";
import { InvoiceTable } from "./InvoiceTable";
import { PaymentPanel, type PaymentFormProps } from "./PaymentPanel";
import { PlanChange } from "./PlanChange";
import { SubscriptionBadge } from "./SubscriptionBadge";
import { UsageBar } from "./UsageBar";

/** What the owner can do about the plan. Each one reads and changes the server. */
export interface BillingActions {
  preview: (choice: PlanChoice) => Promise<PlanChangePreview>;
  change: (confirmed: PlanChangePreview) => Promise<PaymentOutcome>;
  /** Ends the plan at the end of the paid period. */
  cancel: () => Promise<PaymentOutcome>;
  /** Undoes a cancellation and a change that has not started. */
  keep: () => Promise<PaymentOutcome>;
  /** Pays the open invoice with the card of the workspace. */
  pay: () => Promise<PaymentOutcome>;
  openForm: (request: PaymentFormRequest) => Promise<PaymentForm>;
  finishForm: (id: string) => Promise<PaymentOutcome>;
  /** Replaces the company on the invoices, or fails with what is not correct. */
  saveDetails: (details: CompanyDetails) => Promise<void>;
  /** Opens the confirmation of the card's bank, and fails when it is refused. */
  confirmWithBank: (clientSecret: string) => Promise<void>;
  /**
   * Reads the page's data again. With `settled` it reads them, for a limited
   * time, until no payment is open, and returns whether that is so.
   */
  refresh: (options?: { settled?: boolean }) => Promise<boolean>;
  /** Opens the page at Stripe for a plan, a credit pack, or the subscription. */
  openStripe: (page: PlanChoice | "credits" | "manage") => Promise<void>;
  /** Opens this page in the browser. */
  openInBrowser: () => Promise<void>;
}

/**
 * What a person can do on the page:
 *
 * - `page`: the owner changes the plan here.
 * - `stripe`: the owner changes it on Stripe's pages, because the server has no
 *   publishable key.
 * - `browser`: the owner changes it in the browser, from the desktop app.
 * - `member`: a member who is not the owner reads the plan.
 * - `unsold`: the server sells no plans.
 */
export type BillingMode = "page" | "stripe" | "browser" | "member" | "unsold";

export interface BillingViewProps {
  overview: BillingOverview;
  plans?: BillingPlansResponse;
  mode: BillingMode;
  /** Absent while it loads, and for a member who is not the owner. */
  account?: BillingAccount;
  /** Why the account could not be read. */
  accountError?: unknown;
  invoices?: BillingInvoice[];
  /** The plan that is selected first, such as the one chosen on the website. */
  wanted?: PaidPlan;
  /** The payment form that the bank of a card sent the owner back from. */
  returnedForm?: string;
  actions: BillingActions;
  /** The usage, below the invoices. */
  children?: ReactNode;
  /** The form in place of Stripe's, for a story or a test. */
  PaymentForm?: React.ComponentType<PaymentFormProps>;
}

const planNames: Record<BillingPlan, string> = {
  free: "Free",
  pro: "Pro",
  team: "Team",
  enterprise: "Enterprise",
};

interface Failure {
  title: string;
  error: unknown;
}

/** The Billing page below its title: the plan, a change of it, credits, invoices and usage. */
export function BillingView({
  overview,
  plans,
  mode,
  account,
  accountError,
  invoices,
  wanted,
  returnedForm,
  actions,
  children,
  PaymentForm,
}: BillingViewProps) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<Failure | null>(null);
  const [message, setMessage] = useState<string | null>(null);
  const [cancelling, setCancelling] = useState(false);
  const [editing, setEditing] = useState(false);
  const [payment, setPayment] = useState<PaymentFormRequest | null>(null);
  const [previewKey, setPreviewKey] = useState(0);
  const opener = useRef<HTMLElement | null>(null);
  const status = useRef<HTMLDivElement>(null);
  const ids = { plan: useId(), change: useId(), credits: useId(), invoices: useId() };

  const sub = account?.subscription;
  const inPage = mode === "page";
  const owner = mode === "page" || mode === "stripe" || mode === "browser";
  const settled = !sub || (!sub.cancelAt && !sub.scheduled && !sub.waiting && !unpaid(sub));
  const sold = (plans?.plans ?? []).filter((p) => p.purchasable);
  const addsVat = plans?.adds_vat ?? false;

  // The focus follows what happened: to the result, or back to the button that
  // opened the payment form.
  useEffect(() => {
    if (failure || message) status.current?.focus();
  }, [failure, message]);
  useEffect(() => {
    if (payment) return;
    opener.current?.focus();
    opener.current = null;
  }, [payment]);

  /** Runs one act, follows its payment, and reads the page again. */
  const run = useCallback(
    async (
      title: string,
      done: string,
      act: () => Promise<PaymentOutcome>,
      onRefused?: () => Promise<unknown>,
    ) => {
      setBusy(true);
      setFailure(null);
      setMessage(null);
      try {
        const outcome = await act();
        if (outcome.status === "confirm" && outcome.clientSecret) {
          try {
            await actions.confirmWithBank(outcome.clientSecret);
          } catch (error) {
            await onRefused?.();
            throw error;
          }
        }
        const complete = await actions.refresh({ settled: outcome.status !== "done" });
        setMessage(
          complete ? done : t("The payment is not complete yet. Look again in a few minutes"),
        );
      } catch (error) {
        if (isRefusal(error, "previewOutdated")) {
          setFailure({ title: t("The amount has changed. Look at it again"), error: null });
        } else if (isRefusal(error, "addressNeeded")) {
          setEditing(true);
        } else {
          setFailure({ title, error });
        }
        setPreviewKey((n) => n + 1);
        // The page shows what the server has, also after a failure.
        await actions.refresh().catch(() => {});
      } finally {
        setBusy(false);
      }
    },
    [actions],
  );

  const openPage = async (open: () => Promise<void>) => {
    setBusy(true);
    setFailure(null);
    try {
      await open();
    } catch (error) {
      if (isRefusal(error, "addressNeeded")) setEditing(true);
      else setFailure({ title: t("The page did not open"), error });
    } finally {
      setBusy(false);
    }
  };

  const openPayment = (request: PaymentFormRequest) => {
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setFailure(null);
    setMessage(null);
    setPayment(request);
  };

  const finished = (request: PaymentFormRequest | null, outcome: PaymentOutcome) =>
    run(
      outcome.status === "confirm"
        ? t("The payment did not go through")
        : t("The page could not be read again"),
      request ? paymentMessage(request) : t("The payment is complete"),
      () => Promise.resolve(outcome),
    );

  // The person comes back from the page of a bank, with the form to finish.
  const returned = useRef(returnedForm);
  useEffect(() => {
    const id = returned.current;
    returned.current = undefined;
    if (!id) return;
    void run(t("The payment did not go through"), t("The payment is complete"), () =>
      actions.finishForm(id),
    );
  }, [actions, run]);

  const confirmChange = (choice: PlanChoice, preview?: PlanChangePreview) => {
    if (!preview) return void openPage(() => actions.openStripe(choice));
    if (!sub) return openPayment({ kind: "plan", ...choice });
    void run(
      t("The plan did not change"),
      preview.atOnce
        ? t("You are on {plan}", { plan: planNames[choice.plan] })
        : t("Your plan changes on {day}", { day: formatDay(preview.startsAt) }),
      () => actions.change(preview),
      actions.keep,
    );
  };

  const keep = () =>
    void run(t("The change was not undone"), t("Your plan stays as it is"), actions.keep);
  const pay = () => void run(t("The payment did not go through"), t("Paid"), actions.pay);

  const detailsSaved = () => {
    setEditing(false);
    setPreviewKey((n) => n + 1);
    void run(t("The page could not be read again"), t("Your billing details are saved"), () =>
      Promise.resolve({ status: "done" }),
    );
  };

  const panel = (kind: PaymentFormRequest["kind"]) =>
    payment?.kind === kind &&
    plans?.publishable_key && (
      <PaymentPanel
        key={JSON.stringify(payment)}
        title={paymentTitle(payment)}
        summary={paymentSummary(payment, plans)}
        publishableKey={plans.publishable_key}
        open={() => actions.openForm(payment)}
        finish={actions.finishForm}
        onClose={() => setPayment(null)}
        onFinished={(outcome) => {
          opener.current = null;
          setPayment(null);
          void finished(payment, outcome);
        }}
        Form={PaymentForm}
      />
    );

  const credits = overview.credits;
  const hasAllowance = credits.creditsTotal > 0;
  const pack = plans?.credit_pack;

  return (
    <>
      <div
        ref={status}
        tabIndex={-1}
        className="outline-none empty:hidden"
        data-testid="billing-status"
      >
        {failure && <ErrorNotice error={failure.error} title={failure.title} />}
        {message && (
          <p role="status" className="rounded-lg bg-success/10 px-3 py-2 text-sm text-success">
            {message}
          </p>
        )}
      </div>

      {(sub?.openInvoice || (mode === "member" && failedPayment(overview))) && (
        <PaymentFailed
          amount={sub?.openInvoice && formatMoney(sub.openInvoice.amount, sub.currency)}
          busy={busy}
          onPay={inPage ? pay : undefined}
          onNewCard={inPage ? () => openPayment({ kind: "card" }) : undefined}
        />
      )}

      <section aria-labelledby={ids.plan} className="space-y-3">
        <div className="flex items-center justify-between gap-4">
          <SectionHeading>
            <span id={ids.plan}>{t("Your plan")}</span>
          </SectionHeading>
          {mode === "browser" && (
            <Button
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={() => void openPage(actions.openInBrowser)}
            >
              {t("Change in the browser")}
              <ExternalLink aria-hidden />
            </Button>
          )}
          {mode === "stripe" && hadSubscription(overview) && (
            <Button
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={() => void openPage(() => actions.openStripe("manage"))}
            >
              {t("Manage at Stripe")}
              <ExternalLink aria-hidden />
            </Button>
          )}
        </div>
        {accountError !== undefined && accountError !== null && (
          <ErrorNotice
            error={accountError}
            title={t("The payment details could not be read")}
            onRetry={() => void actions.refresh().catch(() => {})}
          />
        )}
        <Card>
          <CardContent>
            <dl className="divide-y divide-border">
              <Fact
                label={t("Plan")}
                action={
                  inPage &&
                  sub &&
                  !sub.cancelAt && (
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={busy}
                      onClick={() => setCancelling(true)}
                    >
                      {t("Cancel plan")}
                    </Button>
                  )
                }
              >
                <SubscriptionBadge
                  plan={overview.subscription.plan}
                  status={overview.subscription.status}
                />
              </Fact>
              {overview.subscription.status === "trialing" && overview.subscription.trialEndsAt && (
                <Fact label={t("Trial ends")}>{formatDay(overview.subscription.trialEndsAt)}</Fact>
              )}
              {sub ? (
                <PaidFacts
                  sub={sub}
                  addsVat={addsVat}
                  custodians={account.custodians}
                  perSeat={plans?.plans.find((p) => p.id === sub.plan)?.per_seat ?? false}
                  busy={busy}
                  onKeep={inPage ? keep : undefined}
                  onPay={inPage ? pay : undefined}
                />
              ) : (
                owner &&
                accountError == null &&
                account === undefined && (
                  <div className="py-3" aria-busy="true">
                    <Skeleton className="h-4 w-1/2" />
                  </div>
                )
              )}
              {account && (sub || account.card) && (
                <Fact
                  label={t("Card")}
                  action={
                    inPage && (
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={busy || payment?.kind === "card"}
                        onClick={() => openPayment({ kind: "card" })}
                      >
                        {account.card ? t("Change card") : t("Add card")}
                      </Button>
                    )
                  }
                >
                  {account.card ? <CardText card={account.card} /> : t("None")}
                </Fact>
              )}
              {account?.details && (
                <Fact
                  label={t("Billing details")}
                  action={
                    mode !== "browser" && (
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={busy}
                        aria-label={
                          account.details.addressNeeded ? undefined : t("Edit billing details")
                        }
                        onClick={() => setEditing(true)}
                      >
                        {account.details.addressNeeded ? t("Add address") : t("Edit")}
                      </Button>
                    )
                  }
                >
                  <DetailsText details={account.details} />
                </Fact>
              )}
              {mode === "member" && (
                <Fact label={t("Changes")}>{t("The workspace owner manages the plan")}</Fact>
              )}
              {mode === "unsold" && (
                <Fact label={t("Changes")}>{t("This server sells no plans")}</Fact>
              )}
            </dl>
          </CardContent>
        </Card>
        {panel("card")}
      </section>

      {(mode === "page" || mode === "stripe") &&
        account &&
        settled &&
        overview.subscription.plan !== "enterprise" &&
        sold.length > 0 && (
          <section aria-labelledby={ids.change} className="space-y-3">
            <SectionHeading>
              <span id={ids.change}>{sub ? t("Change plan") : t("Choose a plan")}</span>
            </SectionHeading>
            <PlanChange
              key={`${sub?.plan}/${sub?.seats}`}
              plans={sold}
              current={sub}
              addsVat={addsVat}
              custodians={account.custodians}
              wanted={sub ? undefined : wanted}
              previewKey={previewKey}
              onPreview={inPage ? actions.preview : undefined}
              onConfirm={confirmChange}
              onAddAddress={() => setEditing(true)}
              busy={busy || payment?.kind === "plan"}
            />
            {panel("plan")}
          </section>
        )}

      <section aria-labelledby={ids.credits} className="space-y-3">
        <SectionHeading>
          <span id={ids.credits}>{t("AI credits")}</span>
        </SectionHeading>
        <Card>
          <CardContent>
            <dl className="divide-y divide-border">
              {hasAllowance && (
                <Fact label={t("This month")}>
                  <UsageBar
                    creditsUsed={credits.creditsUsed}
                    creditsTotal={credits.creditsTotal}
                    resetsAt={new Date(credits.resetsAt)}
                  />
                </Fact>
              )}
              <Fact label={t("Credits left")}>
                <span className="tabular-nums">
                  {overview.subscription.plan === "enterprise"
                    ? t("Unlimited")
                    : formatCredits(overview.spendableCredits)}
                </span>
              </Fact>
              {pack?.purchasable && (mode === "page" || mode === "stripe") && (
                <Fact
                  label={t("Credit pack")}
                  help={t(
                    "The credits do not expire. The monthly and trial credits are used first.",
                  )}
                  action={
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={busy || payment?.kind === "credit_pack"}
                      onClick={() =>
                        inPage
                          ? openPayment({ kind: "credit_pack" })
                          : void openPage(() => actions.openStripe("credits"))
                      }
                    >
                      {t("Buy credits")}
                    </Button>
                  }
                >
                  {packText(pack, addsVat)}
                </Fact>
              )}
            </dl>
          </CardContent>
        </Card>
        {panel("credit_pack")}
      </section>

      {invoices && invoices.length > 0 && (
        <section aria-labelledby={ids.invoices} className="space-y-3">
          <SectionHeading>
            <span id={ids.invoices}>{t("Invoices")}</span>
          </SectionHeading>
          <Card>
            <CardContent>
              <InvoiceTable invoices={invoices} addsVat={addsVat} />
            </CardContent>
          </Card>
        </section>
      )}

      {children}

      {editing && (
        <BillingDetailsDialog
          details={account?.details}
          onSave={async (details) => {
            await actions.saveDetails(details);
            detailsSaved();
          }}
          onClose={() => setEditing(false)}
        />
      )}
      {sub && (
        <CancelDialog
          open={cancelling}
          sub={sub}
          onClose={() => setCancelling(false)}
          onCancel={() => {
            setCancelling(false);
            void run(t("The plan was not cancelled"), t("Your plan is cancelled"), actions.cancel);
          }}
        />
      )}
    </>
  );
}

function isRefusal(error: unknown, reason: keyof typeof BILLING_REFUSALS): boolean {
  return error instanceof ApiError && error.code === BILLING_REFUSALS[reason];
}

/** Whether the workspace has, or had, a subscription that Stripe's page shows. */
function hadSubscription(overview: BillingOverview): boolean {
  return overview.stripeSubscriptionId !== undefined || overview.subscription.status === "canceled";
}

function failedPayment(overview: BillingOverview): boolean {
  return overview.subscription.status === "past_due" || overview.subscription.status === "unpaid";
}

function unpaid(sub: PaidSubscription): boolean {
  return sub.openInvoice !== undefined || (sub.status !== "active" && sub.status !== "trialing");
}

/** One fact about the plan: its label, its value, and at most one act. */
function Fact({
  label,
  help,
  action,
  children,
}: {
  label: string;
  help?: string;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="grid gap-1 py-3 text-sm sm:grid-cols-[minmax(8rem,14rem)_minmax(0,1fr)_auto] sm:items-center sm:gap-6">
      <dt className="font-medium">{label}</dt>
      <dd className="min-w-0">
        {children}
        {help && <span className="block text-[11px] text-muted-foreground">{help}</span>}
      </dd>
      {action && <dd className="sm:justify-self-end">{action}</dd>}
    </div>
  );
}

function PaidFacts({
  sub,
  addsVat,
  custodians,
  perSeat,
  busy,
  onKeep,
  onPay,
}: {
  sub: PaidSubscription;
  addsVat: boolean;
  custodians: number;
  perSeat: boolean;
  busy: boolean;
  onKeep?: () => void;
  onPay?: () => void;
}) {
  const money = (amount: number) => formatMoney(amount, sub.currency);
  const undo = onKeep && (
    <Button variant="outline" size="sm" disabled={busy} onClick={onKeep}>
      {sub.cancelAt ? t("Keep {plan}", { plan: planNames[sub.plan] }) : t("Undo change")}
    </Button>
  );
  return (
    <>
      <Fact label={t("Price")}>
        <span className="tabular-nums">
          {monthText(formatMoney(sub.amount, sub.currency, true), addsVat)}
        </span>
      </Fact>
      {perSeat && (
        <Fact label={t("Custodian seats")}>
          {t("{taken} of {seats} taken", { taken: custodians, seats: sub.seats })}
        </Fact>
      )}
      {sub.nextPayment && (
        <Fact label={t("Next payment")}>
          <span className="tabular-nums">
            {[
              formatDay(sub.nextPayment.at),
              sub.nextPayment.tax
                ? t("{amount} incl. VAT", { amount: money(sub.nextPayment.amount) })
                : money(sub.nextPayment.amount),
            ].join(" · ")}
          </span>
        </Fact>
      )}
      {sub.cancelAt && (
        <Fact label={t("Ends")} action={undo}>
          {formatDay(sub.cancelAt)}
        </Fact>
      )}
      {sub.scheduled && (
        <Fact label={t("Changes on {day}", { day: formatDay(sub.scheduled.at) })} action={undo}>
          {changeText(sub.scheduled, money, addsVat)}
        </Fact>
      )}
      {sub.waiting && (
        <Fact
          label={t("Waits for payment")}
          action={
            onKeep && (
              <span className="flex gap-3">
                {undo}
                <Button size="sm" disabled={busy} onClick={onPay}>
                  {t("Pay")}
                </Button>
              </span>
            )
          }
        >
          {changeText(sub.waiting, money, addsVat)}
        </Fact>
      )}
    </>
  );
}

function changeText(
  change: { plan: BillingPlan; seats: number; amount: number },
  money: (amount: number) => string,
  addsVat: boolean,
): string {
  return [
    planNames[change.plan],
    change.plan === "team" && seatText(change.seats),
    monthText(money(change.amount), addsVat),
  ]
    .filter(Boolean)
    .join(" · ");
}

function seatText(count: number): string {
  return t("{count, plural, one {# seat} other {# seats}}", { count });
}

/** The company on the invoices, one fact on a line. */
function DetailsText({ details }: { details: BillingDetails }) {
  const { address } = details;
  const place = [
    address.line1,
    address.line2,
    [address.postalCode, address.city].filter(Boolean).join(" "),
    address.state,
    address.country && countryName(address.country),
  ].filter(Boolean);
  return (
    <span className="block" data-testid="billing-details">
      <span className="block">{details.name}</span>
      {place.length > 0 && <span className="block text-muted-foreground">{place.join(", ")}</span>}
      {details.taxNumber && (
        <span className="block text-muted-foreground tabular-nums">
          {t("Tax number {number}", { number: details.taxNumber })}
        </span>
      )}
      {details.addressNeeded && (
        <span className="block text-warning-ink">
          {t("The address is missing or not complete. The VAT depends on it.")}
        </span>
      )}
    </span>
  );
}

function CardText({ card }: { card: PaymentCard }) {
  const expiry =
    card.expMonth && card.expYear
      ? `${String(card.expMonth).padStart(2, "0")}/${card.expYear}`
      : undefined;
  return (
    <span className="flex flex-wrap items-baseline gap-x-3">
      <span className="capitalize">{card.brand.replace(/_/g, " ")}</span>
      {card.last4 && (
        <span className="tabular-nums">
          <span aria-hidden>•••• </span>
          <span className="sr-only">{t("ending in")} </span>
          {card.last4}
        </span>
      )}
      {expiry && (
        <span className="text-[11px] text-muted-foreground tabular-nums">
          {t("Expires {date}", { date: expiry })}
        </span>
      )}
    </span>
  );
}

function PaymentFailed({
  amount,
  busy,
  onPay,
  onNewCard,
}: {
  amount?: string;
  busy: boolean;
  onPay?: () => void;
  onNewCard?: () => void;
}) {
  return (
    <Alert variant="destructive" data-testid="payment-failed">
      <AlertTitle>
        {amount ? t("The payment of {amount} failed", { amount }) : t("The last payment failed")}
      </AlertTitle>
      <AlertDescription className="space-y-3">
        <p>{t("Without a payment the workspace moves to Free.")}</p>
        {onPay && onNewCard && (
          <div className="flex flex-wrap gap-3">
            <Button variant="outline" size="sm" disabled={busy} onClick={onNewCard}>
              {t("Use another card")}
            </Button>
            <Button size="sm" disabled={busy} onClick={onPay}>
              {amount ? t("Pay {amount}", { amount }) : t("Pay")}
            </Button>
          </div>
        )}
      </AlertDescription>
    </Alert>
  );
}

function CancelDialog({
  open,
  sub,
  onClose,
  onCancel,
}: {
  open: boolean;
  sub: PaidSubscription;
  onClose: () => void;
  onCancel: () => void;
}) {
  const plan = planNames[sub.plan];
  const paidUntil = !unpaid(sub) && sub.periodEnd ? formatDay(sub.periodEnd) : undefined;
  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("Cancel {plan}?", { plan })}</DialogTitle>
          <DialogDescription>
            {paidUntil
              ? t("You have {plan} until {day}. Then the workspace moves to Free.", {
                  plan,
                  day: paidUntil,
                })
              : t("The workspace moves to Free.")}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter className="gap-4">
          <Button variant="outline" onClick={onClose}>
            {t("Keep {plan}", { plan })}
          </Button>
          <Button variant="destructive" onClick={onCancel}>
            {t("Cancel plan")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function packText(pack: BillingPlansResponse["credit_pack"], addsVat: boolean): string {
  const credits = t("{credits} credits", { credits: formatCredits(pack.credits) });
  if (!pack.price) return credits;
  const amount = formatMoney(pack.price.amount, pack.price.currency, true);
  return `${credits} · ${addsVat ? t("{amount} excl. VAT", { amount }) : amount}`;
}

function paymentTitle(request: PaymentFormRequest): string {
  switch (request.kind) {
    case "plan":
      return t("Subscribe to {plan}", { plan: planNames[request.plan] });
    case "credit_pack":
      return t("Buy credits");
    case "card":
      return t("New card");
  }
}

function paymentSummary(
  request: PaymentFormRequest,
  plans: BillingPlansResponse,
): string | undefined {
  if (request.kind === "credit_pack") return packText(plans.credit_pack, plans.adds_vat ?? false);
  if (request.kind === "card") return undefined;
  const info = plans.plans.find((p) => p.id === request.plan);
  if (!info?.price) return undefined;
  const { amount, currency } = info.price;
  return [
    info.per_seat && seatText(request.seats),
    monthText(formatMoney(amount * request.seats, currency), plans.adds_vat ?? false),
  ]
    .filter(Boolean)
    .join(" · ");
}

function paymentMessage(request: PaymentFormRequest): string {
  switch (request.kind) {
    case "plan":
      return t("Paid. You are on {plan}", { plan: planNames[request.plan] });
    case "credit_pack":
      return t("Paid. The credits are in your workspace");
    case "card":
      return t("Your new card is saved");
  }
}
