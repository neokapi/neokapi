import { useId, useState } from "react";
import { ArrowLeft } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import type { PlanPreview, PurchaseRequest } from "@neokapi/bowrain-client";
import { Button, PageContainer, PageHeader } from "@neokapi/ui-primitives";
import type { BillingPlanInfo, BillingPlansResponse } from "../../types/api";
import { formatCredits, formatDay, formatMoney, monthText } from "./format";
import { OrderRow } from "./OrderRow";
import { PaymentSteps, usePayment, type PaymentCalls, type PaymentFormProps } from "./PaymentSteps";
import { membersText } from "./plans";
import { StartNow } from "./StartNow";
import { TestModeNotice } from "./TestModeNotice";

/** What a person can buy on the payment page. */
export type Order =
  | { kind: "plan"; plan: BillingPlanInfo; preview: PlanPreview }
  | { kind: "credit_pack"; pack: BillingPlansResponse["credit_pack"] };

/** What the person has bought. The Billing page confirms it. */
export type Bought = "trial" | PurchaseRequest["kind"];

export function boughtWith(order: Order): Bought {
  return order.kind === "plan" && order.preview.trialEndsAt ? "trial" : order.kind;
}

/** The title of the payment page. */
export function orderTitle(order: Order): string {
  if (order.kind === "credit_pack") return t("Buy credits");
  return order.preview.trialEndsAt
    ? t("Start your trial")
    : t("Subscribe to {plan}", { plan: order.plan.name });
}

export interface PaymentPageProps extends PaymentCalls {
  order: Order;
  publishableKey: string;
  testMode?: boolean;
  onBack: () => void;
  /** Opens the list of the plans. Absent when this one is the only one. */
  onOtherPlan?: () => void;
  /** The form in place of Stripe's, for a story or a test. */
  Form?: React.ComponentType<PaymentFormProps>;
}

/**
 * The page of one purchase: what the person buys on the left, and the form of Stripe on
 * the right. It has no menu, and the way back is above the title.
 */
export function PaymentPage({
  order,
  publishableKey,
  testMode = false,
  onBack,
  onOtherPlan,
  Form,
  ...calls
}: PaymentPageProps) {
  const [startNow, setStartNow] = useState(false);
  const payment = usePayment(startNow, calls);
  const formId = useId();
  return (
    <PageContainer width="standard" data-testid="payment-page">
      <Button
        variant="ghost"
        size="sm"
        className="mb-4 -ml-3"
        disabled={payment.busy}
        onClick={onBack}
      >
        <ArrowLeft aria-hidden />
        {t("Back to Billing")}
      </Button>
      <PageHeader title={orderTitle(order)} />
      {testMode && (
        <div className="mb-8">
          <TestModeNotice />
        </div>
      )}
      <div className="grid gap-8 lg:grid-cols-2 lg:gap-12">
        <div className="space-y-6 lg:sticky lg:top-6 lg:self-start">
          <OrderSummary order={order} onOtherPlan={payment.paid ? undefined : onOtherPlan} />
          {!payment.paid && <StartNow checked={startNow} onChange={setStartNow} />}
        </div>
        <section aria-labelledby={formId}>
          <h2 id={formId} className="sr-only">
            {t("Payment form")}
          </h2>
          {!startNow && (
            <p className="flex min-h-32 items-center justify-center rounded-xl border border-dashed border-border p-6 text-center text-sm text-muted-foreground lg:min-h-80">
              {t("Tick “Start right away” to continue")}
            </p>
          )}
          <PaymentSteps
            payment={payment}
            publishableKey={publishableKey}
            unfinished={t("Your purchase is complete, and the page could not be updated")}
            Form={Form}
          />
        </section>
      </div>
    </PageContainer>
  );
}

/** What the person buys, what it costs today, and what it costs later. */
function OrderSummary({ order, onOtherPlan }: Pick<PaymentPageProps, "order" | "onOtherPlan">) {
  return (
    <dl className="divide-y divide-border border-y border-border" data-testid="order-summary">
      {order.kind === "plan" ? (
        <PlanRows plan={order.plan} preview={order.preview} onOtherPlan={onOtherPlan} />
      ) : (
        <CreditPackRows pack={order.pack} />
      )}
      <OrderRow label={t("Payment and receipt")}>{t("Link, a company of Stripe")}</OrderRow>
    </dl>
  );
}

function PlanRows({
  plan,
  preview,
  onOtherPlan,
}: {
  plan: BillingPlanInfo;
  preview: PlanPreview;
  onOtherPlan?: () => void;
}) {
  const { trialEndsAt, currency } = preview;
  const today = formatMoney(preview.dueNow, currency);
  const monthly = formatMoney(preview.amount, currency);
  return (
    <>
      <OrderRow label={plan.name}>
        {membersText(plan.max_members)}
        {onOtherPlan && (
          <Button
            variant="link"
            size="sm"
            className="ml-3 h-auto p-0 text-sm"
            onClick={onOtherPlan}
          >
            {t("Choose another plan")}
          </Button>
        )}
      </OrderRow>
      <OrderRow label={t("Today")} strong>
        {trialEndsAt ? today : plusVat(today)}
      </OrderRow>
      {trialEndsAt ? (
        <OrderRow
          label={t("From {day}", { day: formatDay(trialEndsAt) })}
          hint={t("Cancel before then and pay nothing")}
        >
          {monthText(monthly)}
        </OrderRow>
      ) : (
        <OrderRow label={t("Each month")}>{plusVat(monthly)}</OrderRow>
      )}
      <OrderRow label={t("AI credits today")}>{formatCredits(preview.creditsNow)}</OrderRow>
      <OrderRow label={t("AI credits each month")}>
        {formatCredits(preview.monthlyCredits)}
      </OrderRow>
    </>
  );
}

function CreditPackRows({ pack }: { pack: BillingPlansResponse["credit_pack"] }) {
  const { credits, price } = pack;
  return (
    <>
      <OrderRow label={t("AI credits")}>{formatCredits(credits)}</OrderRow>
      {price && (
        <OrderRow label={t("Today")} strong hint={t("One payment")}>
          {plusVat(formatMoney(price.amount, price.currency))}
        </OrderRow>
      )}
      <OrderRow label={t("Expiry")}>{t("Never")}</OrderRow>
    </>
  );
}

const plusVat = (amount: string) => t("{amount} plus VAT", { amount });
