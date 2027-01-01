import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { PaidSubscription, PlanChangePreview, PlanChoice } from "@neokapi/bowrain-client";
import { Button, Card, CardContent, SettingsRow, Skeleton } from "@neokapi/ui-primitives";
import type { BillingPlanInfo } from "../../types/api";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { formatCredits, formatDay, formatMoney } from "./format";
import { SeatsField } from "./SeatsField";
import { SellerNote } from "./SellerNote";
import { StartNow } from "./StartNow";

/** The plan that a workspace pays for, which has a price per seat. */
export type SeatPlan = BillingPlanInfo & { id: PlanChoice["plan"] };

export interface PlanChangeProps {
  plan: SeatPlan;
  /** What the workspace pays for now. Absent without a subscription. */
  current?: PaidSubscription;
  /** The number of editors, each of whom takes a seat. */
  editors: number;
  /** Absent when the payment page of Stripe shows the amounts. */
  onPreview?: (choice: PlanChoice) => Promise<PlanChangePreview>;
  /** A number that changes when a preview must be read again. */
  previewKey?: number;
  /** `startNow` is the request for an immediate start, for more seats and at Stripe. */
  onConfirm: (
    choice: PlanChoice,
    preview: PlanChangePreview | undefined,
    startNow: boolean,
  ) => void;
  /** Opens the page where the owner changes who is an editor. */
  onOpenPeople: () => void;
  /** The days of the trial that the subscription starts with, for one that has a trial. */
  trialDays?: number;
  busy?: boolean;
  /** What stands below the change, such as the people who take a seat. */
  children?: ReactNode;
}

/** How long the seats must rest before the price is read, in milliseconds. */
const PREVIEW_DELAY_MS = 250;

/**
 * The plan and its seats, what a change of them costs, and one button that makes
 * it.
 */
export function PlanChange({
  plan,
  current,
  editors,
  onPreview,
  previewKey = 0,
  onConfirm,
  onOpenPeople,
  trialDays,
  busy = false,
  children,
}: PlanChangeProps) {
  const pays = current?.plan === plan.id;
  // Each editor takes a seat. The server rejects fewer seats than editors.
  const min = Math.max(editors, plan.min_seats ?? 1);
  const [seats, setSeats] = useState(pays ? current.seats : min);
  const [startNow, setStartNow] = useState(false);
  const ids = { seats: useId(), note: useId() };
  const choice: PlanChoice = { plan: plan.id, seats };
  const changes = !pays || seats !== current.seats;

  return (
    <Card>
      <CardContent className="space-y-4">
        {!pays && <PlanFacts plan={plan} />}
        <SettingsRow
          label={t("Editor seats")}
          help={t("One for each person who may change the voice or the terms, the owner included.")}
          htmlFor={ids.seats}
          // The columns of a Fact, which the other cards of the page have.
          className="md:grid-cols-[minmax(8rem,14rem)_minmax(0,1fr)] md:gap-6"
        >
          <SeatsField
            id={ids.seats}
            value={seats}
            min={min}
            onChange={setSeats}
            disabled={busy}
            describedBy={ids.note}
          />
          <p id={ids.note} className="mt-1.5 text-[11px] text-muted-foreground">
            {[
              t("{count, plural, one {# editor now} other {# editors now}}", { count: editors }),
              min > 1 &&
                t("{count, plural, one {at least # seat} other {at least # seats}}", {
                  count: min,
                }),
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
          {seats < min && (
            <p className="mt-1 text-[11px] text-warning-ink">
              {t("You have more editors than seats. Add seats, or remove editors under People.")}
            </p>
          )}
          {editors > 1 && (
            <Button
              variant="link"
              size="sm"
              className="mt-1 h-auto p-0 text-[11px]"
              onClick={onOpenPeople}
            >
              {t("Open People")}
            </Button>
          )}
        </SettingsRow>

        {changes && onPreview && (
          <Effect
            key={`${seats}/${previewKey}`}
            choice={choice}
            first={current === undefined}
            read={onPreview}
            startNow={startNow}
            onStartNow={setStartNow}
            onConfirm={(preview) => onConfirm(choice, preview, startNow)}
            busy={busy}
          />
        )}
        {changes && !onPreview && (
          <div className="flex flex-wrap items-center justify-between gap-4 border-t border-border pt-4">
            <div className="space-y-1">
              {trialDays !== undefined && (
                <p className="text-sm">
                  {t("You pay nothing today. The first payment is in {days} days.", {
                    days: trialDays,
                  })}
                </p>
              )}
              <SellerNote />
              <StartNow checked={startNow} onChange={setStartNow} disabled={busy} />
            </div>
            <Button
              disabled={busy || !startNow}
              onClick={() => onConfirm(choice, undefined, startNow)}
            >
              {trialDays === undefined ? t("Pay at Stripe") : t("Enter your card at Stripe")}
            </Button>
          </div>
        )}
        {children}
      </CardContent>
    </Card>
  );
}

/** The name, the price and what is in the plan. */
function PlanFacts({ plan }: { plan: SeatPlan }) {
  const facts = [
    t("{credits} AI credits per seat each month, shared by the workspace", {
      credits: formatCredits(plan.monthly_credits),
    }),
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
            {t("per seat per month, plus VAT where it applies")}
          </span>
        </p>
      )}
      <p className="text-[11px] text-muted-foreground">{facts.join(" · ")}</p>
    </div>
  );
}

