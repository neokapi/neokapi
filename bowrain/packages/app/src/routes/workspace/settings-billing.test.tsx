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

const overviewOf = (plan: string, bought: boolean) => ({
  subscription: { plan, status: "active" },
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
      id: "pro",
      name: "Pro",
      monthly_credits: 1,
      max_members: 1,
      max_markets: 1,
      max_brands: 1,
      current: false,
      purchasable,
      price: { amount: 900, currency: "usd" },
    },
    {
      id: "team",
      name: "Team",
      monthly_credits: 1,
      max_members: -1,
      max_markets: 1,
      max_brands: 1,
      current: false,
      purchasable,
      price: { amount: 4900, currency: "usd" },
    },
  ],
  credit_pack: { credits: 1_000_000, purchasable },
  ...more,
});

const paid = (more: Partial<PaidSubscription> = {}): PaidSubscription => ({
  plan: "team",
  status: "active",
  amount: 4900,
  currency: "usd",
  ...more,
});

const accountOf = (subscription?: PaidSubscription): BillingAccount => ({ subscription });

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

/** The billing page of a workspace on Team, which was bought through Stripe or given. */
function open(bought: boolean) {
  return openPage({
    billingGetOverview: async () => overviewOf("team", bought),
    billingGetPlans: async () => plansOf({}, false),
    billingGetAccount: async () => accountOf(bought ? paid() : undefined),
    billingGetInvoices: async () => [],
  });
}

describe("the plan on the billing page", () => {
  it("has the price for the whole workspace", async () => {
    open(true);
    expect(await screen.findByText("$49 a month plus VAT")).toBeTruthy();
    expect(screen.getByText("Everyone included")).toBeTruthy();
  });

  it("has no price on Team that was given", async () => {
    open(false);
    await screen.findByText("Your plan");
    expect(screen.queryByText("Price")).toBeNull();
  });

  // A payment that was started and left stores the customer in Stripe.
  it.each([
    ["with a subscription", true],
    ["with a customer only", false],
  ])("shows the subscription at Stripe %s: %s", async (_, bought) => {
    open(bought);
    await screen.findByText("Your plan");
    expect(screen.queryByRole("button", { name: "Manage at Stripe" }) !== null).toBe(bought);
  });
});

