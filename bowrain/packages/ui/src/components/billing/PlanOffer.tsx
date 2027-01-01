import { useEffect, useRef, useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { PaidPlan, PlanPreview } from "@neokapi/bowrain-client";
import { Button, Card, CardContent, Skeleton } from "@neokapi/ui-primitives";
import type { BillingPlanInfo } from "../../types/api";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { formatCredits, formatDay, formatMoney } from "./format";
import { SellerNote } from "./SellerNote";
import { StartNow } from "./StartNow";

/** The plan that a workspace can subscribe to. */
export type SoldPlan = BillingPlanInfo & { id: PaidPlan };

export interface PlanOfferProps {
  plan: SoldPlan;
  /** Absent when the payment page of Stripe shows the amounts. */
  onPreview?: (plan: PaidPlan) => Promise<PlanPreview>;
  /** Opens the payment. `startNow` is the request for an immediate start, made here at Stripe. */
  onConfirm: (startNow: boolean) => void;
  /** The days of the trial that the subscription starts with, for one that has a trial. */
  trialDays?: number;
  busy?: boolean;
}

/** The plan for a workspace without one: what it has, what it costs, and the way to pay. */
export function PlanOffer({ plan, onPreview, onConfirm, trialDays, busy = false }: PlanOfferProps) {
  return (
    <Card>
      <CardContent className="space-y-4">
        <PlanFacts plan={plan} />
        {onPreview ? (
          <FirstPayment
            plan={plan.id}
            read={onPreview}
            onConfirm={() => onConfirm(false)}
            busy={busy}
          />
        ) : (
          <AtStripe trialDays={trialDays} onConfirm={onConfirm} busy={busy} />
        )}
      </CardContent>
    </Card>
  );
}

/** The name, the price and what is in the plan. */
function PlanFacts({ plan }: { plan: SoldPlan }) {
  const facts = [
    t("Everyone in the workspace is included"),
    t("{credits} AI credits each month", { credits: formatCredits(plan.monthly_credits) }),
    t("{count, plural, one {# market} other {# markets}}", { count: plan.max_markets }),
    t("{count, plural, one {# brand} other {# brands}}", { count: plan.max_brands }),
    t("Git and custom connectors"),
  ];
  return (
    <div className="space-y-1 border-b border-border pb-4">
      <p className="text-sm font-medium">{plan.name}</p>
      {plan.price && (
        <p className="text-sm">
          <span className="text-xl font-semibold tabular-nums">
            {formatMoney(plan.price.amount, plan.price.currency, true)}
          </span>{" "}
          <span className="text-muted-foreground">
            {t("a month for the whole workspace, plus VAT where it applies")}
          </span>
        </p>
      )}
      <p className="text-[11px] text-muted-foreground">{facts.join(" · ")}</p>
    </div>
  );
}

/** What the plan costs today and later, with the button that opens the payment page. */
function FirstPayment({
  plan,
  read,
  onConfirm,
  busy,
}: {
  plan: PaidPlan;
  read: (plan: PaidPlan) => Promise<PlanPreview>;
  onConfirm: () => void;
  busy: boolean;
}) {
  const [preview, setPreview] = useState<PlanPreview | null>(null);
  const [failed, setFailed] = useState<unknown>(null);
  const [attempt, setAttempt] = useState(0);
  const latest = useRef(read);
  latest.current = read;

  useEffect(() => {
    let current = true;
    setFailed(null);
    latest.current(plan).then(
      (p) => current && setPreview(p),
      (error: unknown) => current && setFailed(error),
    );
    return () => {
      current = false;
    };
  }, [attempt, plan]);

  if (failed !== null) {
    return (
      <ErrorNotice
        error={failed}
        title={t("The price could not be read")}
        onRetry={() => setAttempt((n) => n + 1)}
      />
    );
  }
  if (!preview) {
    return (
      <div className="space-y-2" aria-busy="true">
        <span role="status" className="sr-only">
          {t("Reading the price")}
        </span>
        <Skeleton className="h-4 w-1/2" />
        <Skeleton className="h-4 w-1/3" />
      </div>
    );
  }
  // A trial with a card has its first payment, and the first credits of the plan, on
  // the day it ends.
  const { trialEndsAt } = preview;
  const money = (amount: number) => formatMoney(amount, preview.currency);
  const plusVat = (amount: number) => t("{amount} plus VAT", { amount: money(amount) });
  return (
    <div className="flex flex-wrap items-end justify-between gap-4">
      <div className="space-y-2" aria-live="polite" data-testid="plan-first-payment">
        <table className="text-sm tabular-nums">
          <thead>
            <tr className="text-muted-foreground">
              <td />
              <AmountHead label={t("Today")} />
              <AmountHead
                label={
                  trialEndsAt
                    ? t("Each month from {day}", { day: formatDay(trialEndsAt) })
                    : t("Each month")
                }
              />
            </tr>
          </thead>
          <tbody>
            <AmountRow
              label={t("Price")}
              today={trialEndsAt ? money(preview.dueNow) : plusVat(preview.dueNow)}
              monthly={plusVat(preview.amount)}
            />
            <AmountRow
              label={t("AI credits")}
              today={formatCredits(preview.creditsNow)}
              monthly={formatCredits(preview.monthlyCredits)}
            />
          </tbody>
        </table>
        {trialEndsAt && (
          <p className="text-[11px] text-muted-foreground">
            {t(
              "Cancel before {day}, and you pay nothing. The trial credits need a card, and each card gives them once.",
              { day: formatDay(trialEndsAt) },
            )}
          </p>
        )}
      </div>
      <Button disabled={busy} onClick={onConfirm}>
        {trialEndsAt ? t("Continue to your card") : t("Continue to payment")}
      </Button>
    </div>
  );
}

function AtStripe({
  trialDays,
  onConfirm,
  busy,
}: {
  trialDays?: number;
  onConfirm: (startNow: boolean) => void;
  busy: boolean;
}) {
  const [startNow, setStartNow] = useState(false);
  return (
    <div className="flex flex-wrap items-center justify-between gap-4">
      <div className="space-y-1">
        {trialDays !== undefined && (
          <p className="text-sm">
            {t("You pay nothing today. The first payment is in {days} days.", { days: trialDays })}
          </p>
        )}
        <SellerNote />
        <StartNow checked={startNow} onChange={setStartNow} disabled={busy} />
      </div>
      <Button disabled={busy || !startNow} onClick={() => onConfirm(startNow)}>
        {trialDays === undefined ? t("Pay at Stripe") : t("Enter your card at Stripe")}
      </Button>
    </div>
  );
}

function AmountHead({ label }: { label: string }) {
  return (
    <th scope="col" className="pb-1 pl-6 text-right font-normal">
      {label}
    </th>
  );
}

function AmountRow({ label, today, monthly }: { label: string; today: string; monthly: string }) {
  return (
    <tr>
      <th
        scope="row"
        className="whitespace-nowrap py-0.5 text-left font-normal text-muted-foreground"
      >
        {label}
      </th>
      <td className="py-0.5 pl-6 text-right font-medium">{today}</td>
      <td className="py-0.5 pl-6 text-right">{monthly}</td>
    </tr>
  );
}
