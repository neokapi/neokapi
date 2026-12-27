import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ConnectorsPanel } from "../components/ConnectorsPanel";
import { ApiProvider } from "../context/ApiContext";
import type { ApiAdapter } from "../api/adapter";
import type { ConnectorInfo } from "../types/api";

const blog: ConnectorInfo = {
  id: "wp",
  name: "Blog",
  category: "cms",
  type: "wordpress",
  config: { url: "https://blog.example.com", username: "ada", password: "" },
};
const stopped: ConnectorInfo = { ...blog, needs_secrets: ["password"] };

function renderPanel(adapter: Partial<ApiAdapter>) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ApiProvider
        adapter={
          {
            getConnectorStatuses: vi.fn().mockResolvedValue({ statuses: {}, unknown: [] }),
            ...adapter,
          } as unknown as ApiAdapter
        }
      >
        <ConnectorsPanel title="Docs site · Connections" workspaceSlug="acme" projectId="p1" />
      </ApiProvider>
    </QueryClientProvider>,
  );
}

describe("ConnectorsPanel with a secret the server can't open", () => {
  it("takes the secret again and keeps the other settings", async () => {
    const updateConnector = vi.fn().mockResolvedValue(blog);
    renderPanel({
      listConnectors: vi.fn().mockResolvedValueOnce([stopped]).mockResolvedValue([blog]),
      updateConnector,
    });
    fireEvent.click(await screen.findByTestId("connector-secrets-wp"));
    expect(screen.queryByTestId("connector-fetch-wp")).toBeNull();

    const save = screen.getByRole("button", { name: "Save" });
    expect(save.hasAttribute("disabled")).toBe(true);
    fireEvent.change(screen.getByLabelText("Application password"), { target: { value: "new" } });
    fireEvent.click(save);

    await waitFor(() =>
      expect(updateConnector).toHaveBeenCalledWith("acme", "wp", {
        url: "https://blog.example.com",
        username: "ada",
        password: "new",
      }),
    );
    expect(await screen.findByTestId("connector-fetch-wp")).toBeTruthy();
    expect(screen.queryByTestId("connector-secrets-wp")).toBeNull();
  });

  it("shows why the server refused the secret", async () => {
    renderPanel({
      listConnectors: vi.fn().mockResolvedValue([stopped]),
      updateConnector: vi.fn().mockRejectedValue(new Error("the site didn't accept it")),
    });
    fireEvent.click(await screen.findByTestId("connector-secrets-wp"));
    fireEvent.change(screen.getByLabelText("Application password"), { target: { value: "new" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("the site didn't accept it")).toBeTruthy();
  });
});
