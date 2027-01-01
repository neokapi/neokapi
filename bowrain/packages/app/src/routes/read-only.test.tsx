import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiProvider, type ApiAdapter, type Workspace } from "@neokapi/ui";
import { describe, expect, it } from "vite-plus/test";
import { PlatformProvider, webPlatform } from "../platform";
import { ReadOnlyStrip } from "./read-only";

const plans = {
  plans: [
    { id: "pro", name: "Pro", purchasable: true, price: { amount: 900, currency: "usd" } },
    { id: "team", name: "Team", purchasable: true, price: { amount: 4900, currency: "usd" } },
  ],
  credit_pack: { credits: 1, purchasable: false },
  trial: { days: 14, credits: 200_000 },
};

/** Shows the strip of a workspace on a page of it. */
async function show(
  path: string,
  {
    reason = "trial_offered",
    role = "owner",
    sells = plans as object | null,
    platform = webPlatform(),
  } = {},
) {
  const api = {
    getWorkspacePermissions: async () => ({
      permissions: [],
      languages: [],
      read_only: { reason },
    }),
    billingGetPlans: async () => {
      if (!sells) throw new Error("no billing here");
      return sells;
    },
  } as unknown as ApiAdapter;
  const workspace = { slug: "acme", name: "Acme", role } as Workspace;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createRouter({
    routeTree: createRootRoute({ component: () => <ReadOnlyStrip workspace={workspace} /> }),
    history: createMemoryHistory({ initialEntries: [path] }),
    defaultNotFoundComponent: () => null,
  });
  render(
    <QueryClientProvider client={client}>
      <PlatformProvider platform={platform}>
        <ApiProvider adapter={api}>
          <RouterProvider router={router} />
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
  await waitFor(() =>
    expect(
      screen.queryByTestId("trial-offer") ?? screen.queryByTestId("read-only-notice"),
    ).not.toBeNull(),
  );
  return router;
}

describe("a new workspace whose trial has not started", () => {
  it("offers the trial to its owner on Home", async () => {
    await show("/acme");
    expect(screen.getByTestId("trial-offer")).toHaveTextContent("Start your trial");
    expect(screen.queryByTestId("read-only-notice")).toBeNull();
  });

  it.each([
    ["on another page", "/acme/review", {}],
    ["when the prices cannot be read", "/acme", { sells: null }],
  ])("has the strip with the way to Billing %s", async (_, path, more) => {
    await show(path, more);
    expect(screen.queryByTestId("trial-offer")).toBeNull();
    expect(screen.getByRole("button", { name: "Start your trial" })).toBeTruthy();
  });

  // The offer has the price and the dates, so the next page is the one for the card.
  it.each([
    ["the offer", "/acme"],
    ["the strip", "/acme/review"],
  ])("leads to the payment page from %s", async (_, path) => {
    const router = await show(path, { sells: { ...plans, publishable_key: "pk_test_1" } });
    await waitFor(async () => {
      await userEvent.click(screen.getByRole("button", { name: "Start your trial" }));
      expect(router.state.location.pathname).toBe("/acme/settings/billing/pay");
    });
    expect(router.state.location.searchStr).toBe("?plan=team");
  });

  it("leads to the plan on sale when the suggested one is not", async () => {
    const sells = { ...plans, plans: [plans.plans[0]], publishable_key: "pk_test_1" };
    const router = await show("/acme", { sells });
    expect(screen.getByTestId("trial-offer").textContent).toContain("14 days of Pro");
    await userEvent.click(screen.getByRole("button", { name: "Start your trial" }));
    await waitFor(() => expect(router.state.location.searchStr).toBe("?plan=pro"));
  });

  it("leads to the cards of the plans from the offer", async () => {
    const router = await show("/acme", { sells: { ...plans, publishable_key: "pk_test_1" } });
    expect(screen.getByTestId("trial-offer").textContent).toContain("14 days of Team");
    await userEvent.click(screen.getByRole("button", { name: "Choose another plan" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/acme/settings/billing"));
  });

  it.each([
    ["a server without the key of the form", { sells: plans }],
    [
      "the desktop app",
      {
        sells: { ...plans, publishable_key: "pk_test_1" },
        platform: { ...webPlatform(), kind: "desktop" as const },
      },
    ],
  ])("leads to Billing on %s", async (_, more) => {
    const router = await show("/acme", more);
    await userEvent.click(screen.getByRole("button", { name: "Start your trial" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/acme/settings/billing"));
  });

  it("shows a member what the owner can do", async () => {
    await show("/acme", { role: "member" });
    expect(screen.getByTestId("read-only-notice")).toHaveTextContent(
      "The owner can start it under Settings, Billing.",
    );
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("offers no trial for a workspace whose trial has ended", async () => {
    await show("/acme", { reason: "trial_ended" });
    expect(screen.queryByTestId("trial-offer")).toBeNull();
    expect(screen.getByRole("button", { name: "Subscribe" })).toBeTruthy();
  });
});
