import { describe, expect, it, vi } from "vite-plus/test";

import {
  billingAccountFromServer,
  billingInvoiceFromServer,
  createBowrainClient,
  paymentOutcomeFromServer,
  planPreviewFromServer,
} from "../src/index.ts";

// The bodies are those of the server's routes under /billing
// (bowrain/server/handlers_billing_change.go).

const preview = {
  plan: "team",
  at_once: true,
  starts_at: "2027-01-16T10:00:00Z",
  due_now: 4900,
  vat_included: false,
  credit: 0,
  credits_now: 2_000_000,
  monthly_credits: 2_000_000,
  amount: 4900,
  currency: "usd",
};

describe("the paid plan of a workspace", () => {
  it("has the price, the next payment, the card and the day it ends", () => {
    expect(
      billingAccountFromServer({
        subscription: {
          plan: "team",
          status: "active",
          amount: 4900,
          currency: "usd",
          period_end: "2027-02-01T00:00:00Z",
          next_payment: { at: "2027-02-01T00:00:00Z", amount: 6125 },
          cancel_at: null,
          open_invoice: null,
        },
        card: { brand: "visa", last4: "4242", exp_month: 4, exp_year: 2030 },
      }),
    ).toEqual({
      subscription: {
        plan: "team",
        status: "active",
        amount: 4900,
        currency: "usd",
        periodEnd: "2027-02-01T00:00:00Z",
        nextPayment: { at: "2027-02-01T00:00:00Z", amount: 6125 },
      },
      card: { brand: "visa", last4: "4242", expMonth: 4, expYear: 2030 },
    });
  });

  it("has the open invoice, and the day a cancelled plan ends", () => {
    const account = billingAccountFromServer({
      subscription: {
        plan: "team",
        status: "past_due",
        amount: 4900,
        currency: "usd",
        cancel_at: "2027-02-01T00:00:00Z",
        open_invoice: { amount: 6125, confirm: true },
      },
    });
    expect(account.subscription?.openInvoice).toEqual({ amount: 6125, confirm: true });
    expect(account.subscription?.cancelAt).toBe("2027-02-01T00:00:00Z");
    expect(account.card).toBeUndefined();
  });

  it("has a plan that starts later, and one that waits for its payment", () => {
    const sub = { plan: "team", status: "active", amount: 4900, currency: "usd" } as const;
    const scheduled = { plan: "pro", at: "2027-02-01T00:00:00Z", amount: 900, currency: "usd" };
    const planned = billingAccountFromServer({
      subscription: { ...sub, scheduled, waiting: null },
    }).subscription;
    expect(planned?.scheduled).toEqual(scheduled);
    expect(planned?.waiting).toBeUndefined();
    const waiting = billingAccountFromServer({
      subscription: {
        ...sub,
        plan: "pro",
        scheduled: null,
        waiting: { plan: "team", due: 5525, confirm: true, expires_at: "2027-01-17T00:00:00Z" },
      },
    }).subscription;
    expect(waiting?.waiting).toEqual({
      plan: "team",
      due: 5525,
      confirm: true,
      expiresAt: "2027-01-17T00:00:00Z",
    });
    expect(waiting?.scheduled).toBeUndefined();
  });

  it("is empty for a workspace that pays for nothing", () => {
    expect(billingAccountFromServer({ subscription: null, card: null })).toEqual({
      subscription: undefined,
      card: undefined,
    });
  });
});

describe("the first payment of a plan", () => {
  it("has what is due today, the price and the credits", () => {
    expect(planPreviewFromServer(preview)).toEqual({
      plan: "team",
      atOnce: true,
      startsAt: "2027-01-16T10:00:00Z",
      dueNow: 4900,
      vatIncluded: false,
      credit: 0,
      amount: 4900,
      currency: "usd",
      creditsNow: 2_000_000,
      monthlyCredits: 2_000_000,
      trialEndsAt: undefined,
    });
  });

  it("is on the day a trial ends", () => {
    expect(
      planPreviewFromServer({
        ...preview,
        due_now: 0,
        credits_now: 200_000,
        trial_ends_at: "2027-01-30T10:00:00Z",
      }),
    ).toMatchObject({ dueNow: 0, amount: 4900, trialEndsAt: "2027-01-30T10:00:00Z" });
  });

  it("gives the secret for the confirmation of the bank", () => {
    expect(paymentOutcomeFromServer({ status: "confirm", client_secret: "pi_1_secret" })).toEqual({
      status: "confirm",
      clientSecret: "pi_1_secret",
    });
  });
});

