import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { ConnectorsPanel } from "../components/ConnectorsPanel";
import { ApiProvider } from "../context/ApiContext";
import type { ApiAdapter } from "../api/adapter";

const reason = "Nothing new was stored. kapi.yaml has redaction rules (defaults.redaction).";

/** The batch status answer for the one connector of the panel. */
function statusWith(errors: string[]): Awaited<ReturnType<ApiAdapter["getConnectorStatuses"]>> {
  const gh = {
    connectorId: "gh",
    lastSync: "",
    itemCount: 3,
    fileCount: 0,
    wordCount: 0,
    pendingPull: 0,
    pendingPush: 0,
    errors,
  };
  return { statuses: { gh }, unknown: [] };
}

function renderPanel(api: Partial<ApiAdapter>) {
  const adapter = {
    listConnectors: vi
      .fn()
      .mockResolvedValue([{ id: "gh", name: "acme/site", category: "code", type: "forge" }]),
    ...api,
  } as unknown as ApiAdapter;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      <ApiProvider adapter={adapter}>{children}</ApiProvider>
    </QueryClientProvider>
  );
  render(<ConnectorsPanel title="Docs site · Connections" workspaceSlug="acme" projectId="p1" />, {
    wrapper,
  });
}

describe("ConnectorsPanel sync errors", () => {
  it("shows why the last sync stopped", async () => {
    renderPanel({ getConnectorStatuses: vi.fn().mockResolvedValue(statusWith([reason])) });
    expect((await screen.findByTestId("connector-error-gh")).textContent).toBe(reason);
  });

  it("shows no error after a sync that worked", async () => {
    renderPanel({ getConnectorStatuses: vi.fn().mockResolvedValue(statusWith([])) });
    await screen.findByText("3 items");
    expect(screen.queryByTestId("connector-error-gh")).toBeNull();
  });

  it("reads the status again after a fetch that failed, and shows the reason once", async () => {
    const getConnectorStatuses = vi
      .fn()
      .mockResolvedValueOnce(statusWith([]))
      .mockResolvedValue(statusWith([reason]));
    renderPanel({
      getConnectorStatuses,
      fetchConnector: vi.fn().mockRejectedValue(new Error(reason)),
    });
    await screen.findByText("3 items");
    fireEvent.click(screen.getByTestId("connector-fetch-gh"));
    await waitFor(() => expect(getConnectorStatuses).toHaveBeenCalledTimes(2));
    await screen.findByText("1 error");
    expect(screen.getAllByTestId("connector-error-gh").map((e) => e.textContent)).toEqual([reason]);
  });
});
