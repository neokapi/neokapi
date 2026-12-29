// @vitest-environment jsdom
import { Suspense } from "react";
import { describe, expect, it, vi } from "vite-plus/test";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type ConnectorSyncStatus,
  type PermissionName,
  type ProjectInfo,
  type Workspace,
} from "@neokapi/ui";
import { ProjectConnectionsRoute } from "./settings-connections";

const activeWorkspace = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => vi.fn(),
  useParams: () => ({ workspace: "acme" }),
  useSearch: () => ({ project: "p1" }),
  useRouteContext: () => ({ activeWorkspace }),
}));

/** Opens the connections of a project whose repository has the status `held`. */
function open(held: Partial<ConnectorSyncStatus>, may: PermissionName[] = ["translate"]) {
  const status = { connectorId: "gh", lastSync: "2026-12-28T09:30:00Z", itemCount: 512, ...held };
  const answers: Partial<Record<keyof ApiAdapter, unknown>> = {
    getProject: { id: "p1", name: "Site", target_languages: ["fr"] } as ProjectInfo,
    listConnectors: [{ id: "gh", name: "acme/site", category: "code", type: "forge" }],
    getConnectorStatuses: { statuses: { gh: { errors: [], ...status } }, unknown: [] },
    getCallerPermissions: { permissions: may, languages: [] },
    getFirstImport: { files: 512, files_to_read: 0 },
    estimateConvergence: {
      counted_at: "2026-12-28T10:00:00Z",
      locales: [{ locale: "fr" }],
      source: { total: 9, ready: 9, held: 0 },
      totals: { pending: 9, via_memory: 0, via_ai: 9, token_estimate: 100 },
    },
  };
  const translateFirstImport = vi.fn().mockResolvedValue({ files: 512, files_read: 0 });
  const api = new Proxy({} as ApiAdapter, {
    get: (_, name) => {
      if (name === "translateFirstImport") return translateFirstImport;
      const answer = answers[name as keyof ApiAdapter];
      return () => (answer ? Promise.resolve(answer) : new Promise(() => undefined));
    },
  });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ApiProvider adapter={api}>
        <WorkspaceProvider initialWorkspace={activeWorkspace}>
          <Suspense fallback={null}>
            <ProjectConnectionsRoute />
          </Suspense>
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return translateFirstImport;
}

describe("the first import of a repository", () => {
  it("shows the files that are not translated, and asks before it starts them", async () => {
    const translate = open({ filesNotTranslated: 512, filesNotRead: 212 });
    const line = await screen.findByTestId("files-not-translated");
    expect(line).toHaveTextContent("512 files not translated");
    // Reading them for names and terms alone stays possible.
    expect(screen.getByTestId("files-not-read")).toBeInTheDocument();

    fireEvent.click(within(line).getByRole("button", { name: "Translate now" }));
    const dialog = within(await screen.findByRole("dialog"));
    await dialog.findByText("Blocks to translate");
    expect(translate).not.toHaveBeenCalled();
    fireEvent.click(dialog.getByRole("button", { name: "Translate now" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(translate).toHaveBeenCalledExactlyOnceWith("acme", "p1");
  });

  it("has no button for a person who may not translate", async () => {
    open({ filesNotTranslated: 1 }, ["view_content"]);
    const line = await screen.findByTestId("files-not-translated");
    expect(line).toHaveTextContent("1 file not translated");
    await waitFor(() => expect(within(line).queryByRole("button")).toBeNull());
  });

  it("shows nothing when every file is translated", async () => {
    open({});
    await screen.findByText("512 items");
    expect(screen.queryByTestId("files-not-translated")).toBeNull();
  });
});
