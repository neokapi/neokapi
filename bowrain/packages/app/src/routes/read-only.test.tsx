import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { render, screen, waitFor } from "@testing-library/react";
import { ApiProvider, type ApiAdapter, type Workspace } from "@neokapi/ui";
import { describe, expect, it } from "vite-plus/test";
import { ReadOnlyStrip } from "./read-only";

const plans = {
  plans: [
    { id: "team", name: "Team", purchasable: true, price: { amount: 2000, currency: "usd" } },
  ],
  credit_pack: { credits: 1, purchasable: false },
  trial: { days: 14, credits: 200_000 },
};

/** Shows the strip of a workspace on a page of it. */
async function show(
  path: string,
  { reason = "trial_offered", role = "owner", sells = plans as object | null } = {},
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
      <ApiProvider adapter={api}>
        <RouterProvider router={router} />
      </ApiProvider>
    </QueryClientProvider>,
  );
  await waitFor(() =>
    expect(
      screen.queryByTestId("trial-offer") ?? screen.queryByTestId("read-only-notice"),
    ).not.toBeNull(),
  );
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

  it("shows a member what the owner can do", async () => {
    await show("/acme", { role: "member" });
    expect(screen.getByTestId("read-only-notice")).toHaveTextContent(
      "The owner can start it under Settings, Billing.",
    );
    expect(screen.queryByRole("button")).toBeNull();
  });

  it.each([
    ["/acme", ["Remove editors", "Add seats"]],
    ["/acme/settings/billing", ["Remove editors"]],
    ["/acme/settings/people", ["Add seats"]],
  ])("has the ways out of too many editors on %s", async (path, buttons) => {
    await show(path, { reason: "too_many_editors" });
    expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual(buttons);
  });

  it("offers no trial for a workspace whose trial has ended", async () => {
    await show("/acme", { reason: "trial_ended" });
    expect(screen.queryByTestId("trial-offer")).toBeNull();
    expect(screen.getByRole("button", { name: "Subscribe" })).toBeTruthy();
  });
});
