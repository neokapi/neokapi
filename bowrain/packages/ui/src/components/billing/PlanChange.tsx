import { useEffect, useId, useRef, useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type {
  PaidPlan,
  PaidSubscription,
  PlanChangePreview,
  PlanChoice,
} from "@neokapi/bowrain-client";
import { Button, Card, CardContent, SettingsRow, Skeleton, cn } from "@neokapi/ui-primitives";
import type { BillingPlanInfo } from "../../types/api";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { formatCredits, formatDay, formatMoney } from "./format";
import { SeatsField } from "./SeatsField";

export interface PlanChangeProps {
  /** The plans this server sells. */
  plans: BillingPlanInfo[];
  /** The plan the workspace pays for. Absent without one. */
  current?: PaidSubscription;
  /** The members who take a paid seat now. */
  custodians: number;
  /** The plan that is selected first. */
  wanted?: PaidPlan;
  /** Absent when the payment page of Stripe shows the amounts. */
  onPreview?: (choice: PlanChoice) => Promise<PlanChangePreview>;
  /** A number that changes when a preview must be read again. */
  previewKey?: number;
  onConfirm: (choice: PlanChoice, preview?: PlanChangePreview) => void;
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
  custodians,
  wanted,
  onPreview,
  previewKey = 0,
  onConfirm,
  busy = false,
}: PlanChangeProps) {
  const sold = plans.filter(isPaid);
  const currentPlan = sold.find((p) => p.id === current?.plan)?.id;
  const [plan, setPlan] = useState<PaidPlan | undefined>(wanted ?? currentPlan);
  const [seats, setSeats] = useState(
    current?.plan === "team" ? current.seats : Math.max(custodians, 1),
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
  const min = current?.plan === info?.id ? 1 : Math.max(custodians, 1);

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
  checked,
  current,
  onSelect,
}: {
  name: string;
  info: BillingPlanInfo;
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
  busy,
}: {
  choice: PlanChoice;
  first: boolean;
  read: (choice: PlanChoice) => Promise<PlanChangePreview>;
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
  const money = (amount: number) => formatMoney(amount, preview.currency);
  return (
    <div className="flex flex-wrap items-end justify-between gap-4 border-t border-border pt-4">
      <dl
        className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-1.5 text-sm"
        aria-live="polite"
        data-testid="plan-change-effect"
      >
        <dt className="text-muted-foreground">{t("Due today")}</dt>
        <dd className="font-medium tabular-nums">{money(preview.dueNow)}</dd>
        {preview.credit > 0 && (
          <>
            <dt className="text-muted-foreground">{t("Credit for the next payments")}</dt>
            <dd className="tabular-nums">{money(preview.credit)}</dd>
          </>
        )}
        <dt className="text-muted-foreground">{t("New monthly amount")}</dt>
        <dd className="tabular-nums">{money(preview.amount)}</dd>
        <dt className="text-muted-foreground">{t("Starts")}</dt>
        <dd>
          {preview.atOnce ? t("Now", "a change that starts at once") : formatDay(preview.startsAt)}
        </dd>
      </dl>
      <Button disabled={busy} onClick={() => onConfirm(preview)}>
        {confirmLabel(preview, first, money)}
      </Button>
    </div>
  );
}

function confirmLabel(
  preview: PlanChangePreview,
  first: boolean,
  money: (amount: number) => string,
): string {
  if (first) return t("Subscribe for {amount}", { amount: money(preview.dueNow) });
  if (!preview.atOnce) return t("Change on {day}", { day: formatDay(preview.startsAt) });
  if (preview.dueNow > 0) return t("Change and pay {amount}", { amount: money(preview.dueNow) });
  return t("Change now");
}
