// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiProvider,
  AuthProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type Workspace,
} from "@neokapi/ui";
import type { BillingAccount, PaidSubscription } from "@neokapi/bowrain-client";
import { PlatformProvider, webPlatform, type PlatformAdapter } from "../../platform";
import { SettingsBillingRoute } from "./settings-billing";

let role = "owner";
let search: Record<string, unknown> = {};
const navigate = vi.fn();
const workspace = () => ({ id: "w1", slug: "acme", name: "Acme", role }) as Workspace;

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => navigate,
  useParams: () => ({ workspace: "acme" }),
  useSearch: () => search,
  useRouteContext: () => ({ activeWorkspace: workspace() }),
}));

beforeEach(() => {
  role = "owner";
  search = {};
  navigate.mockClear();
});

afterEach(() => {
  vi.useRealTimers();
});

type Answers = Record<string, (...args: unknown[]) => Promise<unknown>>;

const overviewOf = (plan: string, seats: number, bought: boolean) => ({
  subscription: { plan, status: "active", seatCount: seats },
  credits: {
    creditsTotal: 0,
    creditsUsed: 0,
    creditsRemaining: 0,
    from: "2027-01-28T09:00:00Z",
    nextAt: "2027-02-28T09:00:00Z",
  },
  spendableCredits: 0,
  stripeCustomerId: "cus_1",
  stripeSubscriptionId: bought ? "sub_1" : undefined,
});

const plansOf = (more: object = {}, purchasable = true) => ({
  plans: [
    {
      id: "team",
      name: "Team",
      monthly_credits: 1,
      max_markets: 1,
      max_brands: 1,
      per_seat: true,
      current: false,
      purchasable,
      price: { amount: 2000, currency: "usd" },
    },
  ],
  credit_pack: { credits: 500_000, purchasable },
  ...more,
});

const paid = (seats: number, more: Partial<PaidSubscription> = {}) => ({
  plan: "team" as const,
  status: "active" as const,
  seats,
  amount: 2000 * seats,
  currency: "usd",
  ...more,
});

const accountOf = (subscription?: PaidSubscription): BillingAccount => ({
  subscription,
  editors: 1,
});

/** The Billing page with an API that has only the answers in `more`, and no purchases. */
function openPage(more: Answers, platform: PlatformAdapter = webPlatform()) {
  const answers: Answers = { billingGetPurchases: async () => [], ...more };
  const calls: string[] = [];
  const api = new Proxy({} as ApiAdapter, {
    get:
      (_, name: string) =>
      (...args: unknown[]) => {
        calls.push(name);
        return name in answers
          ? answers[name](...args)
          : Promise.reject(new Error("not in this test"));
      },
  });
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PlatformProvider platform={platform}>
        <ApiProvider adapter={api}>
          <AuthProvider>
            <WorkspaceProvider initialWorkspace={workspace()}>
              <SettingsBillingRoute />
            </WorkspaceProvider>
          </AuthProvider>
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
  return calls;
}

/** The billing page of a workspace on Team, with `seats` bought through Stripe or given. */
function open(seats: number, bought: boolean) {
  return openPage({
    billingGetOverview: async () => overviewOf("team", seats, bought),
    billingGetPlans: async () => plansOf({}, false),
    billingGetAccount: async () => accountOf(bought ? paid(seats) : undefined),
    billingGetInvoices: async () => [],
  });
}

describe("the seats on the billing page", () => {
  it.each([
    [1, "1 of 1 taken"],
    [3, "1 of 3 taken"],
  ])("shows the %i paid on Team", async (seats, text) => {
    open(seats, true);
    expect(await screen.findByText(text)).toBeTruthy();
  });

  it("shows no number on Team that was given", async () => {
    open(1, false);
    await screen.findByText("Your plan");
    expect(screen.queryByText(/editor seat|taken/i)).toBeNull();
  });

  // A payment that was started and left stores the customer in Stripe.
  it.each([
    ["with a subscription", true],
    ["with a customer only", false],
  ])("shows the subscription at Stripe %s: %s", async (_, bought) => {
    open(1, bought);
    await screen.findByText("Your plan");
    expect(screen.queryByRole("button", { name: "Manage at Stripe" }) !== null).toBe(bought);
  });
});