describe("an invoice", () => {
  it("has its amount, its day and its page", () => {
    expect(
      billingInvoiceFromServer({
        id: "in_1",
        number: "A-1",
        status: "paid",
        total: 2500,
        currency: "usd",
        created: 1800093600,
        hosted_url: "https://invoice.stripe.com/i/in_1",
      }),
    ).toEqual({
      id: "in_1",
      number: "A-1",
      status: "paid",
      total: 2500,
      currency: "usd",
      createdAt: "2027-01-16T10:00:00.000Z",
      pageUrl: "https://invoice.stripe.com/i/in_1",
    });
  });
});

describe("the client", () => {
  function recording(body: unknown) {
    const fetch = vi.fn<typeof globalThis.fetch>(async () =>
      body === undefined ? new Response(null, { status: 204 }) : Response.json(body),
    );
    const client = createBowrainClient({
      baseUrl: "https://bowrain.example",
      getAccessToken: () => "token",
      fetch,
    });
    const request = () => {
      const [url, init] = fetch.mock.calls[0]!;
      return {
        url: url as string,
        method: init?.method ?? "GET",
        body: init?.body ? (JSON.parse(init.body as string) as unknown) : undefined,
      };
    };
    return { client, request };
  }

  const at = (path: string) => `https://bowrain.example/api/v1/acme/billing/${path}`;

  it("reads the paid plan and the invoices", async () => {
    const account = recording({ subscription: null, card: { brand: "visa" } });
    expect(await account.client.billingAccount("acme")).toMatchObject({ card: { brand: "visa" } });
    expect(account.request()).toMatchObject({ url: at("account"), method: "GET" });

    const invoices = recording({ invoices: [] });
    expect(await invoices.client.billingInvoices("acme")).toEqual([]);
    expect(invoices.request()).toMatchObject({ url: at("invoices"), method: "GET" });
  });

  it("previews a plan", async () => {
    const { client, request } = recording(preview);
    expect(await client.previewPlan("acme", "team")).toMatchObject({ dueNow: 4900 });
    expect(request()).toEqual({ url: at("preview"), method: "POST", body: { plan: "team" } });
  });

  it("changes the plan for the amount that the owner saw", async () => {
    const { client, request } = recording({ status: "confirm", client_secret: "pi_1_secret" });
    const seen = planPreviewFromServer({ ...preview, due_now: 5525, vat_included: true });
    expect(await client.changePlan("acme", seen, true)).toEqual({
      status: "confirm",
      clientSecret: "pi_1_secret",
    });
    expect(request()).toEqual({
      url: at("change"),
      method: "POST",
      body: { plan: "team", due_now: 5525, start_now: true },
    });
  });

  it.each([
    ["cancelPlan", "cancel"],
    ["keepPlan", "keep"],
    ["payInvoice", "pay"],
  ] as const)("%s has no body", async (method, path) => {
    const { client, request } = recording({ status: "done" });
    await client[method]("acme");
    expect(request()).toMatchObject({ url: at(path), method: "POST" });
  });

  it("opens a payment form and finishes it", async () => {
    const open = recording({ id: "cs_1", client_secret: "cs_1_secret" });
    const request = { kind: "plan", plan: "team" } as const;
    expect(
      await open.client.openPayment("acme", request, "https://app.example/billing", true),
    ).toEqual({
      id: "cs_1",
      clientSecret: "cs_1_secret",
    });
    expect(open.request()).toEqual({
      url: at("payments"),
      method: "POST",
      body: { ...request, return_url: "https://app.example/billing", start_now: true },
    });

    const finish = recording({ status: "done" });
    await finish.client.finishPayment("acme", "cs_1");
    expect(finish.request()).toEqual({
      url: at("payments/finish"),
      method: "POST",
      body: { id: "cs_1" },
    });
  });
});
