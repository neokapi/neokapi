import { useState, useEffect, useCallback, useMemo } from "react";
import {
  useWorkspace,
  useApi,
  useAuth,
  SettingsSkeleton,
  Card,
  CardContent,
  BillingUnavailable,
  BillingView,
  CreditLedger,
  ALL_OPERATIONS,
  operationLabel,
  ModelUsageTable,
  editorSeatsKey,
  formatCredits,
  parseAppError,
  useSeatPrice,
  type BillingActions,
  type BillingMode,
  type BillingOverview,
  type BillingPlansResponse,
  type Bought,
  type CreditLedgerPage,
  type ModelUsage,
  type RunnerUsage,
} from "@neokapi/ui";
import type { BillingAccount, BillingInvoice, Purchase } from "@neokapi/bowrain-client";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { t } from "@neokapi/i18n-react/runtime";
import { usePlatform } from "../../platform";
import { SettingsPage } from "./settings-page";

/** Ledger rows per page; the server caps the window at its own maximum. */
const LEDGER_PAGE_SIZE = 25;

/** How often, and how many times, the page looks whether an open payment is complete. */
const SETTLE_INTERVAL_MS = 1500;
const SETTLE_ATTEMPTS = 12;

function UsageBreakdownRow({ label, value }: { label: string; value: number }) {
  return (
    <div className="flex items-center justify-between border-b border-border/50 py-1.5 last:border-b-0">
      <span className="text-sm text-muted-foreground">{label}</span>
      <span className="font-mono text-sm text-foreground">{formatCredits(value)}</span>
    </div>
  );
}

function modeOf(
  isOwner: boolean,
  desktop: boolean,
  overview: BillingOverview | null,
  plans: BillingPlansResponse | null,
): BillingMode {
  if (!isOwner) return "member";
  // A plan the workspace pays for stays in the owner's hands on a server that
  // sells none now.
  const sells =
    overview?.stripeSubscriptionId !== undefined ||
    plans?.credit_pack.purchasable ||
    plans?.plans.some((p) => p.purchasable);
  if (!sells) return "unsold";
  if (desktop) return "browser";
  return plans?.publishable_key ? "page" : "stripe";
}

/** Whether an answer is that of a server without billing. */
function hasNoBilling(err: unknown): boolean {
  const { status, raw } = parseAppError(err);
  return (
    status === 503 && (raw as { error?: unknown } | undefined)?.error === "billing not configured"
  );
}

/** Whether the workspace waits for a payment that is on its way. */
function waitsForPayment(account: BillingAccount | null): boolean {
  const sub = account?.subscription;
  return Boolean(sub?.waiting || sub?.openInvoice);
}

/** Whether the overview has the plan that the account has. */
function samePlan(overview: BillingOverview, account: BillingAccount): boolean {
  const sub = account.subscription;
  if (!sub) return overview.stripeSubscriptionId === undefined;
  return (
    overview.subscription.status === sub.status &&
    overview.subscription.seatCount === sub.seats &&
    overview.stripeSubscriptionId !== undefined
  );
}

