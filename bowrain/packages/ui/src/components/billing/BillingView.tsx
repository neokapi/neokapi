import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from "react";
import { ExternalLink } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  BILLING_REFUSALS,
  type BillingAccount,
  type BillingInvoice,
  type EditorSeats,
  type FormLook,
  type PaidSubscription,
  type PaymentCard,
  type PaymentForm,
  type PaymentOutcome,
  type PlanChangePreview,
  type PlanChoice,
  type Purchase,
  type PurchaseRequest,
  type WithdrawalStatus,
} from "@neokapi/bowrain-client";
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  Card,
  CardContent,
  SectionHeading,
  Skeleton,
} from "@neokapi/ui-primitives";
import type { BillingOverview, BillingPlan, BillingPlansResponse } from "../../types/api";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { ApiError } from "../../errors/ApiError";
import { CardDialog } from "./CardDialog";
import { EditorList } from "./EditorList";
import { EndPlanDialog } from "./EndPlanDialog";
import { Fact } from "./Fact";
import { formatCredits, formatDay, formatMoney, isUnlimited, monthText, timeLeft } from "./format";
import { InvoiceTable } from "./InvoiceTable";
import type { Bought } from "./PaymentPage";
import type { PaymentFormProps } from "./PaymentSteps";
import { StartNow } from "./StartNow";
import { PlanChange, type SeatPlan } from "./PlanChange";
import { SellerNote } from "./SellerNote";
import { SubscriptionBadge } from "./SubscriptionBadge";
import { TestModeNotice } from "./TestModeNotice";
import { UsageBar } from "./UsageBar";
import { WithdrawRows, planPurchases, purchaseText, withdrawText } from "./Withdrawal";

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
  /** Opens the page where the owner pays. */
  buy: (request: PurchaseRequest) => void;
  /** Opens the form for a new card. */
  openCardForm: (look: FormLook) => Promise<PaymentForm>;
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
  /** What the owner has bought on the payment page just before. */
  bought?: Bought;
  actions: BillingActions;
  /** The details of the credits used, which the page shows on request. */
  children?: ReactNode;
  /** The form in place of Stripe's, for a story or a test. */
  PaymentForm?: React.ComponentType<PaymentFormProps>;
}

function planName(plan: BillingPlan): string {
  switch (plan) {
    case "free":
      return t("No plan");
    case "team":
      return "Team";
    case "enterprise":
      return "Enterprise";
    default:
      // A plan that is not sold any more.
      return plan;
  }
}

interface Failure {
  title: string;
  error: unknown;
}

