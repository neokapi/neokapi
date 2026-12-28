import type { ApiAdapter, Workspace } from "@neokapi/ui";
import { createMemoryHistory } from "@tanstack/react-router";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { BowrainApp } from "../BowrainApp";

const dana = {
  id: "u-1",
  name: "Dana",
  email: "dana@example.com",
  avatar_url: "",
  onboarded_at: "2026-12-01T00:00:00Z",
};

function start(listWorkspaces: () => Promise<Workspace[]>, createWorkspace = vi.fn()) {
  const api = {
    getConfig: vi.fn(async () => ({ mode: "server" })),
    getCurrentUser: vi.fn(async () => dana),
    listWorkspaces: vi.fn(listWorkspaces),
    createWorkspace,
  } as unknown as ApiAdapter;
  const history = createMemoryHistory({ initialEntries: ["/"] });
  const signOut = vi.fn(async () => {});
  render(
    <BowrainApp
      api={api}
      history={history}
      platform={{ kind: "desktop", openExternal: vi.fn(), signOut }}
    />,
  );
  return { history, signOut };
}

describe("the start page of a person without a workspace", () => {
  afterEach(() => vi.restoreAllMocks());

  it("creates a workspace and opens it", async () => {
    let workspaces: Workspace[] = [];
    const create = vi.fn(async (name: string, slug: string) => {
      const created = { id: "w-1", name, slug, role: "owner" } as Workspace;
      workspaces = [created];
      return created;
    });
    const { history } = start(async () => workspaces, create);

    await userEvent.click(await screen.findByRole("button", { name: "Create a workspace" }));
    await userEvent.type(screen.getByPlaceholderText("My Workspace"), "New team");
    await userEvent.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() => expect(history.location.pathname).toBe("/new-team"));
    expect(create).toHaveBeenCalledWith("New team", "new-team");
  });

  it("has the address of the account, and signs out", async () => {
    const { signOut } = start(async () => []);
    expect(await screen.findByText("You are signed in as dana@example.com.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Sign out" }));
    expect(signOut).toHaveBeenCalledTimes(1);
  });
});
