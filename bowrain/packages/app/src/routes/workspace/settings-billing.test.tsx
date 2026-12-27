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
    resetsAt: "2027-02-01T00:00:00Z",
  },
  spendableCredits: 0,
  stripeCustomerId: "cus_1",
  stripeSubscriptionId: bought ? "sub_1" : undefined,
});

const plansOf = (more: object = {}, purchasable = true) => ({
  plans: ["pro", "team"].map((id) => ({
    id,
    name: id === "pro" ? "Pro" : "Team",
    monthly_credits: 1,
    max_markets: 1,
    max_brands: 1,
    max_custodians: id === "team" ? 5 : 1,
    per_seat: id === "team",
    current: false,
    purchasable,
    price: { amount: id === "pro" ? 2500 : 2000, currency: "usd" },
  })),
  credit_pack: { credits: 200_000, purchasable },
  ...more,
});

const paid = (plan: "pro" | "team", seats: number, more: Partial<PaidSubscription> = {}) => ({
  plan,
  status: "active" as const,
  seats,
  amount: plan === "pro" ? 2500 : 2000 * seats,
  currency: "usd",
  ...more,
});

const accountOf = (subscription?: PaidSubscription): BillingAccount => ({
  subscription,
  custodians: 1,
});

/** The Billing page with an API that has only `answers`. */
function openPage(answers: Answers, platform: PlatformAdapter = webPlatform()) {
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

/** The billing page of a workspace on `plan`, with `seats` bought through Stripe or given. */
function open(plan: "pro" | "team", seats: number, bought: boolean) {
  return openPage({
    billingGetOverview: async () => overviewOf(plan, seats, bought),
    billingGetPlans: async () => plansOf({}, false),
    billingGetAccount: async () => accountOf(bought ? paid(plan, seats) : undefined),
    billingGetInvoices: async () => [],
  });
}

describe("the seats on the billing page", () => {
  it.each([
    [1, "1 of 1 taken"],
    [3, "1 of 3 taken"],
  ])("shows the %i paid on Team", async (seats, text) => {
    open("team", seats, true);
    expect(await screen.findByText(text)).toBeTruthy();
  });

  it.each([
    ["Team that was given", "team", false],
    ["a plan with one price", "pro", true],
  ] as const)("shows no number on %s", async (_, plan, bought) => {
    open(plan, 1, bought);
    await screen.findByText("Your plan");
    if (bought) await screen.findByText("$25 a month");
    expect(screen.queryByText(/custodian seat|taken/i)).toBeNull();
  });

  // A payment that was started and left stores the customer in Stripe.
  it.each([
    ["with a subscription", true],
    ["with a customer only", false],
  ])("shows the subscription at Stripe %s: %s", async (_, bought) => {
    open("pro", 1, bought);
    await screen.findByText("Your plan");
    expect(screen.queryByRole("button", { name: "Manage at Stripe" }) !== null).toBe(bought);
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
      accountOf(paid("team", 1, { waiting })),
      accountOf(paid("team", 1, { waiting })),
      accountOf(paid("team", 2)),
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
    expect(await screen.findByText("1 of 2 taken")).toBeTruthy();
    expect(screen.getByText("The payment is complete")).toBeTruthy();
    expect(calls.filter((c) => c === "billingFinishPayment")).toHaveLength(1);
  });

  it("removes the payment from the address", async () => {
    search = { payment: "cs_1", plan: "pro" };
    openPage({});
    await waitFor(() => expect(navigate).toHaveBeenCalledOnce());
    const [{ search: next, replace }] = navigate.mock.calls[0];
    expect(replace).toBe(true);
    expect(next({ plan: "pro", payment: "cs_1" })).toEqual({ plan: "pro", payment: undefined });
  });

  it("uses the pages of Stripe on a server without the key of the form", async () => {
    const user = userEvent.setup();
    const buy = vi.fn(async () => {
      throw new Error("Stripe is not available");
    });
    openPage({
      billingGetOverview: async () => overviewOf("free", 1, false),
      billingGetPlans: async () => plansOf(),
      billingGetAccount: async () => accountOf(),
      billingGetInvoices: async () => [],
      billingBuyCredits: buy,
    });
    await user.click(await screen.findByRole("button", { name: "Buy credits" }));
    expect(buy).toHaveBeenCalledWith(
      "acme",
      `${window.location.origin}/acme/settings/billing?credits=purchased`,
      `${window.location.origin}/acme/settings/billing`,
    );
    expect(await screen.findByRole("alert")).toBeTruthy();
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
  });

  it("the desktop app opens the page of the server in the browser", async () => {
    const user = userEvent.setup();
    const openExternal = vi.fn();
    openPage(
      {
        billingGetOverview: async () => overviewOf("pro", 1, true),
        billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
        billingGetAccount: async () => accountOf(paid("pro", 1)),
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
      billingGetOverview: async () => overviewOf("pro", 1, true),
      billingGetPlans: async () => plansOf({ publishable_key: "pk_test_1" }),
      billingGetInvoices: async () => [],
    });
    expect((await screen.findByRole("alert")).textContent).toContain(
      "The payment details could not be read",
    );
    expect(screen.getByText("Your plan")).toBeTruthy();
  });
});
