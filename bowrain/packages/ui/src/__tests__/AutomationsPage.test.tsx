import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { AutomationsPage } from "../components/AutomationsPage";
import { ApiProvider } from "../context/ApiContext";
import type { ApiAdapter } from "../api/adapter";
import type { AutomationRule } from "../types/api";

function rule(id: string, enabled: boolean): AutomationRule {
  return {
    id,
    project_id: "p1",
    name: `Rule ${id}`,
    trigger: "connector.push.completed",
    conditions: [],
    actions: [{ type: "notify", config: {} }],
    enabled,
    builtin: false,
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
  };
}

function renderPage(adapter: ApiAdapter) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      <ApiProvider adapter={adapter}>{children}</ApiProvider>
    </QueryClientProvider>
  );
  return render(<AutomationsPage workspaceSlug="acme" projectId="p1" />, { wrapper });
}

describe("AutomationsPage rule switch", () => {
  it("sends the state the switch moves to", async () => {
    const user = userEvent.setup();
    const toggleAutomationRule = vi.fn(
      async (_ws: string, _pid: string, id: string, enabled: boolean) => rule(id, enabled),
    );
    const adapter = {
      listAutomationRules: vi.fn(async () => [rule("on", true), rule("off", false)]),
      listAutomationHistory: vi.fn(async () => ({ entries: [] })),
      toggleAutomationRule,
    } as unknown as ApiAdapter;
    renderPage(adapter);

    await screen.findByText("Rule on");
    const switches = screen.getAllByRole("switch");
    expect(switches).toHaveLength(2);

    await user.click(switches[0]);
    await waitFor(() =>
      expect(toggleAutomationRule).toHaveBeenCalledWith("acme", "p1", "on", false),
    );

    await user.click(switches[1]);
    await waitFor(() =>
      expect(toggleAutomationRule).toHaveBeenCalledWith("acme", "p1", "off", true),
    );
  });
});
