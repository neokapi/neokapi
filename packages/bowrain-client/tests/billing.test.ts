import { describe, expect, it, vi } from "vite-plus/test";

import {
  billingAccountFromServer,
  billingInvoiceFromServer,
  createBowrainClient,
  paymentOutcomeFromServer,
  planChangePreviewFromServer,
  planChangeToServer,
} from "../src/index.ts";

// The bodies are those of the server's routes under /billing
// (bowrain/server/handlers_billing_change.go).

const preview = {
  plan: "team" as const,
  seats: 3,
  at_once: true,
  starts_at: "2027-01-16T10:00:00Z",
  due_now: 1984,
  credit: 0,
  amount: 6000,
  currency: "usd",
  proration_date: 1800093600,
};

describe("the paid plan of a workspace", () => {
  it("has the price, the next payment, the card and a planned change", () => {
    expect(
      billingAccountFromServer({
        subscription: {
          plan: "team",
          status: "active",
          seats: 3,
          amount: 6000,
          currency: "usd",
          period_end: "2027-02-01T00:00:00Z",
          next_payment: { at: "2027-02-01T00:00:00Z", amount: 4000 },
          cancel_at: null,
          scheduled: { plan: "team", seats: 2, amount: 4000, at: "2027-02-01T00:00:00Z" },
          waiting: null,
          open_invoice: null,
        },
        card: { brand: "visa", last4: "4242", exp_month: 4, exp_year: 2030 },
        custodians: 2,
      }),
    ).toEqual({
      subscription: {
        plan: "team",
        status: "active",
        seats: 3,
        amount: 6000,
        currency: "usd",
        periodEnd: "2027-02-01T00:00:00Z",
        nextPayment: { at: "2027-02-01T00:00:00Z", amount: 4000 },
        scheduled: { plan: "team", seats: 2, amount: 4000, at: "2027-02-01T00:00:00Z" },
      },
      card: { brand: "visa", last4: "4242", expMonth: 4, expYear: 2030 },
      custodians: 2,
    });
  });

  it("has the open invoice and a change that waits for its payment", () => {
    const account = billingAccountFromServer({
      subscription: {
        plan: "pro",
        status: "past_due",
        seats: 1,
        amount: 2500,
        currency: "usd",
        waiting: { plan: "team", seats: 2, amount: 4000, expires_at: "2027-01-17T09:00:00Z" },
        open_invoice: { amount: 2500 },
      },
    });
    expect(account.subscription?.openInvoice).toEqual({ amount: 2500 });
    expect(account.subscription?.waiting).toEqual({
      plan: "team",
      seats: 2,
      amount: 4000,
      expiresAt: "2027-01-17T09:00:00Z",
    });
    expect(account.card).toBeUndefined();
  });

  it("has the VAT of the next payment and the company on the invoices", () => {
    const got = billingAccountFromServer({
      subscription: {
        plan: "team",
        status: "active",
        seats: 3,
        amount: 6000,
        currency: "usd",
        period_end: "2027-02-01T00:00:00Z",
        next_payment: { at: "2027-02-01T00:00:00Z", amount: 7500, tax: 1500 },
      },
      billing_details: {
        name: "Fjord AS",
        address: {
          line1: "Bryggen 2",
          line2: "",
          postal_code: "5003",
          city: "Bergen",
          state: "",
          country: "NO",
        },
        tax_number: "987654321MVA",
        address_needed: false,
      },
    });
    expect(got.subscription?.nextPayment).toEqual({
      at: "2027-02-01T00:00:00Z",
      amount: 7500,
      tax: 1500,
    });
    expect(got.details).toEqual({
      name: "Fjord AS",
      address: {
        line1: "Bryggen 2",
        line2: "",
        postalCode: "5003",
        city: "Bergen",
        state: "",
        country: "NO",
      },
      taxNumber: "987654321MVA",
      addressNeeded: false,
    });
  });

  it("is empty for a workspace that pays for nothing", () => {
    expect(billingAccountFromServer({ subscription: null, card: null, custodians: 1 })).toEqual({
      subscription: undefined,
      card: undefined,
      custodians: 1,
    });
  });
});

