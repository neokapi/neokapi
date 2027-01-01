import { useCallback, useEffect, useId, useRef, useState } from "react";
import { Loader2 } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import type {
  PaidSubscription,
  PaymentCard,
  PaymentOutcome,
  PlanPreview,
} from "@neokapi/bowrain-client";
import {
  Badge,
  Button,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Skeleton,
} from "@neokapi/ui-primitives";
import { ErrorNotice } from "../../errors/ErrorNotice";
import type { BillingPlan, BillingPlanInfo } from "../../types/api";
import { CardText } from "./CardText";
import { formatCredits, formatDay, formatMoney } from "./format";
import { OrderRow } from "./OrderRow";
import { PlanTooSmall, isPlanTooSmall } from "./PlanTooSmall";
import { membersText, monthlyCreditsText } from "./plans";
import { isRefusal } from "./refusal";
import { SellerNote } from "./SellerNote";
import { StartNow } from "./StartNow";

interface PlanChangeProps {
  /** The plans that the owner can buy, from the lowest. */
  plans: BillingPlanInfo[];
  /** What the workspace pays for now. */
  subscription: PaidSubscription;
  /** The card that pays. Absent when Stripe shares none. */
  card?: PaymentCard;
  onPreview: (plan: BillingPlan) => Promise<PlanPreview>;
  /** Makes the change that the preview has. */
  onConfirm: (preview: PlanPreview, startNow: boolean) => Promise<PaymentOutcome>;
  /** The change is made, or waits for the bank of the card. */
  onChanged: (preview: PlanPreview, outcome: PaymentOutcome) => void;
  /** Opens the form for another card, after the bank declined this one. */
  onNewCard: () => void;
  /** Opens the page where the owner removes members. */
  onOpenPeople: () => void;
}

export interface PlanChangeDialogProps extends PlanChangeProps {
  open: boolean;
  onClose: () => void;
}

/**
 * The step from one paid plan to another: the plans, what the chosen one costs and when it
 * starts, and one button that makes the change with the card of the workspace.
 *
 * It closes before the card's bank asks for a confirmation, because Stripe shows that
 * window outside of the dialog, where a modal dialog lets nobody click.
 */
export function PlanChangeDialog({ open, onClose, ...props }: PlanChangeDialogProps) {
  const [busy, setBusy] = useState(false);
  return (
    <Dialog open={open} onOpenChange={(next) => !next && !busy && onClose()}>
      <DialogContent
        aria-describedby={undefined}
        // The facts come after the choice, so the top stays in place.
        className="top-4 max-h-[calc(100dvh-2rem)] translate-y-0 grid-rows-[auto_minmax(0,1fr)_auto] sm:top-[8dvh] sm:max-h-[84dvh] sm:max-w-md"
      >
        <PlanChange busy={busy} setBusy={setBusy} {...props} />
      </DialogContent>
    </Dialog>
  );
}

type Failure = { of: "preview" | "change"; error: unknown };

function PlanChange({
  plans,
  subscription,
  card,
  busy,
  setBusy,
  onPreview,
  onConfirm,
  onChanged,
  onNewCard,
  onOpenPeople,
}: PlanChangeProps & { busy: boolean; setBusy: (busy: boolean) => void }) {
  const name = useId();
  const [plan, setPlan] = useState<BillingPlan>();
  const [preview, setPreview] = useState<PlanPreview | null>(null);
  const [failure, setFailure] = useState<Failure | null>(null);
  const [outdated, setOutdated] = useState(false);
  const [startNow, setStartNow] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const read = useRef(onPreview);
  read.current = onPreview;

  useEffect(() => {
    if (plan === undefined) return;
    let current = true;
    setPreview(null);
    setFailure(null);
    read.current(plan).then(
      (p) => current && setPreview(p),
      (error: unknown) => current && setFailure({ of: "preview", error }),
    );
    return () => {
      current = false;
    };
  }, [attempt, plan]);

  const readAgain = useCallback(() => setAttempt((n) => n + 1), []);

  const choose = (id: BillingPlan) => {
    setOutdated(false);
    setStartNow(false);
    setPlan(id);
  };

  const confirm = async (confirmed: PlanPreview) => {
    setBusy(true);
    setFailure(null);
    setOutdated(false);
    try {
      onChanged(confirmed, await onConfirm(confirmed, startNow));
    } catch (error) {
      if (isRefusal(error, "previewOutdated")) {
        setOutdated(true);
        readAgain();
      } else {
        setFailure({ of: "change", error });
      }
    } finally {
      setBusy(false);
    }
  };

  const pays = preview !== null && preview.dueNow > 0;
  return (
    <>
      <DialogHeader>
        <DialogTitle>{t("Change plan")}</DialogTitle>
      </DialogHeader>
      <div className="-mx-4 space-y-4 overflow-y-auto overscroll-contain px-4 py-1">
        <fieldset className="space-y-2">
          <legend className="sr-only">{t("Plans")}</legend>
          {plans.map((p) => (
            <PlanChoice
              key={p.id}
              name={name}
              plan={p}
              present={p.id === subscription.plan}
              checked={p.id === plan}
              disabled={busy}
              onChoose={() => choose(p.id)}
            />
          ))}
        </fieldset>
        {outdated && (
          <p role="status" className="text-sm font-medium text-warning-ink">
            {t("The amount has changed. Look at it again.")}
          </p>
        )}
        {failure && (
          <ChangeFailed
            failure={failure}
            onRetry={readAgain}
            onNewCard={onNewCard}
            onOpenPeople={onOpenPeople}
          />
        )}
        {plan !== undefined && !preview && !failure && <LoadingFacts />}
        {preview && <ChangeFacts preview={preview} card={card} />}
        {pays && (
          <div className="space-y-2">
            <StartNow checked={startNow} onChange={setStartNow} disabled={busy} />
            <SellerNote />
          </div>
        )}
      </div>
      <DialogFooter>
        <Button
          disabled={!preview || busy || (pays && !startNow)}
          aria-busy={busy}
          onClick={() => preview && void confirm(preview)}
        >
          {busy && <Loader2 aria-hidden className="animate-spin" />}
          {preview ? confirmText(preview, plans) : t("Change plan")}
        </Button>
      </DialogFooter>
    </>
  );
}

