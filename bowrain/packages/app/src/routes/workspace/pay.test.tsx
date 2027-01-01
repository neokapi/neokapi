// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiError,
  ApiProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type Workspace,
} from "@neokapi/ui";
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
  plans: [
    { id: "pro", name: "Pro", purchasable: true, max_members: 1 },
    { id: "team", name: "Team", purchasable: true, max_members: -1 },
    { id: "enterprise", name: "Enterprise", purchasable: false, max_members: -1 },
  ],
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

  it("shows the plan that was chosen, and leads to the others on Billing", async () => {
    search = { plan: "pro" };
    const { user, billingPreviewPlan } = show({
      billingPreviewPlan: vi.fn(async () => ({ ...preview, plan: "pro", amount: 900 })),
    });
    expect(await screen.findByTestId("order-summary")).toHaveTextContent("Pro1 person");
    expect(billingPreviewPlan).toHaveBeenCalledWith("acme", "pro");
    await user.click(screen.getByRole("button", { name: "Choose another plan" }));
    expect(navigate).toHaveBeenCalledWith({
      to: "/$workspace/settings/billing",
      params: { workspace: "acme" },
    });
  });

  it("shows that the plan is for fewer people than the workspace has", async () => {
    search = { plan: "pro" };
    const sentence = "Pro is for one person, and this workspace has 3 members.";
    const body = {
      error: sentence,
      message: sentence,
      code: "member_limit",
      plan: "Pro",
      max_members: 1,
      members: 3,
      choosing: true,
    };
    const { user } = show({
      billingPreviewPlan: vi.fn(async () => {
        throw new ApiError({
          message: sentence,
          status: 409,
          body,
          bodyText: JSON.stringify(body),
        });
      }),
    });
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Pro is for one person");
    expect(alert).toHaveTextContent("This workspace has 3 members. Remove members first.");
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Choose another plan" }));
    await user.click(screen.getByRole("button", { name: "Open People" }));
    expect(navigate.mock.calls.map(([{ to }]) => to)).toEqual([
      "/$workspace/settings/billing",
      "/$workspace/settings/people",
    ]);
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
      { billingGetPlans: { ...plans, plans: [{ ...plans.plans[1], purchasable: false }] } },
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
  it("has the plan, and none for a credit pack", () => {
    expect(paySearch({ plan: "team" })).toEqual({ plan: "team" });
    expect(paySearch({})).toEqual({});
  });

  // The server has the list, which can be newer than this page.
  it.each(["enterprise", "free", 1, ""])(
    "leads to Billing for a plan not sold here: %s",
    async (plan) => {
      search = { ...paySearch({ plan }) };
      show();
      await ledToBilling();
    },
  );

  it("has only a purchase that Billing can confirm", () => {
    expect(searchBought("trial")).toBe("trial");
    expect(searchBought("card")).toBeUndefined();
  });
});
