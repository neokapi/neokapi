import { useEffect, useId, useRef, useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  BILLING_REFUSALS,
  type PaidPlan,
  type PaidSubscription,
  type PlanChangePreview,
  type PlanChangeTax,
  type PlanChoice,
} from "@neokapi/bowrain-client";
import { Button, Card, CardContent, SettingsRow, Skeleton, cn } from "@neokapi/ui-primitives";
import type { BillingPlanInfo } from "../../types/api";
import { ApiError } from "../../errors/ApiError";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { formatCredits, formatDay, formatMoney } from "./format";
import { SeatsField } from "./SeatsField";

export interface PlanChangeProps {
  /** The plans this server sells. */
  plans: BillingPlanInfo[];
  /** The plan the workspace pays for. Absent without one. */
  current?: PaidSubscription;
  /** The prices are without VAT, and VAT is added to them. */
  addsVat?: boolean;
  /** The members who take a paid seat now. */
  custodians: number;
  /** The plan that is selected first. */
  wanted?: PaidPlan;
  /** Absent when the payment page of Stripe shows the amounts. */
  onPreview?: (choice: PlanChoice) => Promise<PlanChangePreview>;
  /** A number that changes when a preview must be read again. */
  previewKey?: number;
  onConfirm: (choice: PlanChoice, preview?: PlanChangePreview) => void;
  /** Opens the form for the address, which the VAT depends on. */
  onAddAddress?: () => void;
  busy?: boolean;
}

/** How long the seats must rest before the price is read, in milliseconds. */
const PREVIEW_DELAY_MS = 250;

function isPaid(plan: BillingPlanInfo): plan is BillingPlanInfo & { id: PaidPlan } {
  return plan.id === "pro" || plan.id === "team";
}

/**
 * The plan and the seats, what a change of them costs, and one button that makes
 * it.
 */