/** One plan to choose, with its price, its credits and how many people it is for. */
function PlanChoice({
  name,
  plan,
  present,
  checked,
  disabled,
  onChoose,
}: {
  name: string;
  plan: BillingPlanInfo;
  /** The workspace has this plan. */
  present: boolean;
  checked: boolean;
  disabled: boolean;
  onChoose: () => void;
}) {
  const ids = { name: useId(), facts: useId() };
  return (
    <label
      className={`flex gap-3 rounded-lg border border-border p-3 text-sm has-checked:border-primary has-checked:bg-primary/5 has-focus-visible:ring-2 has-focus-visible:ring-ring ${present ? "bg-muted/50" : "cursor-pointer"}`}
    >
      <input
        type="radio"
        name={name}
        checked={checked}
        disabled={present || disabled}
        onChange={onChoose}
        aria-labelledby={ids.name}
        aria-describedby={ids.facts}
        className="mt-0.5 size-4 shrink-0 accent-primary outline-none dark:scheme-dark"
      />
      <span className="min-w-0 flex-1">
        <span className="flex flex-wrap items-baseline justify-between gap-x-4">
          <span className="flex items-center gap-2 font-medium">
            <span id={ids.name}>{plan.name}</span>
            {present && <Badge variant="secondary">{t("Your plan")}</Badge>}
          </span>
          {plan.price && (
            <span className="tabular-nums">
              {t("{amount} a month", {
                amount: formatMoney(plan.price.amount, plan.price.currency, true),
              })}
            </span>
          )}
        </span>
        <span id={ids.facts} className="block text-muted-foreground">
          {[monthlyCreditsText(plan.monthly_credits), membersText(plan.max_members)].join(" · ")}
        </span>
      </span>
    </label>
  );
}

/** What the change costs today and later, and when it starts. */
function ChangeFacts({ preview, card }: { preview: PlanPreview; card?: PaymentCard }) {
  const { dueNow, credit, currency, trialEndsAt } = preview;
  const money = (amount: number) => formatMoney(amount, currency);
  return (
    <dl
      className="divide-y divide-border border-y border-border"
      aria-live="polite"
      data-testid="plan-change-facts"
    >
      <OrderRow label={t("Due today")} strong>
        {money(dueNow)}
        {dueNow > 0 && (
          <span className="ml-1.5 text-sm font-normal text-muted-foreground">
            {preview.vatIncluded ? t("incl. VAT") : t("plus VAT")}
          </span>
        )}
      </OrderRow>
      {credit > 0 && (
        <OrderRow label={t("Back for the rest of this month")}>
          {t("{amount}, already taken off", { amount: money(credit) })}
        </OrderRow>
      )}
      <OrderRow label={t("Each month")}>
        {t("{amount} plus VAT", { amount: money(preview.amount) })}
      </OrderRow>
      <OrderRow label={t("AI credits each month")}>
        {formatCredits(preview.monthlyCredits)}
      </OrderRow>
      <OrderRow label={t("Starts")}>
        {preview.atOnce ? t("Today") : formatDay(preview.startsAt)}
      </OrderRow>
      {trialEndsAt && <OrderRow label={t("First payment")}>{formatDay(trialEndsAt)}</OrderRow>}
      {dueNow > 0 && card && (
        <OrderRow label={t("Card")}>
          <CardText card={card} />
        </OrderRow>
      )}
    </dl>
  );
}

function LoadingFacts() {
  return (
    <div className="space-y-3 border-y border-border py-3" aria-busy="true">
      <span role="status" className="sr-only">
        {t("Reading the price")}
      </span>
      <Skeleton className="h-6 w-full" />
      <Skeleton className="h-4 w-full" />
      <Skeleton className="h-4 w-full" />
      <Skeleton className="h-4 w-full" />
    </div>
  );
}

/** Why there is no price, or no change, and the next step for the reasons that have one. */
function ChangeFailed({
  failure: { of, error },
  onRetry,
  onNewCard,
  onOpenPeople,
}: {
  failure: Failure;
  onRetry: () => void;
  onNewCard: () => void;
  onOpenPeople: () => void;
}) {
  if (isPlanTooSmall(error)) return <PlanTooSmall error={error} onOpenPeople={onOpenPeople} />;
  return (
    <div className="space-y-3">
      <ErrorNotice
        error={error}
        title={of === "change" ? t("The plan did not change") : t("The price could not be read")}
        onRetry={of === "preview" ? onRetry : undefined}
      />
      {isRefusal(error, "cardDeclined") && (
        <Button variant="outline" size="sm" onClick={onNewCard}>
          {t("Use another card")}
        </Button>
      )}
    </div>
  );
}

function confirmText(preview: PlanPreview, plans: BillingPlanInfo[]): string {
  if (preview.dueNow > 0) {
    return t("Change and pay {amount}", {
      amount: formatMoney(preview.dueNow, preview.currency),
    });
  }
  if (!preview.atOnce) return t("Change on {day}", { day: formatDay(preview.startsAt) });
  return t("Change to {plan}", {
    plan: plans.find((p) => p.id === preview.plan)?.name ?? preview.plan,
  });
}
