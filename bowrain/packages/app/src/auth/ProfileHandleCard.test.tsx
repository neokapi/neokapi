import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider, WorkspaceProvider, type ApiAdapter, type Workspace } from "@neokapi/ui";
import { ProfileHandleCard } from "./ProfileHandleCard";

const workspace = (type: string, slug: string) =>
  ({ id: slug, slug, name: slug, type }) as Workspace;

function setup(workspaces: Workspace[]) {
  const api = { listWorkspaces: vi.fn().mockResolvedValue(workspaces) } as unknown as ApiAdapter;
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <ApiProvider adapter={api}>
        <WorkspaceProvider>
          <ProfileHandleCard />
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
}

describe("ProfileHandleCard", () => {
  it("shows the address of the personal workspace, and says that it stays", async () => {
    setup([workspace("team", "fernwell"), workspace("personal", "ada")]);

    await screen.findByText("ada");
    expect(screen.getByText(/It cannot be changed at the moment/)).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