export function PlanChange({
  plans,
  current,
  addsVat = false,
  custodians,
  wanted,
  onPreview,
  previewKey = 0,
  onConfirm,
  onAddAddress,
  busy = false,
}: PlanChangeProps) {
  const sold = plans.filter(isPaid);
  const currentPlan = sold.find((p) => p.id === current?.plan)?.id;
  const [plan, setPlan] = useState<PaidPlan | undefined>(wanted ?? currentPlan);
  const [seats, setSeats] = useState(
    current?.plan === "team"
      ? current.seats
      : Math.max(custodians, sold.find((p) => p.per_seat)?.min_seats ?? 1),
  );
  const ids = { group: useId(), seats: useId(), note: useId() };

  const info = sold.find((p) => p.id === plan);
  const choice: PlanChoice | undefined = info && {
    plan: info.id,
    seats: info.per_seat ? seats : 1,
  };
  const changes =
    choice !== undefined && (choice.plan !== current?.plan || choice.seats !== current.seats);
  const max = info && info.max_custodians > 0 ? info.max_custodians : undefined;
  // A workspace buys a seat for each custodian it has. On the plan it can then
  // have fewer: see the note below.
  const least = info?.min_seats ?? 1;
  const min = current?.plan === info?.id ? least : Math.max(custodians, least);

  return (
    <Card>
      <CardContent className="space-y-4">
        <fieldset className="grid gap-3 sm:grid-cols-2" disabled={busy}>
          <legend className="sr-only">{t("Plan")}</legend>
          {sold.map((p) => (
            <PlanOption
              key={p.id}
              name={ids.group}
              info={p}
              addsVat={addsVat}
              checked={p.id === plan}
              current={p.id === currentPlan}
              onSelect={() => setPlan(p.id)}
            />
          ))}
        </fieldset>

        {info?.per_seat && (
          <SettingsRow
            label={t("Custodian seats")}
            help={t(
              "A custodian may change the voice or the terms of a part of your content. All other members are free.",
            )}
            htmlFor={ids.seats}
          >
            <SeatsField
              id={ids.seats}
              value={seats}
              min={min}
              max={max}
              onChange={setSeats}
              disabled={busy}
              describedBy={ids.note}
            />
            <p id={ids.note} className="mt-1.5 text-[11px] text-muted-foreground">
              {[
                t("{count, plural, one {# custodian now} other {# custodians now}}", {
                  count: custodians,
                }),
                least > 1 && t("at least {min}", "the fewest seats of a plan", { min: least }),
                max !== undefined && t("up to {max}", "the most seats of a plan", { max }),
              ]
                .filter(Boolean)
                .join(" · ")}
            </p>
            {current && seats < custodians && (
              <p className="mt-1 text-[11px] text-warning-ink">
                {t("Your custodians keep their permissions. A new one needs a free seat.")}
              </p>
            )}
          </SettingsRow>
        )}

        {changes && onPreview && (
          <Effect
            key={`${choice.plan}/${choice.seats}/${previewKey}`}
            choice={choice}
            first={current === undefined}
            read={onPreview}
            onConfirm={(preview) => onConfirm(choice, preview)}
            onAddAddress={onAddAddress}
            busy={busy}
          />
        )}
        {changes && !onPreview && (
          <div className="flex justify-end">
            <Button disabled={busy} onClick={() => onConfirm(choice)}>
              {t("Pay at Stripe")}
            </Button>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function PlanOption({
  name,
  info,
  addsVat,
  checked,
  current,
  onSelect,
}: {
  name: string;
  info: BillingPlanInfo;
  addsVat: boolean;
  checked: boolean;
  current: boolean;
  onSelect: () => void;
}) {
  const facts = [
    t("{credits} AI credits a month", { credits: formatCredits(info.monthly_credits) }),
    t("{count, plural, one {# market} other {# markets}}", { count: info.max_markets }),
    t("{count, plural, one {# brand} other {# brands}}", { count: info.max_brands }),
  ];
  return (
    <label
      className={cn(
        "flex cursor-pointer flex-col gap-2 rounded-lg border border-border p-3 transition-colors",
        "hover:border-primary/40 has-focus-visible:ring-2 has-focus-visible:ring-ring has-disabled:cursor-not-allowed has-disabled:opacity-60",
        checked && "border-primary/60 bg-primary/5",
      )}
    >
      <span className="flex items-center justify-between gap-2">
        <span className="flex items-center gap-2 text-sm font-medium">
          <input
            type="radio"
            name={name}
            value={info.id}
            checked={checked}
            onChange={onSelect}
            className="size-4 accent-primary outline-none"
          />
          {info.name}
        </span>
        {current && <span className="text-[11px] text-muted-foreground">{t("Your plan")}</span>}
      </span>
      {info.price && (
        <span className="text-sm">
          <span className="text-xl font-semibold tabular-nums">
            {formatMoney(info.price.amount, info.price.currency, true)}
          </span>{" "}
          <span className="text-muted-foreground">
            {info.per_seat ? t("a month for each custodian") : t("a month")}
          </span>
          {addsVat && (
            <span className="block text-[11px] text-muted-foreground">{t("excl. VAT")}</span>
          )}
        </span>
      )}
      <span className="text-[11px] text-muted-foreground">{facts.join(" · ")}</span>
    </label>
  );
}

/** What the change costs and when it starts, with the button that confirms it. */
function Effect({
  choice,
  first,
  read,
  onConfirm,
  onAddAddress,
  busy,
}: {
  choice: PlanChoice;
  first: boolean;
  read: (choice: PlanChoice) => Promise<PlanChangePreview>;
  onConfirm: (preview: PlanChangePreview) => void;
  onAddAddress?: () => void;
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

  if (failed instanceof ApiError && failed.code === BILLING_REFUSALS.addressNeeded) {
    return (
      <div
        className="flex flex-wrap items-center justify-between gap-4 border-t border-border pt-4"
        data-testid="address-needed"
      >
        <p role="status" className="text-sm">
          {t("Add your address to see the price with VAT.")}
        </p>
        <Button disabled={busy} onClick={onAddAddress}>
          {t("Add address")}
        </Button>
      </div>
    );
  }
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
  const money = (amount: number) => formatMoney(amount, preview.currency);
  const vat = preview.tax?.known ? preview.tax : undefined;
  const dueToday = preview.dueNow + preview.creditUsed > 0;
  const plusVat = (amount: number) =>
    preview.tax && !vat ? t("{amount} + VAT", { amount: money(amount) }) : money(amount);
  return (
    <div className="flex flex-wrap items-end justify-between gap-4 border-t border-border pt-4">
      <div className="space-y-3 text-sm" aria-live="polite" data-testid="plan-change-effect">
        {vat && <AmountsWithVat preview={preview} vat={vat} dueToday={dueToday} money={money} />}
        <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-1.5">
          {!(vat && dueToday) && (
            <>
              <dt className="text-muted-foreground">{t("Due today")}</dt>
              <dd className="font-medium tabular-nums">{plusVat(preview.dueNow)}</dd>
            </>
          )}
          {preview.credit > 0 && (
            <>
              <dt className="text-muted-foreground">{t("Credit for the next payments")}</dt>
              <dd className="tabular-nums">
                {vat?.monthly
                  ? t("{amount} incl. VAT", { amount: money(preview.credit) })
                  : money(preview.credit)}
              </dd>
            </>
          )}
          {!vat && (
            <>
              <dt className="text-muted-foreground">{t("New monthly amount")}</dt>
              <dd className="tabular-nums">{plusVat(preview.amount)}</dd>
            </>
          )}
          <dt className="text-muted-foreground">{t("Starts")}</dt>
          <dd>
            {preview.atOnce
              ? t("Now", "a change that starts at once")
              : formatDay(preview.startsAt)}
          </dd>
        </dl>
        {preview.tax && !vat && (
          <p className="text-[11px] text-muted-foreground">
            {t("The payment form shows the VAT for your address.")}
          </p>
        )}
      </div>
      <Button disabled={busy} onClick={() => onConfirm(preview)}>
        {confirmLabel(preview, first, money)}
      </Button>
    </div>
  );
}

/**
 * What is due each month, and today when something is: the amount, its VAT and the
 * total.
 */
function AmountsWithVat({
  preview,
  vat,
  dueToday,
  money,
}: {
  preview: PlanChangePreview;
  vat: PlanChangeTax;
  dueToday: boolean;
  money: (amount: number) => string;
}) {
  const { dueNow, creditUsed, amount } = preview;
  const today = (value: number) => (dueToday ? money(value) : undefined);
  return (
    <table className="tabular-nums">
      <thead>
        <tr className="text-muted-foreground">
          <td />
          {dueToday && (
            <th scope="col" className="pb-1.5 pl-6 text-right font-normal">
              {t("Due today")}
            </th>
          )}
          <th scope="col" className="pb-1.5 pl-6 text-right font-normal">
            {t("Each month")}
          </th>
        </tr>
      </thead>
      <tbody>
        <AmountRow
          label={t("Amount")}
          today={today(dueNow + creditUsed - vat.due)}
          monthly={money(amount)}
        />
        <AmountRow label={t("VAT")} today={today(vat.due)} monthly={money(vat.monthly)} />
        {creditUsed > 0 && <AmountRow label={t("Your credit")} today={today(-creditUsed)} />}
        <AmountRow
          label={t("Total")}
          today={today(dueNow)}
          monthly={money(amount + vat.monthly)}
          total
        />
      </tbody>
    </table>
  );
}

function AmountRow({
  label,
  today,
  monthly,
  total = false,
}: {
  label: string;
  today?: string;
  monthly?: string;
  total?: boolean;
}) {
  return (
    <tr className={total ? "font-medium" : "font-normal"}>
      <th scope="row" className="py-0.5 text-left text-muted-foreground [font-weight:inherit]">
        {label}
      </th>
      {today !== undefined && <td className="py-0.5 pl-6 text-right">{today}</td>}
      <td className="py-0.5 pl-6 text-right">{monthly}</td>
    </tr>
  );
}

function confirmLabel(
  preview: PlanChangePreview,
  first: boolean,
  money: (amount: number) => string,
): string {
  if (first && preview.tax && !preview.tax.known) return t("Continue to payment");
  if (first) return t("Subscribe for {amount}", { amount: money(preview.dueNow) });
  if (!preview.atOnce) return t("Change on {day}", { day: formatDay(preview.startsAt) });
  if (preview.dueNow > 0) return t("Change and pay {amount}", { amount: money(preview.dueNow) });
  return t("Change now");
}