describe("the usage on the billing page", () => {
  const withLedger = (net: Record<string, number>) =>
    openPage({
      billingGetOverview: async () => overviewOf("team", 1, true),
      billingGetPlans: async () => plansOf(),
      billingGetAccount: async () => accountOf(paid(1)),
      billingGetInvoices: async () => [],
      billingGetLedgerPage: async () => ({
        entries: [],
        total: 0,
        limit: 25,
        offset: 0,
        net_by_operation: net,
        usage_by_operation: Object.fromEntries(
          Object.entries(net).filter(([, value]) => value > 0),
        ),
      }),
    });

  it("opens below the credits", async () => {
    const user = userEvent.setup();
    withLedger({ translate: 1_100_000 });
    await user.click(await screen.findByRole("button", { name: "Show usage" }));
    expect(screen.getByText("Total").parentElement?.textContent).toContain("1.1M");
  });

  it("is not there before the first transaction", async () => {
    const calls = withLedger({});
    await screen.findByText("Your plan");
    await waitFor(() => expect(calls).toContain("billingGetLedgerPage"));
    expect(screen.queryByRole("button", { name: "Show usage" })).toBeNull();
  });
});

describe("a payment on the billing page", () => {
  it("shows the new plan when Stripe reports the payment after a few seconds", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    search = { payment: "cs_1" };
    const waiting = {
      plan: "team" as const,
      seats: 2,
      amount: 4000,
      expiresAt: "2027-01-17T00:00:00Z",
    };
    const accounts = [
      accountOf(paid(1, { waiting })),
      accountOf(paid(1, { waiting })),
      accountOf(paid(2)),
    ];
    let seats = 1;
    const calls = openPage({
      billingGetOverview: async () => overviewOf("team", seats, true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetInvoices: async () => [],
      billingGetAccount: async () => {
        const next = accounts.length > 1 ? accounts.shift() : accounts[0];
        seats = next?.subscription?.seats ?? seats;
        return next;
      },
      billingFinishPayment: async () => ({ status: "processing" }),
    });
    await vi.waitFor(() => expect(calls).toContain("billingFinishPayment"));
    await vi.advanceTimersByTimeAsync(5000);
    await waitFor(() =>
      expect(screen.getByRole("spinbutton", { name: "Editor seats" })).toHaveProperty("value", "2"),
    );
    expect(screen.getByText("Your purchase is complete")).toBeTruthy();
    expect(calls.filter((c) => c === "billingFinishPayment")).toHaveLength(1);
  });

  it("removes the payment from the address", async () => {
    search = { payment: "cs_1", plan: "team" };
    openPage({});
    await waitFor(() => expect(navigate).toHaveBeenCalledOnce());
    const [{ search: next, replace }] = navigate.mock.calls[0];
    expect(replace).toBe(true);
    expect(next({ plan: "team", payment: "cs_1" })).toEqual({ plan: "team", payment: undefined });
  });

  it("uses the pages of Stripe on a server without the key of the form", async () => {
    const user = userEvent.setup();
    const buy = vi.fn(async () => {
      throw new Error("Stripe is not available");
    });
    openPage({
      billingGetOverview: async () => overviewOf("team", 1, false),
      billingGetPlans: async () => plansOf(),
      billingGetAccount: async () => accountOf(),
      billingGetInvoices: async () => [],
      billingBuyCredits: buy,
    });
    await user.click(await screen.findByRole("button", { name: "Buy credits" }));
    // The first checkbox is that of the plan.
    await user.click(screen.getAllByRole("checkbox")[1]);
    await user.click(screen.getAllByRole("button", { name: "Pay at Stripe" })[1]);
    expect(buy).toHaveBeenCalledWith(
      "acme",
      `${window.location.origin}/acme/settings/billing?credits=purchased`,
      `${window.location.origin}/acme/settings/billing`,
      true,
    );
    expect(await screen.findByRole("alert")).toBeTruthy();
  });
});

