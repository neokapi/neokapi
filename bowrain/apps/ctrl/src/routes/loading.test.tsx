import { act, type ComponentType } from "react";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { BreadcrumbProvider, SidebarProvider } from "@neokapi/ui";
import { AIUsageRoute } from "./ai-usage";
import { DashboardRoute } from "./dashboard";
import { EventsRoute } from "./events";
import { HealthRoute } from "./health";
import { OverridesRoute } from "./overrides";
import { PlatformRoute } from "./platform";
import { SlugReservationsRoute } from "./slug-reservations";
import { UpsellsRoute } from "./upsells";
import { UsersRoute } from "./users";
import { WorkspaceDetailRoute } from "./workspace-detail";
import { WorkspacesRoute } from "./workspaces";

/** Each page, and what it shows when its request fails. */
const PAGES: [name: string, page: ComponentType, failure: string][] = [
  ["Dashboard", DashboardRoute, "Could not load the figures"],
  ["Workspaces", WorkspacesRoute, "Could not load the workspaces"],
  ["Workspace", WorkspaceDetailRoute, "Could not load the workspace"],
  ["Users", UsersRoute, "Could not load the users"],
  ["Events", EventsRoute, "Could not load the events"],
  ["Overrides", OverridesRoute, "Could not load the feature overrides"],
  ["Upsells", UpsellsRoute, "Could not load the upsells"],
  ["Slug reservations", SlugReservationsRoute, "Could not load the reservations"],
  ["Platform", PlatformRoute, "Could not load the platform settings"],
  ["Health", HealthRoute, "Could not load the health of the services"],
  ["AI usage", AIUsageRoute, "Could not load AI usage"],
];

/** The empty states of these pages: true only after an answer. */
const EMPTY = /No [a-z ]+ (found|detected|recorded)|No active reservations|No AI calls/;

let container: HTMLDivElement;
let root: Root;

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  window.matchMedia ??= ((query: string) => ({
    matches: false,
    media: query,
    addEventListener() {},
    removeEventListener() {},
  })) as unknown as typeof window.matchMedia;
  container = document.body.appendChild(document.createElement("div"));
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

async function open(Page: ComponentType) {
  const rootRoute = createRootRoute();
  const page = createRoute({
    getParentRoute: () => rootRoute,
    path: "/$workspaceId",
    component: Page,
  });
  const router = createRouter({
    routeTree: rootRoute.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ["/ws1"] }),
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () => {
    await router.load();
    root.render(
      <QueryClientProvider client={client}>
        <SidebarProvider>
          <BreadcrumbProvider>
            <RouterProvider router={router as never} />
          </BreadcrumbProvider>
        </SidebarProvider>
      </QueryClientProvider>,
    );
  });
}

describe("a page of the admin site", () => {
  it.each(PAGES)("%s shows the shape of its content while it loads", async (_name, Page) => {
    vi.stubGlobal("fetch", () => new Promise(() => {}));
    await open(Page);
    expect(container.querySelector("[data-slot='skeleton']")).not.toBeNull();
    expect(container.querySelector("[role='status']")?.textContent).toBe("Loading");
    expect(container.querySelector(".animate-spin, .animate-pulse")).toBeNull();
    expect(container.textContent).not.toMatch(EMPTY);
  });

  it.each(PAGES)("%s shows the error when its request fails", async (_name, Page, failure) => {
    vi.stubGlobal("fetch", () =>
      Promise.resolve(new Response('{"error":"the database is away"}', { status: 500 })),
    );
    await open(Page);
    await vi.waitFor(() => expect(container.textContent).toContain(failure));
    expect(container.querySelector("[data-slot='skeleton']")).toBeNull();
    expect(container.textContent).not.toMatch(EMPTY);
  });
});