describe("the usage on the billing page", () => {
  const withLedger = (net: Record<string, number>) =>
    openPage({
      billingGetOverview: async () => overviewOf("team", true),
      billingGetPlans: async () => plansOf(),
      billingGetAccount: async () => accountOf(paid()),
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
  it("waits for the payment when Stripe reports the payment after a few seconds", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    search = { payment: "cs_1" };
    const open = accountOf(paid({ openInvoice: { amount: 6125 } }));
    const accounts = [open, open, accountOf(paid())];
    const calls = openPage({
      billingGetOverview: async () => overviewOf("team", true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetInvoices: async () => [],
      billingGetAccount: async () => (accounts.length > 1 ? accounts.shift() : accounts[0]),
      billingFinishPayment: async () => ({ status: "processing" }),
    });
    await vi.waitFor(() => expect(calls).toContain("billingFinishPayment"));
    await vi.advanceTimersByTimeAsync(5000);
    expect(await screen.findByText("Your purchase is complete")).toBeTruthy();
    expect(screen.queryByTestId("payment-failed")).toBeNull();
    expect(calls.filter((c) => c === "billingFinishPayment")).toHaveLength(1);
  });

  it("removes the payment from the address", async () => {
    search = { payment: "cs_1", project: "p1" };
    openPage({});
    await waitFor(() => expect(navigate).toHaveBeenCalledOnce());
    const [{ search: next, replace }] = navigate.mock.calls[0];
    expect(replace).toBe(true);
    expect(next({ project: "p1", payment: "cs_1" })).toEqual({ project: "p1", payment: undefined });
  });

  it("uses the pages of Stripe on a server without the key of the form", async () => {
    const user = userEvent.setup();
    const buy = vi.fn(async () => {
      throw new Error("Stripe is not available");
    });
    openPage({
      billingGetOverview: async () => overviewOf("team", false),
      billingGetPlans: async () => plansOf(),
      billingGetAccount: async () => accountOf(),
      billingGetInvoices: async () => [],
      billingBuyCredits: buy,
    });
    await user.click(await screen.findByRole("button", { name: "Buy credits" }));
    // The first checkbox is that of the plans.
    await user.click(screen.getAllByRole("checkbox")[1]);
    await user.click(screen.getByRole("button", { name: "Pay at Stripe" }));
    expect(buy).toHaveBeenCalledWith(
      "acme",
      `${window.location.origin}/acme/settings/billing?credits=purchased`,
      `${window.location.origin}/acme/settings/billing`,
      true,
    );
    expect(await screen.findByRole("alert")).toBeTruthy();
  });
});

describe("another plan", () => {
  const overview = async () => overviewOf("pro", true);
  const onPro = (more: Partial<PaidSubscription> = {}) =>
    accountOf(paid({ plan: "pro", amount: 900, ...more }));

  it("is bought from its card, and the plan of the trial is the suggested one", async () => {
    const user = userEvent.setup();
    openPage({
      billingGetOverview: async () => overviewOf("free", false),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetAccount: async () => accountOf(),
      billingGetInvoices: async () => [],
    });
    await user.click(await screen.findByRole("button", { name: "Choose Pro" }));
    expect(navigate).toHaveBeenCalledWith({
      to: "/$workspace/settings/billing/pay",
      params: { workspace: "acme" },
      search: { plan: "pro" },
    });
    expect(screen.getByText("Recommended").closest("[data-testid=plan-card]")).toHaveTextContent(
      "Team",
    );
  });

  it("is sold on the page of Stripe by a server without the key of the form", async () => {
    const user = userEvent.setup();
    const checkout = vi.fn(async () => {
      throw new Error("Stripe is not available");
    });
    openPage({
      billingGetOverview: async () => overviewOf("free", false),
      billingGetPlans: async () => plansOf(),
      billingGetAccount: async () => accountOf(),
      billingGetInvoices: async () => [],
      billingCreateCheckout: checkout,
    });
    await user.click(await screen.findByRole("checkbox"));
    await user.click(screen.getByRole("button", { name: "Choose Pro" }));
    expect(checkout).toHaveBeenCalledWith(
      "acme",
      "pro",
      `${window.location.origin}/acme/settings/billing?success=true`,
      `${window.location.origin}/acme/settings/billing`,
      true,
    );
    expect(await screen.findByRole("alert")).toBeTruthy();
  });

  it("is changed to as the owner confirmed it, and the page waits for the payment", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const preview = {
      plan: "team",
      atOnce: true,
      startsAt: "2027-01-28T09:00:00Z",
      dueNow: 5563,
      vatIncluded: true,
      credit: 562,
      amount: 4900,
      currency: "usd",
      creditsNow: 2_000_000,
      monthlyCredits: 2_000_000,
    };
    const change = vi.fn(async () => ({ status: "processing" as const }));
    const waiting = onPro({
      waiting: { plan: "team", due: 5563, confirm: false, expiresAt: "2027-01-29T08:00:00Z" },
    });
    // The page reads the account, and then after the change until nothing waits.
    const accounts = [onPro(), waiting, waiting, accountOf(paid())];
    let plan = "pro";
    openPage({
      billingGetOverview: async () => overviewOf(plan, true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetInvoices: async () => [],
      billingGetAccount: async () => {
        const got = accounts.length > 1 ? accounts.shift()! : accounts[0];
        plan = got.subscription!.plan;
        return got;
      },
      billingPreviewPlan: async () => preview,
      billingChangePlan: change,
    });
    await user.click(await screen.findByRole("button", { name: "Change plan" }));
    await user.click(await screen.findByRole("radio", { name: "Team" }));
    await user.click(await screen.findByRole("checkbox", { name: /^Start right away/ }));
    await user.click(screen.getByRole("button", { name: "Change and pay $55.63" }));
    expect(change).toHaveBeenCalledExactlyOnceWith("acme", preview, true);
    await vi.advanceTimersByTimeAsync(5000);
    expect(await screen.findByText("Paid. You are on Team")).toBeTruthy();
    expect(screen.getByTestId("plan-summary")).toHaveTextContent("Team");
    expect(screen.queryByText("Change to Team")).toBeNull();
  });

  it("is read again when the workspace's own record has the one before", async () => {
    const calls = openPage({
      billingGetOverview: overview,
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetAccount: async () => accountOf(paid()),
      billingGetInvoices: async () => [],
    });
    await screen.findByText("$49 a month plus VAT");
    await waitFor(() => expect(calls.filter((c) => c === "billingGetOverview")).toHaveLength(2));
  });
});

describe("the card", () => {
  it("is entered in the page, and a bank leads back to that form", async () => {
    const user = userEvent.setup();
    const openForm = vi.fn(async () => {
      throw new Error("Stripe is not available");
    });
    openPage({
      billingGetOverview: async () => overviewOf("team", true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetAccount: async () => accountOf(paid()),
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
      billingGetOverview: async () => overviewOf("team", true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetAccount: async () => accountOf(paid()),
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
      billingGetOverview: async () => overviewOf(bought ? "team" : "free", bought),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetAccount: async () => accountOf(bought ? paid() : undefined),
      billingGetInvoices: async () => [],
      billingGetPurchases: async () =>
        bought
          ? [
              {
                id: "in_1",
                kind: "plan",
                boughtAt: "2027-01-28T09:00:00Z",
                withdrawUntil: "2027-02-11T00:00:00",
                credits: 0,
                amount: 6125,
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
    expect(screen.getByRole("region", { name: "Subscribe" })).toBeTruthy();
  });
});

describe("who changes the plan", () => {
  it("a member who is not the owner reads no payment details", async () => {
    role = "member";
    const calls = openPage({
      billingGetOverview: async () => overviewOf("team", true),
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
        billingGetOverview: async () => overviewOf("team", true),
        billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
        billingGetAccount: async () => accountOf(paid()),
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
      billingGetOverview: async () => overviewOf("team", true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetInvoices: async () => [],
    });
    expect((await screen.findByRole("alert")).textContent).toContain(
      "The payment details could not be read",
    );
    expect(screen.getByText("Your plan")).toBeTruthy();
  });
});
