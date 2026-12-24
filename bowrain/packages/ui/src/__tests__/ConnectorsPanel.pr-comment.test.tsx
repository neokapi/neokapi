import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { ConnectorsPanel } from "../components/ConnectorsPanel";
import { ApiProvider } from "../context/ApiContext";
import type { ApiAdapter } from "../api/adapter";
import type { ConnectorInfo } from "../types/api";

function renderPanel(connectors: ConnectorInfo[]) {
  const adapter = {
    listConnectors: vi.fn().mockResolvedValue(connectors),
    getConnectorStatus: vi.fn().mockResolvedValue({}),
    getConnectorStatuses: vi.fn().mockResolvedValue({}),
    setPullRequestComment: vi.fn().mockResolvedValue(undefined),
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

describe("ConnectorsPanel pull request comment setting", () => {
  it("shows the stored mode on a repository connection", async () => {
    renderPanel([
      {
        id: "gh",
        name: "acme/site",
        category: "code",
        type: "forge",
        config: { pr_comment: "always" },
      },
    ]);
    const trigger = await screen.findByTestId("connector-pr-comment-gh");
    expect(trigger.textContent).toContain("On every pull request");
    expect(screen.getByText("Pull request comment")).toBeTruthy();
  });

  it("defaults to commenting when the check has something to report", async () => {
    renderPanel([{ id: "gh", name: "acme/site", category: "code", type: "forge" }]);
    const trigger = await screen.findByTestId("connector-pr-comment-gh");
    expect(trigger.textContent).toContain("When the check has something to report");
  });

  it("is absent on other connectors", async () => {
    renderPanel([{ id: "wp", name: "Blog", category: "cms", type: "wordpress" }]);
    await screen.findByTestId("connector-wp");
    expect(screen.queryByTestId("connector-pr-comment-wp")).toBeNull();
  });
});
