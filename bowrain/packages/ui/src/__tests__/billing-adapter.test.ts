import { describe, it, expect, vi, beforeEach, afterEach } from "vite-plus/test";
import { RestApiAdapter } from "../api/rest-adapter";

/**
 * These tests pin the billing adapter against the payloads the SERVER actually
 * sends (Go, snake_case).
 *
 * They exist because the billing types were hand-written in camelCase against an
 * API that never existed, and nothing caught it: `overview.credits` was always
 * undefined, so the credit card silently never rendered; the usage breakdown
 * rendered the string "undefined"; the ledger called a route that does not exist;
 * and checkout redirected to `undefined`. A mapping that is asserted against the
 * real wire shape is the only thing that keeps that from happening again.
 */

function mockFetch(body: unknown) {
  const fetchMock = vi.fn().mockResolvedValue({
    ok: true,
    status: 200,
    json: async () => body,
    text: async () => JSON.stringify(body),
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function adapter() {
  return new RestApiAdapter("http://server");
}

beforeEach(() => {
  vi.restoreAllMocks();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("billingGetOverview", () => {
  it("maps the server's snake_case payload into the UI shape", async () => {
    mockFetch({
      plan: "team",
      status: "active",
      credits_total: 2_000_000,
      credits_used: 123_000,
      credits_remaining: 1_877_000,
      spendable_credits: 2_077_000,
      credits_from: "2026-07-14T09:00:00Z",
      next_credits_at: "2026-08-14T09:00:00Z",
      subscription: {
        workspace_id: "ws-1",
        plan: "team",
        status: "active",
        stripe_customer_id: "cus_123",
        stripe_subscription_id: "sub_123",
        trial_ends_at: "2026-07-25T00:00:00Z",
      },
    });

    const overview = await adapter().billingGetOverview("acme");

    expect(overview.subscription.plan).toBe("team");
    expect(overview.subscription.trialEndsAt).toBe("2026-07-25T00:00:00Z");
    // The credit card renders only when this is defined — it never was.
    expect(overview.credits.creditsTotal).toBe(2_000_000);
    expect(overview.credits.creditsUsed).toBe(123_000);
    expect(overview.credits.from).toBe("2026-07-14T09:00:00Z");
    expect(overview.credits.nextAt).toBe("2026-08-14T09:00:00Z");
    expect(overview.credits.until).toBeUndefined();
    // The full multi-bucket balance (plan + trial grant + purchased packs).
    expect(overview.spendableCredits).toBe(2_077_000);
    expect(overview.stripeCustomerId).toBe("cus_123");
    // The page offers the subscription at Stripe only when this is defined.
    expect(overview.stripeSubscriptionId).toBe("sub_123");
  });

  it("falls back to the top-level plan when a workspace has no subscription row", async () => {
    // A Free workspace: no monthly plan bucket (Free has no recurring
    // allowance); spendable_credits carries the remaining one-time trial grant.
    mockFetch({
      plan: "free",
      status: "active",
      credits_total: 0,
      credits_used: 0,
      credits_remaining: 0,
      spendable_credits: 200_000,
      trial_credits: 200_000,
      credits_from: "2026-07-14T09:00:00Z",
      next_credits_at: "2026-08-14T09:00:00Z",
      subscription: { workspace_id: "ws-1", plan: "free", status: "active" },
    });

    const overview = await adapter().billingGetOverview("acme");

    expect(overview.subscription.plan).toBe("free");
    expect(overview.spendableCredits).toBe(200_000);
    expect(overview.trialCredits).toBe(200_000);
    expect(overview.stripeCustomerId).toBeUndefined();
    expect(overview.stripeSubscriptionId).toBeUndefined();
  });
});

describe("billingGetUsage", () => {
  it("maps usage_by_operation into the breakdown, and totals everything charged", async () => {
    mockFetch({
      usage_by_operation: {
        ai_translation: 80_000,
        ai_flow_run: 25_000,
        // An operation the breakdown has no named row for must still be counted.
        context_scan: 3_683,
      },
    });

    const usage = await adapter().billingGetUsage("acme");

    expect(usage.aiTranslation).toBe(80_000);
    expect(usage.aiFlowRuns).toBe(25_000);
    expect(usage.aiQualityCheck).toBe(0);
    expect(usage.total).toBe(108_683);
  });
});

describe("billingGetLedger", () => {
  it("reads the entries of the usage response", async () => {
    const fetchMock = mockFetch({
      entries: [
        {
          id: 7,
          amount: -1200,
          balance_after: 498_800,
          operation: "ai_translation",
          reference_id: "job-1",
          created_at: "2026-07-13T10:00:00Z",
        },
      ],
    });

    const ledger = await adapter().billingGetLedger("acme");

    // There is no /billing/ledger route — asking for one 404'd, which is why the
    // Credit Transactions table was always empty.
    expect(fetchMock.mock.calls[0][0]).toContain("/billing/usage");
    expect(ledger).toHaveLength(1);
    expect(ledger[0]).toMatchObject({
      id: "7",
      amount: -1200,
      balanceAfter: 498_800,
      operation: "ai_translation",
      referenceId: "job-1",
      createdAt: "2026-07-13T10:00:00Z",
    });
  });
});

describe("billingGetLedgerPage", () => {
  // The two breakdowns answer different questions and both reach the client.
  // Spend omits every operation that only ever adds credits, so a filter built
  // from it could not offer the purchase and grant rows the table displays.
  it("carries the spend breakdown and the window's whole operation set", async () => {
    mockFetch({
      entries: [],
      total: 0,
      limit: 50,
      offset: 0,
      usage_by_operation: { ai_translation: 600 },
      net_by_operation: { ai_translation: -600, purchase: 500_000, grant: 1_000 },
      from: "2026-08-01T00:00:00Z",
      to: "2026-08-11T00:00:00Z",
    });

    const page = await adapter().billingGetLedgerPage("acme");

    expect(page.usage_by_operation).toEqual({ ai_translation: 600 });
    expect(Object.keys(page.net_by_operation).sort()).toEqual([
      "ai_translation",
      "grant",
      "purchase",
    ]);
    expect(page.net_by_operation.ai_translation).toBe(-600);
  });

  it("degrades to empty breakdowns rather than undefined", async () => {
    mockFetch({ entries: [] });
    const page = await adapter().billingGetLedgerPage("acme");
    expect(page.usage_by_operation).toEqual({});
    expect(page.net_by_operation).toEqual({});
  });
});

describe("checkout", () => {
  it("sends a plan (never a price) and returns the URL the server named", async () => {
    const fetchMock = mockFetch({ checkout_url: "https://checkout.stripe.com/s/1" });

    const { url } = await adapter().billingCreateCheckout(
      "acme",
      "team",
      "https://ok",
      "https://no",
      true,
    );

    const [path, init] = fetchMock.mock.calls[0];
    expect(path).toContain("/billing/checkout");
    const body = JSON.parse((init as RequestInit).body as string);
    expect(body).toMatchObject({ plan: "team", start_now: true });
    expect(body.price_id).toBeUndefined();
    // The response key is checkout_url; reading `url` from it yielded undefined,
    // so the browser navigated to "undefined".
    expect(url).toBe("https://checkout.stripe.com/s/1");
  });

  it("buys a credit pack", async () => {
    const fetchMock = mockFetch({ checkout_url: "https://checkout.stripe.com/s/2" });

    const { url } = await adapter().billingBuyCredits("acme", "https://ok", "https://no", true);

    const [path, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(path).toContain("/billing/buy-credits");
    expect(JSON.parse(init.body as string)).toMatchObject({ start_now: true });
    expect(url).toBe("https://checkout.stripe.com/s/2");
  });

  it("returns the portal URL under the key the server sends", async () => {
    mockFetch({ portal_url: "https://billing.stripe.com/p/1" });

    const { url } = await adapter().billingCreatePortal("acme", "https://back");

    expect(url).toBe("https://billing.stripe.com/p/1");
  });
});

describe("the paid plan in the page", () => {
  const sent = (fetchMock: ReturnType<typeof mockFetch>) => {
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit | undefined];
    return {
      url,
      method: init?.method ?? "GET",
      body: init?.body ? (JSON.parse(init.body as string) as unknown) : undefined,
    };
  };

  it("reads the account and the invoices", async () => {
    const account = mockFetch({
      subscription: {
        plan: "team",
        status: "active",
        amount: 4900,
        currency: "usd",
        period_end: "2027-02-01T00:00:00Z",
      },
      card: { brand: "visa", last4: "4242", exp_month: 4, exp_year: 2030 },
    });
    const got = await adapter().billingGetAccount("acme");
    expect(got.subscription?.periodEnd).toBe("2027-02-01T00:00:00Z");
    expect(got.card?.expYear).toBe(2030);
    expect(sent(account).url).toBe("http://server/api/v1/acme/billing/account");

    const invoices = mockFetch({ invoices: null });
    expect(await adapter().billingGetInvoices("acme")).toEqual([]);
    expect(sent(invoices).url).toBe("http://server/api/v1/acme/billing/invoices");
  });

  it("reads the purchases, and withdraws from one", async () => {
    const request = mockFetch({
      purchases: [
        {
          id: "cs_1",
          kind: "credit_pack",
          bought_at: "2027-01-12T09:00:00Z",
          withdraw_until: "2027-01-26",
          credits: 1_000_000,
          amount: 1875,
          currency: "usd",
        },
      ],
    });
    const [purchase] = await adapter().billingGetPurchases("acme");
    expect(sent(request).url).toBe("http://server/api/v1/acme/billing/purchases");
    expect(purchase).toMatchObject({
      kind: "credit_pack",
      credits: 1_000_000,
      amount: 1875,
    });
    // The last day is the same day in every time zone.
    expect(new Date(purchase.withdrawUntil).getDate()).toBe(26);

    const withdraw = mockFetch({ status: "received" });
    expect(await adapter().billingWithdraw("acme", "cs_1")).toBe("received");
    expect(sent(withdraw)).toEqual({
      url: "http://server/api/v1/acme/billing/withdraw",
      method: "POST",
      body: { id: "cs_1" },
    });
  });

  it("reads what the first payment of a plan costs", async () => {
    const preview = mockFetch({
      plan: "team",
      at_once: true,
      starts_at: "2027-01-16T10:00:00Z",
      due_now: 0,
      vat_included: false,
      credit: 0,
      credits_now: 200_000,
      monthly_credits: 2_000_000,
      amount: 4900,
      currency: "usd",
      trial_ends_at: "2027-01-30T10:00:00Z",
    });
    expect(await adapter().billingPreviewPlan("acme", "team")).toEqual({
      plan: "team",
      atOnce: true,
      startsAt: "2027-01-16T10:00:00Z",
      dueNow: 0,
      vatIncluded: false,
      credit: 0,
      creditsNow: 200_000,
      monthlyCredits: 2_000_000,
      amount: 4900,
      currency: "usd",
      trialEndsAt: "2027-01-30T10:00:00Z",
    });
    expect(sent(preview)).toEqual({
      url: "http://server/api/v1/acme/billing/preview",
      method: "POST",
      body: { plan: "team" },
    });
  });

  it("changes the plan as the owner confirmed it", async () => {
    const change = mockFetch({ status: "confirm", client_secret: "pi_1_secret" });
    const confirmed = {
      plan: "team",
      atOnce: true,
      startsAt: "2027-01-16T10:00:00Z",
      dueNow: 5563,
      vatIncluded: true,
      credit: 562,
      creditsNow: 2_000_000,
      monthlyCredits: 2_000_000,
      amount: 4900,
      currency: "usd",
    };
    expect(await adapter().billingChangePlan("acme", confirmed, true)).toEqual({
      status: "confirm",
      clientSecret: "pi_1_secret",
    });
    expect(sent(change)).toEqual({
      url: "http://server/api/v1/acme/billing/change",
      method: "POST",
      body: { plan: "team", due_now: 5563, start_now: true },
    });
  });

  it("opens a payment form and applies it", async () => {
    const open = mockFetch({ id: "cs_1", client_secret: "cs_1_secret" });
    expect(
      await adapter().billingOpenPayment("acme", { kind: "credit_pack" }, "https://app/x", true, {
        background: "#0f1117",
        language: "en",
      }),
    ).toEqual({
      id: "cs_1",
      clientSecret: "cs_1_secret",
    });
    expect(sent(open)).toEqual({
      url: "http://server/api/v1/acme/billing/payments",
      method: "POST",
      body: {
        kind: "credit_pack",
        return_url: "https://app/x",
        start_now: true,
        look: { background: "#0f1117", language: "en" },
      },
    });

    const finish = mockFetch({ status: "done" });
    await adapter().billingFinishPayment("acme", "cs_1");
    expect(sent(finish)).toEqual({
      url: "http://server/api/v1/acme/billing/payments/finish",
      method: "POST",
      body: { id: "cs_1" },
    });
  });

  it.each([
    ["billingCancelPlan", "cancel"],
    ["billingKeepPlan", "keep"],
    ["billingPayInvoice", "pay"],
  ] as const)("%s posts to /%s", async (method, path) => {
    const request = mockFetch({ status: "done" });
    await adapter()[method]("acme");
    expect(sent(request)).toMatchObject({
      url: `http://server/api/v1/acme/billing/${path}`,
      method: "POST",
    });
  });
});
