import { useId, useState, type ReactNode } from "react";
import { ArrowLeft } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import type { PlanChangePreview, PurchaseRequest } from "@neokapi/bowrain-client";
import { Button, PageContainer, PageHeader } from "@neokapi/ui-primitives";
import type { BillingPlansResponse } from "../../types/api";
import { formatCredits, formatDay, formatMoney, monthText } from "./format";
import { PaymentSteps, usePayment, type PaymentCalls, type PaymentFormProps } from "./PaymentSteps";
import { StartNow } from "./StartNow";
import { TestModeNotice } from "./TestModeNotice";

/** What a person can buy on the payment page. */
export type Order =
  | { kind: "plan"; name: string; preview: PlanChangePreview }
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
    : t("Subscribe to {plan}", { plan: order.name });
}

export interface PaymentPageProps extends PaymentCalls {
  order: Order;
  publishableKey: string;
  testMode?: boolean;
  onBack: () => void;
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
          <OrderSummary order={order} />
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
function OrderSummary({ order }: { order: Order }) {
  return (
    <dl className="divide-y divide-border border-y border-border" data-testid="order-summary">
      {order.kind === "plan" ? (
        <PlanRows name={order.name} preview={order.preview} />
      ) : (
        <CreditPackRows pack={order.pack} />
      )}
      <Row label={t("Payment and receipt")}>{t("Link, a company of Stripe")}</Row>
    </dl>
  );
}

function PlanRows({ name, preview }: { name: string; preview: PlanChangePreview }) {
  const { trialEndsAt, currency } = preview;
  const today = formatMoney(preview.dueNow, currency);
  const monthly = formatMoney(preview.amount, currency);
  return (
    <>
      <Row label={name}>
        {t("{count, plural, one {# seat} other {# seats}}", { count: preview.seats })}
      </Row>
      <Row label={t("Today")} strong>
        {trialEndsAt ? today : plusVat(today)}
      </Row>
      {trialEndsAt ? (
        <Row
          label={t("From {day}", { day: formatDay(trialEndsAt) })}
          hint={t("Cancel before then and pay nothing")}
        >
          {monthText(monthly)}
        </Row>
      ) : (
        <Row label={t("Each month")}>{plusVat(monthly)}</Row>
      )}
      <Row label={t("AI credits today")}>{formatCredits(preview.creditsNow)}</Row>
      <Row label={t("AI credits each month")}>{formatCredits(preview.monthlyCredits)}</Row>
    </>
  );
}

function CreditPackRows({ pack }: { pack: BillingPlansResponse["credit_pack"] }) {
  const { credits, price } = pack;
  return (
    <>
      <Row label={t("AI credits")}>{formatCredits(credits)}</Row>
      {price && (
        <Row label={t("Today")} strong hint={t("One payment")}>
          {plusVat(formatMoney(price.amount, price.currency))}
        </Row>
      )}
      <Row label={t("Expiry")}>{t("Never")}</Row>
    </>
  );
}

const plusVat = (amount: string) => t("{amount} plus VAT", { amount });

function Row({
  label,
  hint,
  strong = false,
  children,
}: {
  label: string;
  /** A few words under the row. */
  hint?: string;
  strong?: boolean;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-baseline justify-between gap-x-6 py-3 text-sm">
      <dt className={strong ? "font-medium" : "text-muted-foreground"}>{label}</dt>
      <dd className={strong ? "text-xl font-semibold tabular-nums" : "text-right tabular-nums"}>
        {children}
      </dd>
      {hint && <dd className="basis-full text-right text-xs text-muted-foreground">{hint}</dd>}
    </div>
  );
}