export function SettingsBillingRoute() {
  const { activeWorkspace } = useWorkspace();
  const { user } = useAuth();
  const api = useApi();
  const platform = usePlatform();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const ws = activeWorkspace?.slug ?? "";
  const isOwner = activeWorkspace?.role === "owner";
  const desktop = platform.kind === "desktop";

  // The payment form that a bank sent the owner back from.
  const search = useSearch({ strict: false }) as {
    payment?: string;
    card?: string;
    bought?: Bought;
  };
  // What the owner bought on the payment page just before.
  const [bought] = useState(search.bought);
  const [returnedForm] = useState(
    search.card
      ? { id: search.card, card: true }
      : search.payment
        ? { id: search.payment, card: false }
        : undefined,
  );

  const [overview, setOverview] = useState<BillingOverview | null>(null);
  const [plans, setPlans] = useState<BillingPlansResponse | null>(null);
  const [account, setAccount] = useState<BillingAccount | null>(null);
  const [accountError, setAccountError] = useState<unknown>(null);
  const [invoices, setInvoices] = useState<BillingInvoice[]>([]);
  const [purchases, setPurchases] = useState<Purchase[]>([]);
  const [modelUsage, setModelUsage] = useState<ModelUsage[]>([]);
  const [runnerUsage, setRunnerUsage] = useState<RunnerUsage[]>([]);
  // One /usage read answers both billing panels: `usage_by_operation` is summed
  // in SQL over the whole window (the operation filter does not narrow it), and
  // `entries` is the page that filter does narrow.
  const [ledgerPage, setLedgerPage] = useState<CreditLedgerPage | null>(null);
  const [ledgerLoading, setLedgerLoading] = useState(false);
  const [ledgerOperation, setLedgerOperation] = useState<string>(ALL_OPERATIONS);
  const [ledgerOffset, setLedgerOffset] = useState(0);
  const [loaded, setLoaded] = useState(false);
  /** Why the overview could not be read, apart from a server without billing. */
  const [failed, setFailed] = useState<unknown>(null);

  const mode = modeOf(isOwner, desktop, overview, plans);
  const editors = useSeatPrice(ws)?.seats;
  const readsAccount = mode === "page" || mode === "stripe" || mode === "browser";

  const readOverview = useCallback(async () => {
    const got = await api.billingGetOverview(ws);
    setOverview(got);
    return got;
  }, [api, ws]);

  const load = useCallback(async () => {
    setFailed(null);
    void api
      .billingGetModelUsage(ws)
      .then((r) => {
        setModelUsage(r.model_usage ?? []);
        setRunnerUsage(r.runner_usage ?? []);
      })
      .catch(() => {});
    try {
      // The page needs both: the plans tell what the owner can do on it.
      const [, sold] = await Promise.all([readOverview(), api.billingGetPlans(ws)]);
      setPlans(sold);
    } catch (err) {
      if (!hasNoBilling(err)) setFailed(err);
    } finally {
      setLoaded(true);
    }
  }, [api, ws, readOverview]);

  useEffect(() => {
    if (ws) void load();
  }, [ws, load]);

  /** Reads the paid plan, and the record of the workspace after it. */
  const readAccount = useCallback(async () => {
    const got = await api.billingGetAccount(ws);
    setAccount(got);
    setAccountError(null);
    return got;
  }, [api, ws]);

  const readInvoices = useCallback(async () => {
    setInvoices(await api.billingGetInvoices(ws));
  }, [api, ws]);

  const readPurchases = useCallback(async () => {
    setPurchases(await api.billingGetPurchases(ws));
  }, [api, ws]);

  useEffect(() => {
    if (!ws || !readsAccount) return;
    void (async () => {
      try {
        const got = await readAccount();
        // The server has just updated a record that was behind Stripe.
        setOverview((had) => {
          if (had && !samePlan(had, got)) void readOverview().catch(() => {});
          return had;
        });
        await readPurchases();
      } catch (err) {
        setAccountError(err);
      }
    })();
    void readInvoices().catch(() => {});
  }, [ws, readsAccount, readAccount, readInvoices, readOverview, readPurchases]);

  const refresh = useCallback(
    async (options?: { settled?: boolean }) => {
      let got = await readAccount();
      for (let i = 0; options?.settled && waitsForPayment(got) && i < SETTLE_ATTEMPTS; i++) {
        await new Promise((resolve) => setTimeout(resolve, SETTLE_INTERVAL_MS));
        got = await readAccount();
      }
      await Promise.all([
        readOverview(),
        readInvoices().catch(() => {}),
        readPurchases().catch(() => {}),
        api.billingGetPlans(ws).then(setPlans, () => {}),
        queryClient.invalidateQueries({ queryKey: editorSeatsKey(ws) }),
        // The strip above the pages of a read-only workspace comes from here.
        queryClient.invalidateQueries({ queryKey: ["caller-permissions", ws] }),
      ]);
      return !options?.settled || !waitsForPayment(got);
    },
    [api, queryClient, ws, readAccount, readInvoices, readOverview, readPurchases],
  );

  useEffect(() => {
    if (!ws) return;
    setLedgerLoading(true);
    void api
      .billingGetLedgerPage(ws, {
        limit: LEDGER_PAGE_SIZE,
        offset: ledgerOffset,
        operation: ledgerOperation === ALL_OPERATIONS ? undefined : ledgerOperation,
      })
      .then(setLedgerPage)
      .catch(() => {})
      .finally(() => setLedgerLoading(false));
  }, [api, ws, ledgerOperation, ledgerOffset]);

  // The address has a payment only until it is read, so a reload does not finish it or
  // confirm it again.
  useEffect(() => {
    if (!returnedForm && !bought) return;
    void navigate({
      to: ".",
      search: (prev: Record<string, unknown>) => ({
        ...prev,
        payment: undefined,
        card: undefined,
        bought: undefined,
      }),
      replace: true,
    });
  }, [bought, navigate, returnedForm]);

  const publishableKey = plans?.publishable_key ?? "";
  const actions = useMemo<BillingActions>(() => {
    const page = `${window.location.origin}/${ws}/settings/billing`;
    return {
      preview: (choice) => api.billingPreviewChange(ws, choice),
      change: (confirmed, startNow) => api.billingChangePlan(ws, confirmed, startNow),
      cancel: () => api.billingCancelPlan(ws),
      keep: () => api.billingKeepPlan(ws),
      pay: () => api.billingPayInvoice(ws),
      withdraw: (purchaseId) => api.billingWithdraw(ws, purchaseId),
      buy: (request) =>
        void navigate({
          to: "/$workspace/settings/billing/pay",
          params: { workspace: ws },
          search: request.kind === "plan" ? { seats: request.seats } : {},
        }),
      openCardForm: (look) =>
        // Stripe replaces the text in braces with the id of the form.
        api.billingOpenPayment(
          ws,
          { kind: "card" },
          `${page}?card={CHECKOUT_SESSION_ID}`,
          false,
          look,
        ),
      finishForm: (id) => api.billingFinishPayment(ws, id),
      confirmWithBank: async (clientSecret) => {
        const { confirmPayment } = await import("@neokapi/ui/components/billing/stripe.ts");
        await confirmPayment(publishableKey, clientSecret);
      },
      refresh,
      openStripe: async (what, startNow) => {
        const { url } =
          what === "manage"
            ? await api.billingCreatePortal(ws, page)
            : what === "credits"
              ? await api.billingBuyCredits(ws, `${page}?credits=purchased`, page, startNow)
              : await api.billingCreateCheckout(
                  ws,
                  what.plan,
                  `${page}?success=true`,
                  page,
                  what.seats,
                  startNow,
                );
        window.location.href = url;
      },
      openInBrowser: async () => {
        const base = await platform.webBaseUrl?.();
        if (!base) throw new Error(t("The address of the server is unknown"));
        platform.openExternal(`${base.replace(/\/$/, "")}/${ws}/settings/billing`);
      },
      openPeople: () =>
        void navigate({ to: "/$workspace/settings/people", params: { workspace: ws } }),
    };
  }, [api, navigate, platform, publishableKey, refresh, ws]);

  // Per-operation credit SPEND for the window, summed by the server. Rows are
  // whatever the deployment actually charged, so a newly-added operation shows
  // up here instead of vanishing from a fixed list. Debits only, by
  // definition: a purchase is not consumption.
  const usageRows = Object.entries(ledgerPage?.usage_by_operation ?? {})
    .filter(([, value]) => value !== 0)
    .sort((a, b) => b[1] - a[1]);
  const usageTotal = usageRows.reduce((sum, [, value]) => sum + value, 0);

  // The ledger's chips filter the TABLE, so they read the window's whole
  // operation vocabulary — spend plus the purchases, grants, expiries and
  // resets. Derived from the spend breakdown they could not offer the very
  // operations the rows underneath were showing. Largest movement first, by
  // magnitude, so a big grant and a big spend rank alike.
  const ledgerOperations = Object.entries(ledgerPage?.net_by_operation ?? {})
    .sort((a, b) => Math.abs(b[1]) - Math.abs(a[1]))
    .map(([op]) => op);

  // A new workspace has no transaction yet.
  const hasUsage = ledgerOperations.length > 0 || modelUsage.length > 0 || runnerUsage.length > 0;

  if (!activeWorkspace) return null;
  if (!loaded) return <SettingsSkeleton />;

  if (!overview || !plans) {
    return (
      <SettingsPage page={t("Billing")}>
        <BillingUnavailable error={failed} onRetry={() => void load()} />
      </SettingsPage>
    );
  }

  return (
    <SettingsPage page={t("Billing")}>
      <BillingView
        overview={overview}
        plans={plans}
        mode={mode}
        account={account ?? undefined}
        accountError={accountError}
        invoices={invoices}
        purchases={purchases}
        user={user ?? undefined}
        seats={editors}
        returnedForm={returnedForm}
        bought={bought}
        actions={actions}
      >
        {hasUsage && (
          <>
            {usageRows.length > 0 && (
              <Card>
                <CardContent>
                  {usageRows.map(([op, value]) => (
                    <UsageBreakdownRow key={op} label={operationLabel(op)} value={value} />
                  ))}
                  <div className="mt-1 flex items-center justify-between border-t border-border pt-2 font-medium">
                    <span className="text-sm text-foreground">{t("Total")}</span>
                    <span className="font-mono text-sm text-foreground">
                      {formatCredits(usageTotal)}
                    </span>
                  </div>
                </CardContent>
              </Card>
            )}
            {(modelUsage.length > 0 || runnerUsage.length > 0) && (
              <Card>
                <CardContent>
                  <ModelUsageTable entries={modelUsage} runnerEntries={runnerUsage} />
                </CardContent>
              </Card>
            )}
            <Card>
              <CardContent>
                <CreditLedger
                  entries={ledgerPage?.entries ?? []}
                  operations={ledgerOperations}
                  operation={ledgerOperation}
                  onOperationChange={(op) => {
                    setLedgerOperation(op);
                    setLedgerOffset(0);
                  }}
                  total={ledgerPage?.total ?? 0}
                  limit={ledgerPage?.limit || LEDGER_PAGE_SIZE}
                  offset={ledgerPage?.offset ?? 0}
                  onOffsetChange={setLedgerOffset}
                  loading={ledgerLoading}
                />
              </CardContent>
            </Card>
          </>
        )}
      </BillingView>
    </SettingsPage>
  );
}