describe("the editors on the billing page", () => {
  const seats = {
    editors: [{ userId: "u1", name: "Ada", role: "owner", projects: [] }],
    trial: false,
    roles: ["owner", "admin"],
  };

  it("are listed for every member", async () => {
    role = "member";
    openPage({
      billingGetOverview: async () => overviewOf("team", 3, true),
      billingGetPlans: async () => plansOf(),
      billingGetEditors: async () => seats,
    });
    expect((await screen.findByTestId("editor-list")).textContent).toContain("Ada");
  });

  it("lead to the members, where the owner changes a role", async () => {
    openPage({
      billingGetOverview: async () => overviewOf("team", 3, true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetAccount: async () => ({ ...accountOf(paid(3)), editors: 3 }),
      billingGetInvoices: async () => [],
      billingGetEditors: async () => seats,
    });
    await userEvent.click(await screen.findByRole("button", { name: "Open People" }));
    expect(navigate).toHaveBeenCalledWith({
      to: "/$workspace/settings/people",
      params: { workspace: "acme" },
    });
  });

  it("are read again after a change of the plan", async () => {
    search = { payment: "cs_1" };
    const calls = openPage({
      billingGetOverview: async () => overviewOf("team", 2, true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetAccount: async () => accountOf(paid(2)),
      billingGetInvoices: async () => [],
      billingGetEditors: async () => seats,
      billingFinishPayment: async () => ({ status: "done" }),
    });
    await screen.findByText("Your purchase is complete");
    expect(calls.filter((c) => c === "billingGetEditors")).toHaveLength(2);
  });
});

describe("the card", () => {
  it("is entered in the page, and a bank leads back to that form", async () => {
    const user = userEvent.setup();
    const openForm = vi.fn(async () => {
      throw new Error("Stripe is not available");
    });
    openPage({
      billingGetOverview: async () => overviewOf("team", 1, true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetAccount: async () => accountOf(paid(1)),
      billingGetInvoices: async () => [],
      billingOpenPayment: openForm,
    });
    await user.click(await screen.findByRole("button", { name: "Change card" }));
    expect(openForm).toHaveBeenCalledWith(
      "acme",
      { kind: "card" },
      `${window.location.origin}/acme/settings/billing?card={CHECKOUT_SESSION_ID}`,
      false,
      expect.objectContaining({ language: "en" }),
    );
    expect((await screen.findByRole("alert")).textContent).toContain("Stripe is not available");
  });

  it("is stored after the page of a bank", async () => {
    search = { card: "cs_2" };
    const finish = vi.fn(async () => ({ status: "done" as const }));
    openPage({
      billingGetOverview: async () => overviewOf("team", 1, true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetAccount: async () => accountOf(paid(1)),
      billingGetInvoices: async () => [],
      billingFinishPayment: finish,
    });
    await screen.findByText("Your new card is saved");
    expect(finish).toHaveBeenCalledWith("acme", "cs_2");
  });
});

describe("a withdrawal", () => {
  it("is sent for the purchase, and the page is read again", async () => {
    const user = userEvent.setup();
    let bought = true;
    const withdraw = vi.fn(async () => {
      bought = false;
      return "done" as const;
    });
    openPage({
      billingGetOverview: async () => overviewOf(bought ? "team" : "free", 1, bought),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetAccount: async () => accountOf(bought ? paid(1) : undefined),
      billingGetInvoices: async () => [],
      billingGetPurchases: async () =>
        bought
          ? [
              {
                id: "in_1",
                kind: "plan",
                boughtAt: "2027-01-28T09:00:00Z",
                withdrawUntil: "2027-02-11T00:00:00",
                seats: 1,
                credits: 0,
                amount: 2500,
                currency: "usd",
              },
            ]
          : [],
      billingWithdraw: withdraw,
    });
    await user.click(await screen.findByRole("button", { name: /Withdraw from contract/ }));
    await user.click(await screen.findByRole("button", { name: "Confirm withdrawal" }));
    await screen.findByText(/You have withdrawn\. You get an email/);
    expect(withdraw).toHaveBeenCalledWith("acme", "in_1");
    expect(screen.queryByText("Withdraw from a purchase")).toBeNull();
    expect(screen.getByText("Subscribe to Team")).toBeTruthy();
  });
});

describe("who changes the plan", () => {
  it("a member who is not the owner reads no payment details", async () => {
    role = "member";
    const calls = openPage({
      billingGetOverview: async () => overviewOf("team", 3, true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
    });
    expect(await screen.findByText("The workspace owner manages the plan")).toBeTruthy();
    expect(calls).not.toContain("billingGetAccount");
    expect(calls).not.toContain("billingGetInvoices");
    expect(calls).not.toContain("billingGetPurchases");
  });

  it("the desktop app opens the page of the server in the browser", async () => {
    const user = userEvent.setup();
    const openExternal = vi.fn();
    openPage(
      {
        billingGetOverview: async () => overviewOf("team", 1, true),
        billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
        billingGetAccount: async () => accountOf(paid(1)),
        billingGetInvoices: async () => [],
      },
      {
        kind: "desktop",
        openExternal,
        webBaseUrl: async () => "https://bowrain.example/",
      },
    );
    await user.click(await screen.findByRole("button", { name: "Change in the browser" }));
    await waitFor(() =>
      expect(openExternal).toHaveBeenCalledWith("https://bowrain.example/acme/settings/billing"),
    );
  });

  it("the owner keeps the page when the payment details cannot be read", async () => {
    openPage({
      billingGetOverview: async () => overviewOf("team", 1, true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetInvoices: async () => [],
    });
    expect((await screen.findByRole("alert")).textContent).toContain(
      "The payment details could not be read",
    );
    expect(screen.getByText("Your plan")).toBeTruthy();
  });
});
