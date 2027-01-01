import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiProvider, type ApiAdapter, type WorkspacePlanNotice } from "@neokapi/ui";
import { describe, expect, it, vi } from "vite-plus/test";
import { PlanNoticeOf } from "./plan-notice";

function show(plan_notice?: WorkspacePlanNotice) {
  const read = vi.fn(async () => ({ permissions: [], languages: [], plan_notice }));
  const router = createRouter({
    routeTree: createRootRoute({ component: () => <PlanNoticeOf slug="acme" /> }),
    history: createMemoryHistory({ initialEntries: ["/acme/review"] }),
    defaultNotFoundComponent: () => null,
  });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ApiProvider adapter={{ getWorkspacePermissions: read } as unknown as ApiAdapter}>
        <RouterProvider router={router} />
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { router, read };
}

describe("the plan in the top bar", () => {
  it("has the days left of a trial, and opens Billing", async () => {
    const ends = new Date(Date.now() + 8.5 * 86_400_000).toISOString();
    const { router } = show({ trial_ends_at: ends });
    const mark = await screen.findByTestId("plan-notice");
    expect(mark.textContent).toBe("Trial9 days left");
    await userEvent.click(mark);
    await waitFor(() => expect(router.state.location.pathname).toBe("/acme/settings/billing"));
  });

  it("has a failed payment", async () => {
    show({ payment_failed: true });
    expect((await screen.findByTestId("plan-notice")).textContent).toBe("Payment failed");
  });

  it("is not there for a plan that needs nothing", async () => {
    const { read } = show();
    await waitFor(() => expect(read).toHaveBeenCalled());
    expect(screen.queryByTestId("plan-notice")).toBeNull();
  });
});