/** What the change costs and when it starts, with the button that confirms it. */
function Effect({
  choice,
  first,
  read,
  startNow,
  onStartNow,
  onConfirm,
  busy,
}: {
  choice: PlanChoice;
  /** The first payment, for which the payment form adds the VAT. */
  first: boolean;
  read: (choice: PlanChoice) => Promise<PlanChangePreview>;
  startNow: boolean;
  onStartNow: (startNow: boolean) => void;
  onConfirm: (preview: PlanChangePreview) => void;
  busy: boolean;
}) {
  const [preview, setPreview] = useState<PlanChangePreview | null>(null);
  const [failed, setFailed] = useState<unknown>(null);
  const [attempt, setAttempt] = useState(0);
  const latest = useRef({ choice, read });
  latest.current = { choice, read };

  useEffect(() => {
    let current = true;
    setFailed(null);
    const timer = setTimeout(() => {
      latest.current.read(latest.current.choice).then(
        (p) => current && setPreview(p),
        (error: unknown) => current && setFailed(error),
      );
    }, PREVIEW_DELAY_MS);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [attempt]);

  if (failed !== null) {
    return (
      <ErrorNotice
        error={failed}
        title={t("The price of this change could not be read")}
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
  const paysFrom = trialEndsAt ?? (preview.atOnce ? undefined : preview.startsAt);
  // The first payment has its own step for this, and seats cost nothing in a trial.
  const buys = !first && preview.atOnce && !trialEndsAt;
  const money = (amount: number) => formatMoney(amount, preview.currency);
  const plusVat = (amount: number) => t("{amount} plus VAT", { amount: money(amount) });
  return (
    <div className="space-y-3 border-t border-border pt-4">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div className="space-y-2" aria-live="polite" data-testid="plan-change-effect">
          <table className="text-sm tabular-nums">
            <thead>
              <tr className="text-muted-foreground">
                <td />
                {preview.atOnce && <AmountHead label={t("Today")} />}
                <AmountHead
                  label={
                    paysFrom
                      ? t("Each month from {day}", { day: formatDay(paysFrom) })
                      : t("Each month")
                  }
                />
              </tr>
            </thead>
            <tbody>
              <AmountRow
                label={t("Price")}
                today={
                  preview.atOnce
                    ? first && !trialEndsAt
                      ? plusVat(preview.dueNow)
                      : money(preview.dueNow)
                    : undefined
                }
                monthly={plusVat(preview.amount)}
              />
              <AmountRow
                label={t("AI credits")}
                today={preview.atOnce ? formatCredits(preview.creditsNow) : undefined}
                monthly={formatCredits(preview.monthlyCredits)}
              />
            </tbody>
          </table>
          {trialEndsAt && first && (
            <p className="text-[11px] text-muted-foreground">
              {t(
                "Cancel before {day}, and you pay nothing. The trial credits need a card, and each card gives them once.",
                {
                  day: formatDay(trialEndsAt),
                },
              )}
            </p>
          )}
          {buys && (
            <p className="text-[11px] text-muted-foreground">
              {[
                t("Today: for the rest of the paid month, with VAT where it applies"),
                preview.creditUsed > 0 &&
                  t("{amount} is taken from your credit", { amount: money(preview.creditUsed) }),
              ]
                .filter(Boolean)
                .join(" · ")}
            </p>
          )}
        </div>
        <Button disabled={busy || (buys && !startNow)} onClick={() => onConfirm(preview)}>
          {confirmLabel(preview, first, money)}
        </Button>
      </div>
      {buys && <StartNow checked={startNow} onChange={onStartNow} disabled={busy} />}
      {!first && preview.dueNow > 0 && <SellerNote />}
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

function AmountRow({ label, today, monthly }: { label: string; today?: string; monthly: string }) {
  return (
    <tr>
      <th scope="row" className="py-0.5 text-left font-normal text-muted-foreground">
        {label}
      </th>
      {today !== undefined && <td className="py-0.5 pl-6 text-right font-medium">{today}</td>}
      <td className="py-0.5 pl-6 text-right">{monthly}</td>
    </tr>
  );
}

function confirmLabel(
  preview: PlanChangePreview,
  first: boolean,
  money: (amount: number) => string,
): string {
  if (first) return preview.trialEndsAt ? t("Continue to your card") : t("Continue to payment");
  if (!preview.atOnce) return t("Change on {day}", { day: formatDay(preview.startsAt) });
  if (preview.dueNow > 0) return t("Change and pay {amount}", { amount: money(preview.dueNow) });
  return t("Change now");
}
