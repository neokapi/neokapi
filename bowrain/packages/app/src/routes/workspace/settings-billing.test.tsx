// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiProvider,
  AuthProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type Workspace,
} from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../../platform";
import { SettingsBillingRoute } from "./settings-billing";

const activeWorkspace = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => vi.fn(),
  useParams: () => ({ workspace: "acme" }),
  useSearch: () => ({}),
  useRouteContext: () => ({ activeWorkspace }),
}));

/** The billing page of a workspace on `plan`, with `seats` bought through Stripe or given. */
function open(plan: "pro" | "team", seats: number, bought: boolean) {
  const answers: Record<string, unknown> = {
    billingGetOverview: {
      subscription: { plan, status: "active", seatCount: seats },
      spendableCredits: 0,
      stripeCustomerId: "cus_1",
      stripeSubscriptionId: bought ? "sub_1" : undefined,
    },
    billingGetPlans: {
      plans: ["pro", "team"].map((id) => ({
        id,
        name: id,
        per_seat: id === "team",
        current: id === plan,
        purchasable: false,
      })),
    },
  };
  const api = new Proxy({} as ApiAdapter, {
    get: (_, name: string) => () =>
      name in answers
        ? Promise.resolve(answers[name])
        : Promise.reject(new Error("not in this test")),
  });
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PlatformProvider platform={webPlatform()}>
        <ApiProvider adapter={api}>
          <AuthProvider>
            <WorkspaceProvider initialWorkspace={activeWorkspace}>
              <SettingsBillingRoute />
            </WorkspaceProvider>
          </AuthProvider>
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
}

describe("the seats on the billing page", () => {
  it.each([
    [1, "1 custodian seat"],
    [3, "3 custodian seats"],
  ])("shows the %i paid on Team", async (seats, text) => {
    open("team", seats, true);
    expect(await screen.findByText(text)).toBeTruthy();
  });

  it.each([
    ["Team that was given", "team", false],
    ["a plan with one price", "pro", true],
  ] as const)("shows no number on %s", async (_, plan, bought) => {
    open(plan, 1, bought);
    await screen.findByText("Your current plan and subscription status");
    expect(screen.queryByText(/custodian seat/)).toBeNull();
  });

  // A payment that was started and left stores the customer in Stripe.
  it.each([
    ["with a subscription", true],
    ["with a customer only", false],
  ])("shows Manage Subscription %s: %s", async (_, bought) => {
    open("pro", 1, bought);
    await screen.findByText("Your current plan and subscription status");
    expect(screen.queryByRole("button", { name: "Manage Subscription" }) !== null).toBe(bought);
  });
});