/**
 * The Billing page below its title: the plan, the editors with their seats, the credits
 * with their usage, and the invoices. Each purchase can be undone where it is shown.
 */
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
  bought,
  actions,
  children,
  PaymentForm,
}: BillingViewProps) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<Failure | null>(null);
  const [message, setMessage] = useState<string | null>(null);
  // It keeps what it shows while the dialog closes.
  const [ending, setEnding] = useState<{
    open: boolean;
    act: "cancel" | "withdraw";
    purchase?: Purchase;
  }>({ open: false, act: "cancel" });
  const [usageOpen, setUsageOpen] = useState(false);
  const [newCard, setNewCard] = useState(false);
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
    usage: useId(),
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
  // opened the form for a card.
  useEffect(() => {
    if (failure || message) status.current?.focus();
  }, [failure, message]);
  useEffect(() => {
    if (newCard) return;
    opener.current?.focus();
    opener.current = null;
  }, [newCard]);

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

  const changeCard = () => {
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setFailure(null);
    setMessage(null);
    setNewCard(true);
  };

  // The person comes from the payment page, or from the page of a bank with the form to
  // finish.
  const returned = useRef({ form: returnedForm, bought });
  useEffect(() => {
    const { form, bought: paidFor } = returned.current;
    returned.current = { form: undefined, bought: undefined };
    if (paidFor) {
      // The money can still be on its way.
      void run(t("The page could not be read again"), boughtMessage(paidFor), async () => ({
        status: "processing",
      }));
    }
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
    if (!sub) return actions.buy({ kind: "plan", ...choice });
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
              "You have withdrawn. You get an email that confirms it. The rest of your money follows later.",
            )
          : t("You have withdrawn. You get an email that confirms it."),
      async () => {
        status = await actions.withdraw(purchase.id);
        return { status: "done" };
      },
    );
  };

  // The bank of the new card can decline an open invoice. The card is stored all the
  // same, so the form has nothing left to do.
  const declined = (error: unknown) => {
    if (!isRefusal(error, "cardDeclined")) return false;
    opener.current = null;
    setNewCard(false);
    void run(t("Your new card is saved, and its bank declined the payment"), "", () =>
      Promise.reject(error),
    );
    return true;
  };

  const credits = overview.credits;
  const hasAllowance = credits.creditsTotal > 0;
  const note = creditsNote(overview);
  const trial = overview.subscription.status === "trialing";
  const trialEndsAt = trial ? overview.subscription.trialEndsAt : undefined;
  const trialWithoutEnd = trial && !trialEndsAt && !overview.paymentOpen;
  const readOnly = overview.readOnly !== undefined;
  const pack = plans?.credit_pack;
  const perSeat = plans?.plans.find((p) => p.id === sub?.plan)?.per_seat ?? false;

  const withdrawable = owner ? (purchases ?? []) : [];
  const ofPlan = planPurchases(withdrawable);
  const ofSeats = withdrawable.filter(({ kind }) => kind === "seats");
  const closeEnding = () => setEnding((had) => ({ ...had, open: false }));
  const seatWithdrawals = (
    <WithdrawRows purchases={ofSeats} user={user} busy={busy} onWithdraw={withdraw} />
  );

  // Without a plan, what the owner can subscribe to takes the place of the plan.
  const sells = mode === "page" || mode === "stripe";
  const withoutPlan =
    sells &&
    overview.subscription.plan === "free" &&
    ofPlan.length === 0 &&
    (accountError === undefined || accountError === null);
  const loadingOffer = withoutPlan && !account;
  const change =
    sells && account && settled && overview.subscription.plan !== "enterprise" && sold
      ? (below?: ReactNode) => (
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
            busy={busy}
          >
            {below}
          </PlanChange>
        )
      : undefined;
  const offersOnly = withoutPlan && change !== undefined;
  // The owner alone is no list before there is a seat to pay for.
  const people = seats && seats.editors.length > (offersOnly ? 1 : 0) && (
    <EditorList seats={seats} />
  );

  return (
    <>
      {overview.testMode && <TestModeNotice />}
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

      {loadingOffer && (
        <Card>
          <CardContent className="space-y-2" aria-busy="true">
            <Skeleton className="h-5 w-1/3" />
            <Skeleton className="h-4 w-1/2" />
          </CardContent>
        </Card>
      )}

      {!offersOnly && !loadingOffer && (
        <section aria-labelledby={ids.plan} className="space-y-3">
          <SectionHeading>
            <span id={ids.plan}>{t("Your plan")}</span>
          </SectionHeading>
          {accountError !== undefined && accountError !== null && (
            <ErrorNotice
              error={accountError}
              title={t("The payment details could not be read")}
              onRetry={() => void actions.refresh().catch(() => {})}
            />
          )}
          <Card>
            <CardContent>
              <div
                className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3 pb-3"
                data-testid="plan-summary"
              >
                <p className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
                  <span className="text-xl leading-tight font-semibold">
                    {planName(overview.subscription.plan)}
                  </span>
                  {overview.subscription.plan !== "free" && (
                    <SubscriptionBadge status={overview.subscription.status} />
                  )}
                  {trialEndsAt && <span className="text-sm">{timeLeft(trialEndsAt)}</span>}
                </p>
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
                {inPage && sub && !sub.cancelAt && (
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={busy}
                    onClick={() => setEnding({ open: true, act: "cancel", purchase: ofPlan[0] })}
                  >
                    {trial ? t("Cancel trial") : t("Cancel plan")}
                  </Button>
                )}
              </div>
              <dl className="divide-y divide-border border-t border-border empty:hidden">
                {trialEndsAt && !sub?.cancelAt && !sub?.nextPayment && (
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
                        <Button variant="outline" size="sm" disabled={busy} onClick={changeCard}>
                          {t("Change card")}
                        </Button>
                      )
                    }
                  >
                    {account.card ? <CardText card={account.card} /> : t("Stored at Stripe")}
                  </Fact>
                )}
                {ofPlan.map((purchase) => (
                  <Fact
                    key={purchase.id}
                    label={t("Right to withdraw")}
                    action={
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={busy}
                        aria-label={t("Withdraw from contract: {purchase}", {
                          purchase: purchaseText(purchase),
                        })}
                        onClick={() => setEnding({ open: true, act: "withdraw", purchase })}
                      >
                        {t("Withdraw from contract")}
                      </Button>
                    }
                  >
                    {withdrawText(purchase)}
                  </Fact>
                ))}
                {mode === "member" && (
                  <Fact label={t("Changes")}>{t("The workspace owner manages the plan")}</Fact>
                )}
                {mode === "unsold" && !trialWithoutEnd && (
                  <Fact label={t("Changes")}>{t("This server sells no plans")}</Fact>
                )}
              </dl>
            </CardContent>
          </Card>
          {newCard && plans?.publishable_key && (
            <CardDialog
              summary={cardSummary(sub)}
              publishableKey={plans.publishable_key}
              open={actions.openCardForm}
              finish={actions.finishForm}
              onFailed={declined}
              onClose={() => setNewCard(false)}
              onFinished={(outcome) => {
                opener.current = null;
                setNewCard(false);
                void run(
                  outcome.status === "confirm"
                    ? t("The payment did not go through")
                    : t("The page could not be read again"),
                  t("Your new card is saved"),
                  () => Promise.resolve(outcome),
                );
              }}
              Form={PaymentForm}
            />
          )}
        </section>
      )}

      {change && !sub && (
        <section aria-labelledby={ids.change} className="space-y-3">
          <SectionHeading>
            <span id={ids.change}>
              {offered
                ? t("Start your trial")
                : t("Subscribe to {plan}", { plan: sold?.name ?? "" })}
            </span>
          </SectionHeading>
          {change()}
        </section>
      )}

      {(people || (sub && perSeat) || ofSeats.length > 0) && (
        <section aria-labelledby={ids.editors} className="space-y-3">
          <SectionHeading>
            <span id={ids.editors}>{t("Editors")}</span>
          </SectionHeading>
          {change && sub ? (
            change(
              <>
                {people && <div className="border-t border-border pt-1">{people}</div>}
                {seatWithdrawals}
              </>,
            )
          ) : (
            <Card>
              <CardContent>
                {sub && perSeat && account ? (
                  <dl className="border-b border-border">
                    <Fact label={t("Editor seats")} help={editorsNote()}>
                      {t("{taken} of {seats} taken", { taken: account.editors, seats: sub.seats })}
                    </Fact>
                  </dl>
                ) : (
                  // The field for the seats has the same note.
                  !offersOnly && (
                    <p className="pb-1 text-[11px] text-muted-foreground">{editorsNote()}</p>
                  )
                )}
                {people}
                {seatWithdrawals}
              </CardContent>
            </Card>
          )}
        </section>
      )}

      {(overview.subscription.plan !== "free" || overview.spendableCredits > 0 || children) && (
        <section aria-labelledby={ids.credits} className="space-y-3">
          <SectionHeading>
            <span id={ids.credits}>{t("AI credits")}</span>
          </SectionHeading>
          <Card>
            <CardContent>
              <dl className="divide-y divide-border">
                <Fact label={t("Credits left")} help={hasAllowance ? undefined : note}>
                  <span className="text-xl leading-tight font-semibold tabular-nums">
                    {overview.subscription.plan === "enterprise"
                      ? t("Unlimited")
                      : formatCredits(overview.spendableCredits)}
                  </span>
                </Fact>
                {hasAllowance && (
                  <Fact label={t("Monthly credits")}>
                    {isUnlimited(credits.creditsTotal) ? (
                      <span className="tabular-nums">
                        {t("{credits} credits used", {
                          credits: formatCredits(credits.creditsUsed),
                        })}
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
                {children && (
                  <Fact
                    label={t("Usage")}
                    action={
                      <Button
                        variant="outline"
                        size="sm"
                        aria-expanded={usageOpen}
                        aria-controls={ids.usage}
                        onClick={() => setUsageOpen((open) => !open)}
                      >
                        {usageOpen ? t("Hide usage") : t("Show usage")}
                      </Button>
                    }
                  >
                    {t("Since {day}", { day: formatDay(credits.from) })}
                  </Fact>
                )}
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
                        disabled={busy || packAtStripe}
                        onClick={() =>
                          inPage ? actions.buy({ kind: "credit_pack" }) : setPackAtStripe(true)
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
              <WithdrawRows
                purchases={withdrawable.filter(({ kind }) => kind === "credit_pack")}
                user={user}
                busy={busy}
                onWithdraw={withdraw}
              />
            </CardContent>
          </Card>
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
          {children && (
            <div id={ids.usage} className="space-y-3" hidden={!usageOpen}>
              {children}
            </div>
          )}
        </section>
      )}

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

      <EndPlanDialog
        open={ending.open}
        act={ending.act}
        purchase={ending.purchase}
        plan={planName(sub?.plan ?? "team")}
        trial={trial}
        lastDay={sub && !unpaid(sub) ? sub.periodEnd : undefined}
        user={user}
        onClose={closeEnding}
        onCancel={() => {
          closeEnding();
          void run(
            trial ? t("The trial was not cancelled") : t("The plan was not cancelled"),
            trial ? t("Your trial is cancelled") : t("Your plan is cancelled"),
            actions.cancel,
          );
        }}
        onWithdraw={(purchase) => {
          closeEnding();
          withdraw(purchase);
        }}
      />
    </>
  );
}

function editorsNote(): string {
  return t("Only editors take a seat. They may change the voice and the terms.");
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
  const none = t("The trial credits need a card that has started no other trial.");
  return next && !credits.until ? `${none} ${next}` : none;
}

function nextCreditsNote({ credits, subscription }: BillingOverview): string | undefined {
  if (credits.until) return t("Credits until {day}", { day: formatDay(credits.until) });
  if (credits.nextAt) return t("Next credits on {day}", { day: formatDay(credits.nextAt) });
  return subscription.status === "past_due" ? t("Next credits after the payment") : undefined;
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
  busy,
  afterTrial,
  onKeep,
  onPay,
}: {
  sub: PaidSubscription;
  busy: boolean;
  /** What happens after the trial, while the workspace is in one. */
  afterTrial?: string;
  onKeep?: () => void;
  onPay?: () => void;
}) {
  const money = (amount: number) => formatMoney(amount, sub.currency);
  const undo = onKeep && (
    <Button variant="outline" size="sm" disabled={busy} onClick={onKeep}>
      {sub.cancelAt ? t("Keep {plan}", { plan: planName(sub.plan) }) : t("Undo change")}
    </Button>
  );
  return (
    <>
      <Fact label={t("Price")}>
        <span className="tabular-nums">
          {monthText(formatMoney(sub.amount, sub.currency, true))}
        </span>
      </Fact>
      {sub.nextPayment && (
        <Fact
          label={sub.status === "trialing" ? t("First payment") : t("Next payment")}
          help={
            sub.status === "trialing"
              ? t("When the trial ends. Cancel before that, and you pay nothing.")
              : undefined
          }
        >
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
    planName(change.plan),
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

function packText(pack: BillingPlansResponse["credit_pack"]): string {
  const credits = t("{credits} credits", { credits: formatCredits(pack.credits) });
  if (!pack.price) return credits;
  const amount = formatMoney(pack.price.amount, pack.price.currency, true);
  return `${credits} · ${t("{amount} plus VAT", { amount })}`;
}

function cardSummary(sub?: PaidSubscription): string {
  return sub?.openInvoice
    ? t("It pays the open {amount} at once, and each payment after that.", {
        amount: formatMoney(sub.openInvoice.amount, sub.currency),
      })
    : t("It pays from the next payment. You pay nothing now.");
}

function boughtMessage(bought: Bought): string {
  switch (bought) {
    case "trial":
      return t("Your trial has started");
    case "plan":
      return t("Paid. You are on {plan}", { plan: planName("team") });
    case "credit_pack":
      return t("Paid. The credits are in your workspace");
  }
}