describe("a change of the plan", () => {
  it("is confirmed with the amount and the time of its preview", () => {
    const confirmed = planChangePreviewFromServer(preview);
    expect(confirmed).toMatchObject({ atOnce: true, dueNow: 1984, amount: 6000 });
    expect(planChangeToServer(confirmed)).toEqual({
      plan: "team",
      seats: 3,
      proration_date: 1800093600,
      due_now: 1984,
    });
  });

  it("has its VAT and the credit it uses", () => {
    const tax = { known: true, due: 496, monthly: 1500 };
    expect(planChangePreviewFromServer({ ...preview, credit_used: 200, tax })).toMatchObject({
      creditUsed: 200,
      tax,
    });
    expect(planChangePreviewFromServer({ ...preview, tax: null }).tax).toBeUndefined();
  });

  it("gives the secret for the confirmation of the bank", () => {
    expect(paymentOutcomeFromServer({ status: "confirm", client_secret: "pi_1_secret" })).toEqual({
      status: "confirm",
      clientSecret: "pi_1_secret",
    });
  });
});

describe("an invoice", () => {
  it("has its amount, its day and its PDF", () => {
    expect(
      billingInvoiceFromServer({
        id: "in_1",
        number: "A-1",
        status: "paid",
        total: 2500,
        currency: "usd",
        created: 1800093600,
        invoice_pdf: "https://pay.stripe.com/invoice/in_1/pdf",
      }),
    ).toEqual({
      id: "in_1",
      number: "A-1",
      status: "paid",
      total: 2500,
      currency: "usd",
      createdAt: "2027-01-16T10:00:00.000Z",
      pdfUrl: "https://pay.stripe.com/invoice/in_1/pdf",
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
    const account = recording({ subscription: null, card: null, custodians: 0 });
    expect(await account.client.billingAccount("acme")).toMatchObject({ custodians: 0 });
    expect(account.request()).toMatchObject({ url: at("account"), method: "GET" });

    const invoices = recording({ invoices: [] });
    expect(await invoices.client.billingInvoices("acme")).toEqual([]);
    expect(invoices.request()).toMatchObject({ url: at("invoices"), method: "GET" });
  });

  it("saves the company on the invoices", async () => {
    const save = recording(undefined);
    await save.client.saveBillingDetails("acme", {
      name: "Fjord AS",
      address: {
        line1: "Bryggen 2",
        line2: "",
        postalCode: "5003",
        city: "Bergen",
        state: "",
        country: "NO",
      },
      taxNumber: "987654321MVA",
    });
    expect(save.request()).toEqual({
      url: at("details"),
      method: "PUT",
      body: {
        name: "Fjord AS",
        address: {
          line1: "Bryggen 2",
          line2: "",
          postal_code: "5003",
          city: "Bergen",
          state: "",
          country: "NO",
        },
        tax_number: "987654321MVA",
      },
    });
  });

  it("previews a change and makes it", async () => {
    const first = recording(preview);
    const got = await first.client.previewPlanChange("acme", { plan: "team", seats: 3 });
    expect(first.request()).toEqual({
      url: at("preview"),
      method: "POST",
      body: { plan: "team", seats: 3 },
    });

    const second = recording({ status: "done" });
    expect(await second.client.changePlan("acme", got)).toMatchObject({ status: "done" });
    expect(second.request()).toEqual({
      url: at("change"),
      method: "POST",
      body: planChangeToServer(got),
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
    const request = { kind: "plan", plan: "team", seats: 2 } as const;
    expect(await open.client.openPayment("acme", request, "https://app.example/billing")).toEqual({
      id: "cs_1",
      clientSecret: "cs_1_secret",
    });
    expect(open.request()).toEqual({
      url: at("payments"),
      method: "POST",
      body: { ...request, return_url: "https://app.example/billing" },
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
