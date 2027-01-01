import { t } from "@neokapi/i18n-react/runtime";
import { Button, Card, CardContent, PageContainer } from "@neokapi/ui-primitives";
import type { BillingPlan, BillingPlansResponse } from "../../types/api";
import { formatCredits, formatDay, formatMoney } from "./format";
import { membersText, soldPlans, suggestedPlan } from "./plans";
import { SellerNote } from "./SellerNote";

export interface TrialOfferProps {
  plans: BillingPlansResponse;
  /** The plan to suggest. */
  suggested?: BillingPlan;
  /** Opens the page where the owner enters a card, for this plan. */
  onStart: (plan: BillingPlan) => void;
  /** Opens the list of the plans. */
  onOtherPlan: () => void;
  /** The time the trial would start. The present one, except in a story or a test. */
  now?: Date;
}

const pricedPlans = (plans: BillingPlansResponse) => soldPlans(plans).filter((p) => p.price);

/** Whether the plans have what TrialOffer shows. */
export function hasTrialOffer(plans: BillingPlansResponse): boolean {
  return Boolean(plans.trial && pricedPlans(plans).length > 0);
}

/**
 * The trial of a new workspace, for its owner: what it has, when the first payment is,
 * and how much. The workspace is read-only until the owner starts it.
 */
export function TrialOffer({
  plans,
  suggested,
  onStart,
  onOtherPlan,
  now = new Date(),
}: TrialOfferProps) {
  const sold = pricedPlans(plans);
  const plan = suggestedPlan(sold, suggested);
  if (!plan?.price || !plans.trial) return null;
  const { days, credits } = plans.trial;
  const { amount, currency } = plan.price;
  const end = new Date(now);
  end.setDate(end.getDate() + days);
  const day = formatDay(end.toISOString());
  return (
    <PageContainer width="wide" className="pb-0" data-testid="trial-offer">
      <Card>
        <CardContent className="flex flex-wrap items-end justify-between gap-x-10 gap-y-4">
          <div className="min-w-0 flex-1 basis-80 space-y-3">
            <h2 className="text-lg font-semibold">{t("Start your trial")}</h2>
            <dl className="grid gap-x-8 gap-y-3 text-sm sm:grid-cols-[auto_auto_1fr]">
              <Fact label={t("Today")} value={formatMoney(0, currency, true)}>
                {t("{days} days of {plan}, with {credits} AI credits", {
                  days,
                  plan: plan.name,
                  credits: formatCredits(credits),
                })}
              </Fact>
              <Fact label={t("From {day}", { day })} value={formatMoney(amount, currency, true)}>
                {`${t("a month plus VAT")} · ${membersText(plan.max_members)}`}
              </Fact>
            </dl>
            <p className="text-sm text-muted-foreground">
              {t(
                "The trial starts when you enter a card. Cancel before {day}, and you pay nothing. The trial credits need a card, and each card gives them once.",
                { day },
              )}
            </p>
            <p className="text-sm text-muted-foreground">
              {t(
                "Were you invited to a workspace? Open the link in your invitation. You need no trial for it.",
              )}
            </p>
            <SellerNote />
          </div>
          <div className="flex flex-wrap gap-3">
            {sold.length > 1 && (
              <Button variant="outline" onClick={onOtherPlan}>
                {t("Choose another plan")}
              </Button>
            )}
            <Button onClick={() => onStart(plan.id)}>{t("Start your trial")}</Button>
          </div>
        </CardContent>
      </Card>
    </PageContainer>
  );
}

function Fact({ label, value, children }: { label: string; value: string; children: string }) {
  return (
    <div>
      <dt className="text-muted-foreground">{label}</dt>
      <dd>
        <span className="text-xl font-semibold tabular-nums">{value}</span>{" "}
        <span className="text-muted-foreground">{children}</span>
      </dd>
    </div>
  );
}
