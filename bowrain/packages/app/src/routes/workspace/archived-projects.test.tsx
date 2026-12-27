// @vitest-environment jsdom
import { expect, it, vi } from "vite-plus/test";
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiProvider,
  AuthProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type Workspace,
} from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../../platform";
import { ArchivedProjectsRoute } from "./archived-projects";

const activeWorkspace = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => vi.fn(),
  useParams: () => ({ workspace: "acme" }),
  useSearch: () => ({}),
  useRouteContext: () => ({ activeWorkspace }),
}));

it("shows why a project could not be restored", async () => {
  const refusal = Object.assign(
    new Error('403: {"current":2,"error":"custodian_seats_reached","paid":1}'),
    { status: 403 },
  );
  const api = {
    listArchivedProjects: () => Promise.resolve([{ id: "p1", name: "Shop", target_languages: [] }]),
    restoreProject: () => Promise.reject(refusal),
  };
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PlatformProvider platform={webPlatform()}>
        <ApiProvider
          adapter={
            new Proxy({} as ApiAdapter, {
              get: (_, name) =>
                name in api
                  ? api[name as keyof typeof api]
                  : () => Promise.reject(new Error("not in this test")),
            })
          }
        >
          <AuthProvider>
            <WorkspaceProvider initialWorkspace={activeWorkspace}>
              <ArchivedProjectsRoute />
            </WorkspaceProvider>
          </AuthProvider>
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
  fireEvent.click(await screen.findByRole("button", { name: /Restore/ }));
  expect(await screen.findByText(/The project could not be restored/)).toBeTruthy();
  expect(screen.getByText(/This workspace pays for 1 custodian seat/)).toBeTruthy();
});
