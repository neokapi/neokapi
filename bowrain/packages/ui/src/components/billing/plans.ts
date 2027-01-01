import { t } from "@neokapi/i18n-react/runtime";
import { NO_PLAN } from "@neokapi/bowrain-client";
import type { BillingPlan, BillingPlanInfo, BillingPlansResponse } from "../../types/api";
import { formatCredits } from "./format";

// The plans, with their names, prices and limits, come from the server. Nothing here
// depends on which plans there are.

/** The value of a limit that a plan does not have. */
export const UNLIMITED = -1;

/** The plans that the owner can buy in the app, from the lowest. */
export function soldPlans(plans: BillingPlansResponse | undefined): BillingPlanInfo[] {
  return plans?.plans.filter((p) => p.purchasable) ?? [];
}

/** The plan to suggest: the one with this id when it is for sale, or else the first. */
export function suggestedPlan(
  sold: BillingPlanInfo[],
  id: BillingPlan | undefined,
): BillingPlanInfo | undefined {
  return sold.find((p) => p.id === id) ?? sold[0];
}

/** The name of a plan. Without the list of the server, and for an old plan, it is the id. */
export function planName(id: BillingPlan, plans?: BillingPlansResponse): string {
  if (id === NO_PLAN) return t("No plan");
  const name = plans?.plans.find((p) => p.id === id)?.name;
  return name ?? id.charAt(0).toUpperCase() + id.slice(1);
}

/** How many people a plan is for, in a few words. */
export function membersText(limit: number): string {
  return limit === UNLIMITED
    ? t("Everyone included")
    : t("{count, plural, one {# person} other {Up to # people}}", { count: limit });
}

/** The AI credits that each paid month adds, in a few words. */
export function monthlyCreditsText(credits: number): string {
  return credits === UNLIMITED
    ? t("Unlimited AI credits")
    : t("{credits} AI credits each month", { credits: formatCredits(credits) });
}

/** What a plan is limited to, from the members down. */
export function limitTexts(
  plan: Pick<BillingPlanInfo, "max_members" | "max_markets" | "max_brands">,
): string[] {
  return [
    membersText(plan.max_members),
    plan.max_markets === UNLIMITED
      ? t("Unlimited markets")
      : t("{count, plural, one {# market} other {# markets}}", { count: plan.max_markets }),
    plan.max_brands === UNLIMITED
      ? t("Unlimited brands")
      : t("{count, plural, one {# brand} other {# brands}}", { count: plan.max_brands }),
  ];
}
