import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from "react";
import { ExternalLink } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  BILLING_REFUSALS,
  type BillingAccount,
  type BillingInvoice,
  type EditorSeats,
  type PaidSubscription,
  type PaymentCard,
  type PaymentForm,
  type PaymentFormRequest,
  type PaymentOutcome,
  type PlanChangePreview,
  type PlanChoice,
  type Purchase,
  type WithdrawalStatus,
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
import type {
  BillingOverview,
  BillingPlan,
  BillingPlansResponse,
  WorkspaceReadOnly,
} from "../../types/api";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { ApiError } from "../../errors/ApiError";
import { EditorList } from "./EditorList";
import { Fact } from "./Fact";
import { formatCredits, formatDay, formatMoney, isUnlimited, monthText } from "./format";
import { InvoiceTable } from "./InvoiceTable";
import { PaymentPanel, type PaymentFormProps } from "./PaymentPanel";
import { StartNow } from "./StartNow";
import { PlanChange, type SeatPlan } from "./PlanChange";
import { SellerNote } from "./SellerNote";
import { SubscriptionBadge } from "./SubscriptionBadge";
import { UsageBar } from "./UsageBar";
import { WithdrawSection } from "./WithdrawSection";

/** What the owner can do about the plan. Each one reads and changes the server. */
export interface BillingActions {
  preview: (choice: PlanChoice) => Promise<PlanChangePreview>;
  /** `startNow` is the person's request for an immediate start, which more seats need. */
  change: (confirmed: PlanChangePreview, startNow: boolean) => Promise<PaymentOutcome>;
  /** Ends the plan at the end of the paid period. */
  cancel: () => Promise<PaymentOutcome>;
  /** Undoes a cancellation and a change that has not started. */
  keep: () => Promise<PaymentOutcome>;
  /** Pays the open invoice with the card of the workspace. */
  pay: () => Promise<PaymentOutcome>;
  /** Withdraws from a purchase, given by its id. */
  withdraw: (purchaseId: string) => Promise<WithdrawalStatus>;
  /** Every form but the one for a card needs `startNow`. */
  openForm: (request: PaymentFormRequest, startNow: boolean) => Promise<PaymentForm>;
  finishForm: (id: string) => Promise<PaymentOutcome>;
  /** Opens the confirmation of the card's bank, and fails when it is refused. */
  confirmWithBank: (clientSecret: string) => Promise<void>;
  /**
   * Reads the page's data again. With `settled` it reads them, for a limited
   * time, until no payment is open, and returns whether that is so.
   */
  refresh: (options?: { settled?: boolean }) => Promise<boolean>;
  /** Opens the page at Stripe for a plan, a credit pack, or the subscription. */
  openStripe: (page: PlanChoice | "credits" | "manage", startNow: boolean) => Promise<void>;
  /** Opens this page in the browser. */
  openInBrowser: () => Promise<void>;
  /** Opens the members of the workspace with their roles. */
  openPeople: () => void;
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

/** A form of the page that was completed after a visit to a bank's page. */
export interface ReturnedForm {
  id: string;
  /** The form stored a card and took no money. */
  card: boolean;
}

export interface BillingViewProps {
  overview: BillingOverview;
  plans?: BillingPlansResponse;
  mode: BillingMode;
  /** Absent while it loads, and for a member who is not the owner. */
  account?: BillingAccount;
  /** Why the account could not be read. */
  accountError?: unknown;
  invoices?: BillingInvoice[];
  /** The purchases from which the owner can withdraw. */
  purchases?: Purchase[];
  /** The person who uses the page. */
  user?: { name?: string; email: string };
  /** The people who take a seat. Absent while they load. */
  seats?: EditorSeats;
  /** The form that the bank of a card sent the owner back from. */
  returnedForm?: ReturnedForm;
  actions: BillingActions;
  /** The usage, below the invoices. */
  children?: ReactNode;
  /** The form in place of Stripe's, for a story or a test. */
  PaymentForm?: React.ComponentType<PaymentFormProps>;
}

const planNames: Record<BillingPlan, string> = {
  free: "No plan",
  team: "Team",
  enterprise: "Enterprise",
};

/** The test card of Stripe that every payment accepts. */
const TEST_CARD = "4242 4242 4242 4242";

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
  purchases,
  user,
  seats,
  returnedForm,
  actions,
  children,
  PaymentForm,
}: BillingViewProps) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<Failure | null>(null);
  const [message, setMessage] = useState<string | null>(null);
  const [cancelling, setCancelling] = useState(false);
  const [payment, setPayment] = useState<PaymentFormRequest | null>(null);
  const [packAtStripe, setPackAtStripe] = useState(false);
  const [startNow, setStartNow] = useState(false);
  const [previewKey, setPreviewKey] = useState(0);
  const opener = useRef<HTMLElement | null>(null);
  const status = useRef<HTMLDivElement>(null);
  const ids = {
    plan: useId(),
    change: useId(),
    editors: useId(),
    credits: useId(),
    invoices: useId(),
  };

  const sub = account?.subscription;
  const inPage = mode === "page";
  const owner = mode === "page" || mode === "stripe" || mode === "browser";
  const settled = !sub || (!sub.cancelAt && !sub.scheduled && !sub.waiting && !unpaid(sub));
  const sold = plans?.plans.find((p): p is SeatPlan => p.purchasable && p.id === "team");
  // The trial of a new workspace starts when the owner enters a card.
  const offered = overview.subscription.status === "trial_offered";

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
      done: string | (() => string),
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
          !complete
            ? t("The payment is not complete yet. Look again in a few minutes")
            : typeof done === "string"
              ? done
              : done(),
        );
      } catch (error) {
        if (isRefusal(error, "previewOutdated")) {
          setFailure({ title: t("The amount has changed. Look at it again"), error: null });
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
      setFailure({ title: t("The page did not open"), error });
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
      request ? paymentMessage(request, offered) : t("Your purchase is complete"),
      () => Promise.resolve(outcome),
    );

  // The person comes back from the page of a bank, with the form to finish.
  const returned = useRef(returnedForm);
  useEffect(() => {
    const form = returned.current;
    returned.current = undefined;
    if (!form) return;
    void run(
      t("The payment did not go through"),
      form.card ? t("Your new card is saved") : t("Your purchase is complete"),
      () => actions.finishForm(form.id),
    );
  }, [actions, run]);

  const confirmChange = (
    choice: PlanChoice,
    preview: PlanChangePreview | undefined,
    startNow: boolean,
  ) => {
    if (!preview) return void openPage(() => actions.openStripe(choice, startNow));
    if (!sub) return openPayment({ kind: "plan", ...choice });
    void run(
      t("The plan did not change"),
      preview.atOnce
        ? t("{count, plural, one {You have # seat now} other {You have # seats now}}", {
            count: choice.seats,
          })
        : t("Your plan changes on {day}", { day: formatDay(preview.startsAt) }),
      () => actions.change(preview, startNow),
      actions.keep,
    );
  };

  const keep = () =>
    void run(t("The change was not undone"), t("Your plan stays as it is"), actions.keep);
  const pay = () => void run(t("The payment did not go through"), t("Paid"), actions.pay);

  const withdraw = (purchase: Purchase) => {
    let status: WithdrawalStatus = "done";
    void run(
      t("The withdrawal did not go through"),
      () =>
        status === "received"
          ? t(
              "You have withdrawn from the purchase. You get an email that confirms it. The rest of your money follows later.",
            )
          : t("You have withdrawn from the purchase. You get an email that confirms it."),
      async () => {
        status = await actions.withdraw(purchase.id);
        return { status: "done" };
      },
    );
  };

  const changeCard = () => openPayment({ kind: "card" });

  // The bank of the new card can decline an open invoice. The card is stored all the
  // same, so the form has nothing left to do.
  const declined = (error: unknown) => {
    if (!isRefusal(error, "cardDeclined")) return false;
    opener.current = null;
    setPayment(null);
    void run(t("Your new card is saved, and its bank declined the payment"), "", () =>
      Promise.reject(error),
    );
    return true;
  };

  const panel = (kind: PaymentFormRequest["kind"]) =>
    payment?.kind === kind &&
    plans?.publishable_key && (
      <PaymentPanel
        key={JSON.stringify(payment)}
        title={offered && payment.kind === "plan" ? t("Enter your card") : paymentTitle(payment)}
        summary={paymentSummary(payment, plans, sub, offered)}
        pays={kind !== "card"}
        publishableKey={plans.publishable_key}
        open={() => actions.openForm(payment, kind !== "card")}
        finish={actions.finishForm}
        onFailed={kind === "card" ? declined : undefined}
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
  const note = creditsNote(overview);
  const trial = overview.subscription.status === "trialing";
  const trialEndsAt = trial ? overview.subscription.trialEndsAt : undefined;
  const trialWithoutEnd = trial && !trialEndsAt && !overview.paymentOpen;
  const readOnly = overview.readOnly !== undefined;
  const pack = plans?.credit_pack;

  return (
    <>
      {overview.testMode && (
        <Alert data-testid="billing-test-mode">
          <AlertTitle>{t("Test mode")}</AlertTitle>
          <AlertDescription>
            {t(
              "This workspace pays with test cards, and no money is taken. Use the card number {card} with any later date and any three digits.",
              { card: TEST_CARD },
            )}
          </AlertDescription>
        </Alert>
      )}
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
          confirm={sub?.openInvoice?.confirm}
          readOnly={readOnly}
          busy={busy}
          onPay={inPage ? pay : undefined}
          onNewCard={inPage ? changeCard : undefined}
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
              onClick={() => void openPage(() => actions.openStripe("manage", false))}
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
                help={overview.readOnly && readOnlyText(owner, overview.readOnly.reason)}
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
                  status={
                    overview.subscription.plan === "free" ? undefined : overview.subscription.status
                  }
                />
              </Fact>
              {trialEndsAt && !sub?.cancelAt && (
                <Fact label={t("Trial ends")} help={afterTrialText(owner, overview)}>
                  {formatDay(trialEndsAt)}
                </Fact>
              )}
              {trialWithoutEnd && (
                <Fact label={t("Trial")}>
                  {t("Payment is not open yet. Until then, your trial does not end.")}
                </Fact>
              )}
              {sub ? (
                <PaidFacts
                  sub={sub}
                  editors={account.editors}
                  perSeat={plans?.plans.find((p) => p.id === sub.plan)?.per_seat ?? false}
                  busy={busy}
                  afterTrial={trialEndsAt && afterTrialText(owner, overview)}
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
              {sub && (
                <Fact
                  label={t("Card")}
                  action={
                    inPage && (
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={busy || payment?.kind === "card"}
                        onClick={changeCard}
                      >
                        {t("Change card")}
                      </Button>
                    )
                  }
                >
                  {account.card ? <CardText card={account.card} /> : t("Stored at Stripe")}
                </Fact>
              )}
              {mode === "member" && (
                <Fact label={t("Changes")}>{t("The workspace owner manages the plan")}</Fact>
              )}
              {mode === "unsold" && !trialWithoutEnd && (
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
        sold && (
          <section aria-labelledby={ids.change} className="space-y-3">
            <SectionHeading>
              <span id={ids.change}>
                {sub
                  ? t("Change the seats")
                  : offered
                    ? t("Start your trial")
                    : t("Subscribe to {plan}", { plan: sold.name })}
              </span>
            </SectionHeading>
            <PlanChange
              key={`${sub?.plan}/${sub?.seats}/${account.editors}`}
              plan={sold}
              current={sub}
              editors={account.editors}
              previewKey={previewKey}
              onPreview={inPage || sub ? actions.preview : undefined}
              onConfirm={confirmChange}
              onOpenPeople={actions.openPeople}
              trialDays={offered ? plans?.trial?.days : undefined}
              busy={busy || payment?.kind === "plan"}
            />
            {panel("plan")}
          </section>
        )}

      {seats && seats.editors.length > 0 && (
        <section aria-labelledby={ids.editors} className="space-y-3">
          <SectionHeading>
            <span id={ids.editors}>{t("Editors")}</span>
          </SectionHeading>
          <Card>
            <CardContent>
              <p className="text-[11px] text-muted-foreground">
                {t("Only editors take a seat. They may change the voice and the terms.")}
              </p>
              <EditorList seats={seats} />
            </CardContent>
          </Card>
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
                <Fact label={t("Monthly credits")}>
                  {isUnlimited(credits.creditsTotal) ? (
                    <span className="tabular-nums">
                      {t("{credits} credits used", { credits: formatCredits(credits.creditsUsed) })}
                    </span>
                  ) : (
                    <UsageBar
                      creditsUsed={credits.creditsUsed}
                      creditsTotal={credits.creditsTotal}
                      note={note}
                    />
                  )}
                </Fact>
              )}
              <Fact label={t("Credits left")} help={hasAllowance ? undefined : note}>
                <span className="tabular-nums">
                  {overview.subscription.plan === "enterprise"
                    ? t("Unlimited")
                    : formatCredits(overview.spendableCredits)}
                </span>
              </Fact>
              {/* A read-only workspace cannot use credits before it subscribes. */}
              {pack?.purchasable && !readOnly && (mode === "page" || mode === "stripe") && (
                <Fact
                  label={t("Credit pack")}
                  help={t(
                    "The credits do not expire. The monthly and trial credits are used first.",
                  )}
                  action={
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={busy || payment?.kind === "credit_pack" || packAtStripe}
                      onClick={() =>
                        inPage ? openPayment({ kind: "credit_pack" }) : setPackAtStripe(true)
                      }
                    >
                      {t("Buy credits")}
                    </Button>
                  }
                >
                  {packText(pack)}
                </Fact>
              )}
            </dl>
          </CardContent>
        </Card>
        {panel("credit_pack")}
        {packAtStripe && (
          <Card>
            <CardContent className="flex flex-wrap items-center justify-between gap-4">
              <div className="space-y-1">
                <SellerNote />
                <StartNow checked={startNow} onChange={setStartNow} disabled={busy} />
              </div>
              <Button
                disabled={busy || !startNow}
                onClick={() => void openPage(() => actions.openStripe("credits", startNow))}
              >
                {t("Pay at Stripe")}
              </Button>
            </CardContent>
          </Card>
        )}
      </section>

      {invoices && invoices.length > 0 && (
        <section aria-labelledby={ids.invoices} className="space-y-3">
          <SectionHeading>
            <span id={ids.invoices}>{t("Invoices")}</span>
          </SectionHeading>
          <Card>
            <CardContent>
              <InvoiceTable invoices={invoices} />
            </CardContent>
          </Card>
        </section>
      )}

      {owner && purchases && purchases.length > 0 && (
        <WithdrawSection purchases={purchases} user={user} busy={busy} onWithdraw={withdraw} />
      )}

      {children}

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

/** When the next credits of the plan come, or when the present ones end. */
function creditsNote(overview: BillingOverview): string | undefined {
  const { credits, subscription, trialCredits, stripeSubscriptionId } = overview;
  const next = nextCreditsNote(overview);
  if (subscription.status !== "trialing" || !stripeSubscriptionId || trialCredits !== 0)
    return next;
  const used = t("Your card started another trial before, and gives the trial credits once.");
  return next && !credits.until ? `${used} ${next}` : used;
}

function nextCreditsNote({ credits, subscription }: BillingOverview): string | undefined {
  if (credits.until) return t("Credits until {day}", { day: formatDay(credits.until) });
  if (credits.nextAt) return t("Next credits on {day}", { day: formatDay(credits.nextAt) });
  return subscription.status === "past_due" ? t("Next credits after the payment") : undefined;
}

/** What a workspace that accepts no changes needs, below the name of its plan. */
function readOnlyText(owner: boolean, reason: WorkspaceReadOnly["reason"]): string {
  if (reason === "payment_failed") {
    return t("The workspace is read-only until the open invoice is paid. Nothing is deleted.");
  }
  if (reason === "trial_offered") return t("The workspace is read-only until the trial starts.");
  if (reason === "too_many_editors") {
    return t("The workspace is read-only until each editor has a seat. Nothing is deleted.");
  }
  return owner
    ? t("The workspace is read-only until you subscribe. Nothing is deleted.")
    : t("The workspace is read-only until the owner subscribes. Nothing is deleted.");
}

/** What follows a trial, below the day it ends. A trial with a card goes on as the plan. */
function afterTrialText(owner: boolean, overview: BillingOverview): string {
  if (overview.stripeSubscriptionId && !overview.subscription.cancelAt) {
    return t("The plan goes on after that, with the first payment.");
  }
  return owner
    ? t("After that, the workspace is read-only until you subscribe. Nothing is deleted.")
    : t("After that, the workspace is read-only until the owner subscribes. Nothing is deleted.");
}

function failedPayment(overview: BillingOverview): boolean {
  return overview.subscription.status === "past_due" || overview.subscription.status === "unpaid";
}

function unpaid(sub: PaidSubscription): boolean {
  return sub.openInvoice !== undefined || (sub.status !== "active" && sub.status !== "trialing");
}

function PaidFacts({
  sub,
  editors,
  perSeat,
  busy,
  afterTrial,
  onKeep,
  onPay,
}: {
  sub: PaidSubscription;
  editors: number;
  perSeat: boolean;
  busy: boolean;
  /** What happens after the trial, while the workspace is in one. */
  afterTrial?: string;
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
          {monthText(formatMoney(sub.amount, sub.currency, true))}
        </span>
      </Fact>
      {perSeat && (
        <Fact label={t("Editor seats")}>
          {t("{taken} of {seats} taken", { taken: editors, seats: sub.seats })}
        </Fact>
      )}
      {sub.nextPayment && (
        <Fact label={sub.status === "trialing" ? t("First payment") : t("Next payment")}>
          <span className="tabular-nums">
            {t("{amount} in total on {day}", {
              amount: money(sub.nextPayment.amount),
              day: formatDay(sub.nextPayment.at),
            })}
          </span>
        </Fact>
      )}
      {sub.cancelAt && (
        <Fact label={afterTrial ? t("Trial ends") : t("Ends")} help={afterTrial} action={undo}>
          {formatDay(sub.cancelAt)}
        </Fact>
      )}
      {sub.scheduled && (
        <Fact label={t("Changes on {day}", { day: formatDay(sub.scheduled.at) })} action={undo}>
          {changeText(sub.scheduled, money)}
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
          {changeText(sub.waiting, money)}
        </Fact>
      )}
    </>
  );
}

function changeText(
  change: { plan: BillingPlan; seats: number; amount: number },
  money: (amount: number) => string,
): string {
  return [
    planNames[change.plan],
    change.plan === "team" && seatText(change.seats),
    monthText(money(change.amount)),
  ]
    .filter(Boolean)
    .join(" · ");
}

function seatText(count: number): string {
  return t("{count, plural, one {# seat} other {# seats}}", { count });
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
  confirm = false,
  readOnly,
  busy,
  onPay,
  onNewCard,
}: {
  amount?: string;
  /** The payment waits until the buyer confirms it at the bank. */
  confirm?: boolean;
  readOnly: boolean;
  busy: boolean;
  onPay?: () => void;
  onNewCard?: () => void;
}) {
  const title = !amount
    ? t("The last payment failed")
    : confirm
      ? t("The payment of {amount} needs a confirmation", { amount })
      : t("The payment of {amount} failed", { amount });
  const payText = !amount
    ? t("Pay")
    : confirm
      ? t("Confirm the payment")
      : t("Pay {amount}", { amount });
  return (
    <Alert variant="destructive" data-testid="payment-failed">
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription className="space-y-3">
        {confirm && onPay && <p>{t("A window of your bank opens, where you confirm it.")}</p>}
        {!readOnly && (
          <p>
            {t(
              "Without a payment, the workspace becomes read-only. New monthly credits are added after the payment.",
            )}
          </p>
        )}
        {onPay && <SellerNote />}
        {onPay && onNewCard && (
          <div className="flex flex-wrap gap-3">
            <Button variant="outline" size="sm" disabled={busy} onClick={onNewCard}>
              {t("Use another card")}
            </Button>
            <Button size="sm" disabled={busy} onClick={onPay}>
              {payText}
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
  const trial = sub.status === "trialing";
  const paidUntil = !unpaid(sub) && sub.periodEnd ? formatDay(sub.periodEnd) : undefined;
  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("Cancel {plan}?", { plan })}</DialogTitle>
          <DialogDescription>
            {paidUntil
              ? trial
                ? t(
                    "Your trial goes on until {day}, and you pay nothing. After that, the workspace is read-only until you subscribe. Nothing is deleted.",
                    { day: paidUntil },
                  )
                : t(
                    "You have {plan} until {day}. After that, the workspace is read-only until you subscribe again. Nothing is deleted.",
                    { plan, day: paidUntil },
                  )
              : t(
                  "The workspace becomes read-only now, until you subscribe again. Nothing is deleted.",
                )}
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

function packText(pack: BillingPlansResponse["credit_pack"]): string {
  const credits = t("{credits} credits", { credits: formatCredits(pack.credits) });
  if (!pack.price) return credits;
  const amount = formatMoney(pack.price.amount, pack.price.currency, true);
  return `${credits} · ${t("{amount} plus VAT", { amount })}`;
}

function paymentTitle(request: PaymentFormRequest): string {
  switch (request.kind) {
    case "plan":
      return t("Pay for {plan}", { plan: planNames[request.plan] });
    case "credit_pack":
      return t("Buy credits");
    case "card":
      return t("New card");
  }
}

function paymentSummary(
  request: PaymentFormRequest,
  plans: BillingPlansResponse,
  sub?: PaidSubscription,
  offered = false,
): string | undefined {
  if (request.kind === "credit_pack") return packText(plans.credit_pack);
  if (request.kind === "card") {
    return sub?.openInvoice
      ? t("It pays the open {amount} at once, and each payment after that.", {
          amount: formatMoney(sub.openInvoice.amount, sub.currency),
        })
      : t("It pays from the next payment. You pay nothing now.");
  }
  const info = plans.plans.find((p) => p.id === request.plan);
  if (!info?.price) return undefined;
  const { amount, currency } = info.price;
  return [
    seatText(request.seats),
    offered &&
      plans.trial &&
      t("{days} days for {amount}", {
        days: plans.trial.days,
        amount: formatMoney(0, currency, true),
      }),
    offered
      ? t("then {price}", { price: monthText(formatMoney(amount * request.seats, currency)) })
      : monthText(formatMoney(amount * request.seats, currency)),
  ]
    .filter(Boolean)
    .join(" · ");
}

function paymentMessage(request: PaymentFormRequest, offered: boolean): string {
  switch (request.kind) {
    case "plan":
      if (offered) return t("Your trial has started");
      return t("Paid. You are on {plan}", { plan: planNames[request.plan] });
    case "credit_pack":
      return t("Paid. The credits are in your workspace");
    case "card":
      return t("Your new card is saved");
  }
}
