// @vitest-environment jsdom
//
// Explore, in a router and over a server of its own.
import { afterEach, expect, it } from "vite-plus/test";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import { ApiProvider, RestApiAdapter, WorkspaceProvider, type Workspace } from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../../platform";
import { ExplorerRoute } from "./context-explorer";

afterEach(cleanup);

const USES = {
  concept_id: "returns",
  occurrences: 1,
  projects: [{ project_id: "p2", name: "Help", uses: 1 }],
  uses: [
    {
      project_id: "p2",
      project_name: "Help",
      stream: "spring",
      document: "help/returns.md",
      block_id: "intro",
      locale: "nb",
      term: "retur",
      text: "Slik sender du en retur",
      occurrences: 1,
    },
  ],
};

function open() {
  const api = new RestApiAdapter("", null, async (url) => {
    const path = new URL(url, "http://host").pathname.replace("/api/v1/acme", "");
    if (path === "/projects") return Response.json([{ id: "p2", name: "Help", collections: [] }]);
    if (path === "/profiles") return Response.json({ profiles: [], terms: { concept_count: 1 } });
    if (path === "/concepts") {
      return Response.json({
        concepts: [
          { id: "returns", terms: [{ text: "return", locale: "en", status: "preferred" }] },
        ],
        total_count: 1,
      });
    }
    if (path === "/context/concepts/returns/projects") return Response.json(USES);
    return Response.json({});
  });
  const root = createRootRoute({
    beforeLoad: () => ({ activeWorkspace: { slug: "acme", name: "Acme" } }),
    component: Outlet,
  });
  const page = createRoute({
    getParentRoute: () => root,
    path: "/$workspace/context/explorer",
    component: ExplorerRoute,
  });
  const document = createRoute({
    getParentRoute: () => root,
    path: "/$workspace/p/$projectId/s/$stream/at/$",
    component: () => <h1>The document</h1>,
  });
  const router = createRouter({
    routeTree: root.addChildren([page, document]),
    history: createMemoryHistory({ initialEntries: ["/acme/context/explorer"] }),
  });
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PlatformProvider platform={webPlatform()}>
        <ApiProvider adapter={api}>
          <WorkspaceProvider initialWorkspace={{ slug: "acme" } as Workspace}>
            <RouterProvider router={router as never} />
          </WorkspaceProvider>
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
}

it("opens a use of a term in its document, in its project and on its stream", async () => {
  open();
  fireEvent.change(await screen.findByTestId("search-input"), { target: { value: "return" } });
  fireEvent.click(screen.getByRole("button", { name: "Search" }));
  fireEvent.click(await screen.findByRole("button", { name: /return/ }));
  const use = await screen.findByRole("link", { name: /Slik sender du en retur/ });
  expect(use).toHaveAttribute(
    "href",
    "/acme/p/p2/s/spring/at/help/returns.md?block=intro&edition=nb",
  );
  fireEvent.click(use);
  expect(await screen.findByRole("heading", { name: "The document" })).toBeInTheDocument();
});
