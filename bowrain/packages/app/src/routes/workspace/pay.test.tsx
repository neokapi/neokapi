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
  search = { plan: "team" };
  navigate.mockClear();
});

const plans = {
  plans: [{ id: "team", name: "Team", purchasable: true, features: [] }],
  credit_pack: { credits: 1_000_000, purchasable: true, price: { amount: 1500, currency: "usd" } },
  publishable_key: "pk_test_1",
};

const overview = {
  subscription: { plan: "team", status: "trial_offered" },
  spendableCredits: 0,
  readOnly: false,
};

const preview = {
  plan: "team",
  currency: "usd",
  amount: 4900,
  dueNow: 0,
  creditsNow: 200_000,
  monthlyCredits: 2_000_000,
  trialEndsAt: "2027-01-24T09:00:00Z",
};

type Answers = Record<string, unknown>;

function show(answers: Answers = {}, platform: PlatformAdapter = webPlatform()) {
  const calls = {
    billingGetPlans: vi.fn(async () => plans),
    billingGetOverview: vi.fn(async () => overview),
    billingPreviewPlan: vi.fn(async () => preview),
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
  it("shows the price of the plan in the address and opens the form for it", async () => {
    const { user, billingPreviewPlan, billingOpenPayment } = show();
    expect(await screen.findByRole("heading", { name: "Start your trial" })).toBeVisible();
    expect(document.title).toBe("Start your trial · Bowrain");
    expect(billingPreviewPlan).toHaveBeenCalledWith("acme", "team");
    await user.click(screen.getByRole("checkbox", { name: /^Start right away/ }));
    await waitFor(() =>
      expect(billingOpenPayment).toHaveBeenCalledExactlyOnceWith(
        "acme",
        { kind: "plan", plan: "team" },
        `${window.location.origin}/acme/settings/billing?payment={CHECKOUT_SESSION_ID}`,
        true,
        expect.objectContaining({ language: "en" }),
      ),
    );
  });

  it("sells a credit pack without a preview", async () => {
    search = {};
    const { billingPreviewPlan } = show();
    expect(await screen.findByRole("heading", { name: "Buy credits" })).toBeVisible();
    expect(billingPreviewPlan).not.toHaveBeenCalled();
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
    const billingPreviewPlan = vi
      .fn()
      .mockRejectedValueOnce(new Error("Bad gateway"))
      .mockResolvedValueOnce(preview);
    const { user } = show({ billingPreviewPlan });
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
    const { billingPreviewPlan } = show(asked);
    await ledToBilling();
    expect(billingPreviewPlan).not.toHaveBeenCalled();
  });

  it("sells no credits to a workspace that is read-only", async () => {
    search = {};
    show({ billingGetOverview: vi.fn(async () => ({ ...overview, readOnly: true })) });
    await ledToBilling();
  });
});

describe("the address", () => {
  it("has only a plan that is sold here", () => {
    expect(paySearch({ plan: "team" })).toEqual({ plan: "team" });
    for (const plan of ["enterprise", "free", 1, "", undefined]) {
      expect(paySearch({ plan })).toEqual({ plan: undefined });
    }
  });

  it("has only a purchase that Billing can confirm", () => {
    expect(searchBought("trial")).toBe("trial");
    expect(searchBought("card")).toBeUndefined();
  });
});
