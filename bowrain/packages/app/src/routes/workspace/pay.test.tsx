// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider, WorkspaceProvider, type ApiAdapter, type Workspace } from "@neokapi/ui";
import { PlatformProvider, webPlatform, type PlatformAdapter } from "../../platform";
import { paySearch, searchBought } from "../pay-search";
import { PayRoute } from "./pay";

let role = "owner";
let search: Record<string, unknown> = {};
const navigate = vi.fn();

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => navigate,
  useSearch: () => search,
}));

beforeEach(() => {
  role = "owner";
  search = { seats: 2 };
  navigate.mockClear();
});

const plans = {
  plans: [
    { id: "team", name: "Team", per_seat: true, purchasable: true, min_seats: 1, features: [] },
  ],
  credit_pack: { credits: 500_000, purchasable: true, price: { amount: 500, currency: "usd" } },
  publishable_key: "pk_test_1",
};

const overview = {
  subscription: { plan: "team", status: "trial_offered", seatCount: 1 },
  spendableCredits: 0,
  readOnly: false,
};

const preview = {
  plan: "team",
  seats: 2,
  currency: "usd",
  amount: 4000,
  dueNow: 0,
  creditsNow: 200_000,
  monthlyCredits: 6_000_000,
  trialEndsAt: "2027-01-24T09:00:00Z",
};

type Answers = Record<string, unknown>;

function show(answers: Answers = {}, platform: PlatformAdapter = webPlatform()) {
  const calls = {
    billingGetPlans: vi.fn(async () => plans),
    billingGetOverview: vi.fn(async () => overview),
    billingPreviewChange: vi.fn(async () => preview),
    billingOpenPayment: vi.fn(() => new Promise(() => {})),
    ...answers,
  };
  const workspace = { id: "w1", slug: "acme", name: "Acme", role } as Workspace;
  render(
    <QueryClientProvider client={new QueryClient()}>
      <PlatformProvider platform={platform}>
        <ApiProvider adapter={calls as unknown as ApiAdapter}>
          <WorkspaceProvider initialWorkspace={workspace}>
            <PayRoute />
          </WorkspaceProvider>
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
  return { user: userEvent.setup(), ...calls };
}

/** The page leads to Billing, once, and leaves no way back to itself. */
async function ledToBilling() {
  await waitFor(() =>
    expect(navigate).toHaveBeenCalledExactlyOnceWith({
      to: "/$workspace/settings/billing",
      params: { workspace: "acme" },
      replace: true,
    }),
  );
  expect(screen.queryByTestId("payment-page")).toBeNull();
}

describe("the route of the payment page", () => {
  it("shows the price of the seats in the address and opens the form for them", async () => {
    const { user, billingPreviewChange, billingOpenPayment } = show();
    expect(await screen.findByRole("heading", { name: "Start your trial" })).toBeVisible();
    expect(document.title).toBe("Start your trial · Bowrain");
    expect(billingPreviewChange).toHaveBeenCalledWith("acme", { plan: "team", seats: 2 });
    await user.click(screen.getByRole("checkbox", { name: /^Start right away/ }));
    await waitFor(() =>
      expect(billingOpenPayment).toHaveBeenCalledExactlyOnceWith(
        "acme",
        { kind: "plan", plan: "team", seats: 2 },
        `${window.location.origin}/acme/settings/billing?payment={CHECKOUT_SESSION_ID}`,
        true,
        expect.objectContaining({ language: "en" }),
      ),
    );
  });

  it("sells a credit pack without a preview", async () => {
    search = {};
    const { billingPreviewChange } = show();
    expect(await screen.findByRole("heading", { name: "Buy credits" })).toBeVisible();
    expect(billingPreviewChange).not.toHaveBeenCalled();
  });

  it("leads back to Billing", async () => {
    const { user } = show();
    await user.click(await screen.findByRole("button", { name: "Back to Billing" }));
    expect(navigate).toHaveBeenCalledWith({
      to: "/$workspace/settings/billing",
      params: { workspace: "acme" },
    });
  });

  it("shows why the price could not be read, and reads it again", async () => {
    const billingPreviewChange = vi
      .fn()
      .mockRejectedValueOnce(new Error("Bad gateway"))
      .mockResolvedValueOnce(preview);
    const { user } = show({ billingPreviewChange });
    await user.click(await screen.findByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("heading", { name: "Start your trial" })).toBeVisible();
  });

  it("is only for an owner", async () => {
    role = "admin";
    const { billingGetPlans } = show();
    await ledToBilling();
    expect(billingGetPlans).not.toHaveBeenCalled();
  });

  it("is only in the browser", async () => {
    show({}, { ...webPlatform(), kind: "desktop" });
    await ledToBilling();
  });

  it.each([
    [
      "the workspace has a plan",
      { billingGetOverview: { ...overview, stripeSubscriptionId: "s" } },
    ],
    ["the server has no form", { billingGetPlans: { ...plans, publishable_key: undefined } }],
    [
      "the plan is not sold",
      { billingGetPlans: { ...plans, plans: [{ ...plans.plans[0], purchasable: false }] } },
    ],
  ])("leads to Billing when %s", async (_case, answers) => {
    const asked = Object.fromEntries(
      Object.entries(answers).map(([name, answer]) => [name, vi.fn(async () => answer)]),
    );
    const { billingPreviewChange } = show(asked);
    await ledToBilling();
    expect(billingPreviewChange).not.toHaveBeenCalled();
  });

  it("sells no credits to a workspace that is read-only", async () => {
    search = {};
    show({ billingGetOverview: vi.fn(async () => ({ ...overview, readOnly: true })) });
    await ledToBilling();
  });
});

describe("the address", () => {
  it("has a whole number of seats", () => {
    expect(paySearch({ seats: 3 })).toEqual({ seats: 3 });
    expect(paySearch({ seats: "3" })).toEqual({ seats: 3 });
    for (const seats of [0, -1, 1.5, "x", undefined]) {
      expect(paySearch({ seats })).toEqual({ seats: undefined });
    }
  });

  it("has only a purchase that Billing can confirm", () => {
    expect(searchBought("trial")).toBe("trial");
    expect(searchBought("card")).toBeUndefined();
  });
});
