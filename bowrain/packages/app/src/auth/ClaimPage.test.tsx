import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  apiErrorFromResponse,
  ApiProvider,
  AuthProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type User,
} from "@neokapi/ui";
import { ClaimPage } from "./ClaimPage";

const user: User = {
  id: "user-1",
  email: "ada@example.com",
  name: "Ada Lovelace",
  avatar_url: "",
  onboarded_at: "2026-01-01T00:00:00Z",
};

function setup(claimProject: ApiAdapter["claimProject"]) {
  const api = {
    getCurrentUser: vi.fn().mockResolvedValue(user),
    listWorkspaces: vi.fn().mockResolvedValue([]),
    claimProject,
  } as unknown as ApiAdapter;
  const onCreateWorkspace = vi.fn();
  render(
    <ApiProvider adapter={api}>
      <AuthProvider initialUser={user}>
        <WorkspaceProvider initialWorkspaces={[]}>
          <ClaimPage token="abc123" onClaimed={vi.fn()} onCreateWorkspace={onCreateWorkspace} />
        </WorkspaceProvider>
      </AuthProvider>
    </ApiProvider>,
  );
  return { onCreateWorkspace };
}

describe("ClaimPage", () => {
  it("lets a person without a workspace of their own create one", async () => {
    const { onCreateWorkspace } = setup(
      vi
        .fn()
        .mockRejectedValue(apiErrorFromResponse(400, '{"error":"no personal workspace found"}')),
    );

    await userEvent.click(await screen.findByRole("button", { name: "Create your workspace" }));

    expect(onCreateWorkspace).toHaveBeenCalledOnce();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(screen.queryByText("Couldn't claim the project")).toBeNull();
  });

  it("shows why a workspace that is read-only takes no project, and can try again", async () => {
    const sentence =
      "The trial of this workspace has ended. The owner can subscribe under Settings, Billing. You can still read and export everything.";
    const claimProject = vi
      .fn()
      .mockRejectedValueOnce(
        apiErrorFromResponse(
          403,
          JSON.stringify({
            error: sentence,
            message: sentence,
            code: "workspace_read_only",
            reason: "trial_ended",
          }),
        ),
      )
      .mockResolvedValueOnce({ project_id: "p1", workspace_slug: "ada" });
    setup(claimProject);

    expect(await screen.findByText("Couldn't claim the project")).toBeTruthy();
    expect(screen.getByText(/The trial of this workspace has ended/)).toBeTruthy();
    expect(screen.getByText(/The owner can subscribe under Settings, Billing/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Create your workspace" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));

    expect(await screen.findByText("Project Claimed!")).toBeTruthy();
  });
});
