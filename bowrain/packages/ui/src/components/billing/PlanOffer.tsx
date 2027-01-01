import { useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { cn } from "@neokapi/ui-primitives";
import type { BillingPlan, BillingPlanInfo, BillingPlansResponse } from "../../types/api";
import { formatCredits, formatMoney } from "./format";
import { PlanCard } from "./PlanCard";
import { limitTexts, monthlyCreditsText, suggestedPlan } from "./plans";
import { SellerNote } from "./SellerNote";
import { StartNow } from "./StartNow";

export interface PlanOfferProps {
  /** The plans that the owner can buy, from the lowest. */
  plans: BillingPlanInfo[];
  /** The plan to suggest. */
  suggested?: BillingPlan;
  /** What the subscription starts with, for a workspace that has a trial. */
  trial?: BillingPlansResponse["trial"];
  /**
   * The payment is on a page of Stripe, which has no place for the request for an
   * immediate start. The person makes it here.
   */
  atStripe?: boolean;
  busy?: boolean;
  /** Opens the payment for a plan. */
  onChoose: (plan: BillingPlan, startNow: boolean) => void;
}

/** The plans for a workspace without one. Each card leads to the payment for its plan. */
export function PlanOffer({
  plans,
  suggested,
  trial,
  atStripe = false,
  busy = false,
  onChoose,
}: PlanOfferProps) {
  const [startNow, setStartNow] = useState(false);
  const first = suggestedPlan(plans, suggested);
  return (
    <div className="space-y-4" data-testid="plan-offer">
      {trial && (
        <p className="text-sm">
          {t(
            "{days} days free with {credits} AI credits, then the price of the plan. Each card gives the trial credits once.",
            { days: trial.days, credits: formatCredits(trial.credits) },
          )}
        </p>
      )}
      {atStripe && (
        <div className="space-y-1">
          <StartNow checked={startNow} onChange={setStartNow} disabled={busy} />
          <SellerNote />
        </div>
      )}
      <div
        className={cn(
          "grid gap-6 pt-2 sm:grid-cols-[repeat(auto-fit,minmax(15rem,1fr))]",
          plans.length === 1 && "max-w-md",
        )}
      >
        {plans.map((plan) => (
          <PlanCard
            key={plan.id}
            name={plan.name}
            price={
              plan.price ? formatMoney(plan.price.amount, plan.price.currency, true) : undefined
            }
            period={t("a month plus VAT")}
            credits={monthlyCreditsText(plan.monthly_credits)}
            features={limitTexts(plan).map((label) => ({ label, included: true }))}
            recommended={plans.length > 1 && plan === first}
            ctaLabel={t("Choose {plan}", { plan: plan.name })}
            disabled={busy || (atStripe && !startNow)}
            onSelect={() => onChoose(plan.id, startNow)}
          />
        ))}
      </div>
    </div>
  );
}
