import { useEffect } from "react";
import { useQuery } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import {
  BillingUnavailable,
  PageContainer,
  PaymentPage,
  SettingsSkeleton,
  boughtWith,
  orderTitle,
  useApi,
  useWorkspace,
  type BillingOverview,
  type BillingPlansResponse,
  type Order,
} from "@neokapi/ui";
import type { PlanChangePreview } from "@neokapi/bowrain-client";
import { usePlatform } from "../../platform";
import { billingPlansQueryOptions } from "../../queries";
import type { PaySearch } from "../pay-search";

/** Whether the owner can buy it here. Billing shows the reason when not. */
function canBuy(seats: number | undefined, plans: BillingPlansResponse, overview: BillingOverview) {
  if (!plans.publishable_key) return false;
  if (seats === undefined) return plans.credit_pack.purchasable && !overview.readOnly;
  return (
    overview.stripeSubscriptionId === undefined &&
    plans.plans.some((p) => p.id === "team" && p.purchasable)
  );
}

/** The payment page: the first payment of a plan with `?seats`, and a credit pack without. */
export function PayRoute() {
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const { seats } = useSearch({ strict: false }) as PaySearch;
  const api = useApi();
  const navigate = useNavigate();
  // The desktop app opens Billing in the browser for a payment.
  const allowed = usePlatform().kind === "web" && activeWorkspace?.role === "owner";

  const plans = useQuery({ ...billingPlansQueryOptions(api, ws), enabled: allowed });
  // What the page shows is what the person pays, so it is read each time.
  const fresh = { enabled: allowed, gcTime: 0, staleTime: Infinity, retry: false };
  const overview = useQuery({
    ...fresh,
    queryKey: ["billing-overview", ws],
    queryFn: () => api.billingGetOverview(ws),
  });
  const buyable = plans.data && overview.data && canBuy(seats, plans.data, overview.data);
  const preview = useQuery({
    ...fresh,
    queryKey: ["billing-preview", ws, seats],
    queryFn: () => api.billingPreviewChange(ws, { plan: "team", seats: seats ?? 1 }),
    enabled: buyable === true && seats !== undefined,
  });

  // One navigation in an effect. The Navigate component starts another one with each
  // render, and this page renders until Billing is loaded.
  const leave = !allowed || buyable === false;
  useEffect(() => {
    if (!leave) return;
    void navigate({
      to: "/$workspace/settings/billing",
      params: { workspace: ws },
      replace: true,
    });
  }, [leave, navigate, ws]);

  if (leave) return <SettingsSkeleton />;
  const failed = [plans, overview, preview].find((q) => q.error);
  if (failed) {
    return (
      <PageContainer width="standard">
        <BillingUnavailable error={failed.error} onRetry={() => void failed.refetch()} />
      </PageContainer>
    );
  }
  const order = plans.data && orderOf(seats, plans.data, preview.data);
  if (!order || !overview.data) return <SettingsSkeleton />;
  return (
    <Payment
      ws={ws}
      order={order}
      publishableKey={plans.data.publishable_key ?? ""}
      testMode={overview.data.testMode}
    />
  );
}

function orderOf(
  seats: number | undefined,
  plans: BillingPlansResponse,
  preview: PlanChangePreview | undefined,
): Order | undefined {
  if (seats === undefined) return { kind: "credit_pack", pack: plans.credit_pack };
  const name = plans.plans.find((p) => p.id === "team")?.name ?? "";
  return preview && { kind: "plan", name, preview };
}

function Payment({
  ws,
  order,
  publishableKey,
  testMode,
}: {
  ws: string;
  order: Order;
  publishableKey: string;
  testMode?: boolean;
}) {
  const api = useApi();
  const navigate = useNavigate();
  const title = orderTitle(order);
  useEffect(() => {
    document.title = `${title} · Bowrain`;
  }, [title]);

  const billing = { to: "/$workspace/settings/billing", params: { workspace: ws } } as const;
  return (
    <PaymentPage
      order={order}
      publishableKey={publishableKey}
      testMode={testMode}
      open={(look) =>
        api.billingOpenPayment(
          ws,
          order.kind === "plan"
            ? { kind: "plan", plan: order.preview.plan, seats: order.preview.seats }
            : { kind: "credit_pack" },
          // A bank sends the person back to Billing, which finishes the form. Stripe
          // replaces the text in braces with the id of the form.
          `${window.location.origin}/${ws}/settings/billing?payment={CHECKOUT_SESSION_ID}`,
          true,
          look,
        )
      }
      finish={(id) => api.billingFinishPayment(ws, id)}
      // The form is paid, so the way back does not lead to it.
      onFinished={() =>
        void navigate({ ...billing, search: { bought: boughtWith(order) }, replace: true })
      }
      onBack={() => void navigate(billing)}
    />
  );
}
