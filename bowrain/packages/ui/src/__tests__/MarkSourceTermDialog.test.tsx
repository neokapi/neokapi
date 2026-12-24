import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import type { ApiAdapter } from "../api/adapter";
import type { Workspace } from "../types/api";
import { MarkSourceTermDialog } from "../components/review/MarkSourceTermDialog";

const workspace: Workspace = {
  id: "ws-1",
  name: "Demo",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

describe("MarkSourceTermDialog", () => {
  it("sends a forbidden mark for review as the concept it creates in this project", async () => {
    const user = userEvent.setup();
    const createConcept = vi.fn();
    const appendChangesetOp = vi.fn().mockResolvedValue({});
    const submitChangeset = vi.fn().mockResolvedValue({ id: "cs-new" });
    const adapter = {
      createConcept,
      createChangeset: vi.fn().mockResolvedValue({ id: "cs-new" }),
      appendChangesetOp,
      submitChangeset,
    } as unknown as ApiAdapter;
    const onOpenChangeset = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ApiProvider adapter={adapter}>
          <WorkspaceProvider initialWorkspace={workspace}>
            <MarkSourceTermDialog
              open
              onOpenChange={vi.fn()}
              projectId="p-web"
              sourceLocale="en-US"
              initialTerm="utilize"
              onOpenChangeset={onOpenChangeset}
            />
          </WorkspaceProvider>
        </ApiProvider>
      </QueryClientProvider>,
    );

    await user.click(screen.getByTestId("mark-term-status"));
    await user.click(await screen.findByRole("option", { name: "Forbidden" }));
    await user.click(screen.getByTestId("mark-term-submit"));

    await waitFor(() => expect(onOpenChangeset).toHaveBeenCalledWith("cs-new"));
    expect(createConcept).not.toHaveBeenCalled();
    expect(appendChangesetOp).toHaveBeenCalledWith("demo", "cs-new", {
      op: "concept.create",
      payload: {
        concept: expect.objectContaining({
          id: expect.stringMatching(/^[0-9a-f]{32}$/),
          project_id: "p-web",
          properties: { project_id: "p-web" },
          terms: [{ text: "utilize", locale: "en-US", status: "forbidden" }],
        }),
      },
    });
    expect(submitChangeset).toHaveBeenCalledWith("demo", "cs-new");
  });
});
