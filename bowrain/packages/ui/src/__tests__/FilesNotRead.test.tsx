import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import type { ApiAdapter } from "../api/adapter";
import { FilesNotRead } from "../components/FilesNotRead";

function show(files: number, permissions: string[], readConnectorFiles = vi.fn()) {
  const adapter = {
    getCallerPermissions: vi.fn().mockResolvedValue({ permissions, languages: [] }),
    readConnectorFiles,
  } as unknown as ApiAdapter;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const invalidate = vi.spyOn(client, "invalidateQueries");
  render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={adapter}>
        <WorkspaceProvider initialWorkspace={{ id: "w1", name: "Acme", slug: "acme" } as never}>
          <FilesNotRead workspaceSlug="acme" projectId="p1" connectorId="site" files={files} />
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { adapter, invalidate, readConnectorFiles };
}

describe("FilesNotRead", () => {
  it("shows the number and that it uses AI credits before it starts", async () => {
    const user = userEvent.setup();
    const { readConnectorFiles, invalidate } = show(
      212,
      ["translate"],
      vi.fn().mockResolvedValue({ files: 212, files_not_read: 0 }),
    );
    expect(screen.getByText("212 files not read for names and terms")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Read them" }));
    expect(readConnectorFiles).not.toHaveBeenCalled();
    expect(screen.getByRole("dialog")).toHaveTextContent("Read 212 files for names and terms?");
    expect(screen.getByRole("dialog")).toHaveTextContent(/uses AI credits/);

    await user.click(screen.getByRole("button", { name: "Read files" }));
    expect(readConnectorFiles).toHaveBeenCalledWith("acme", "p1", "site", 212);
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({ queryKey: ["connector-status", "acme"] }),
    );
  });

  it("shows why the reading did not start", async () => {
    const user = userEvent.setup();
    show(1, ["translate"], vi.fn().mockRejectedValue(new Error("no AI provider is set up")));
    expect(screen.getByText("1 file not read for names and terms")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Read it" }));
    await user.click(screen.getByRole("button", { name: "Read files" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
  });

  it("has no action for a person who may not start a run", async () => {
    const { adapter } = show(3, ["view_content"]);
    await waitFor(() => expect(adapter.getCallerPermissions).toHaveBeenCalled());
    await waitFor(() => expect(screen.queryByRole("button")).not.toBeInTheDocument());
    expect(screen.getByText("3 files not read for names and terms")).toBeInTheDocument();
  });
});
