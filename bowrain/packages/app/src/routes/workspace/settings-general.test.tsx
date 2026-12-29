// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiProvider,
  AuthProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type Workspace,
} from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../../platform";
import { useUIStore } from "../../stores/ui-store";
import { WorkspaceGeneralRoute } from "./settings-general";

const activeWorkspace = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;

const navigate = vi.hoisted(() => vi.fn());

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => navigate,
  useParams: () => ({ workspace: "acme" }),
  useSearch: () => ({}),
  useRouteContext: () => ({ activeWorkspace }),
}));

/** An API whose archive answers with `archived` and that leaves every other request open. */
function withArchive(archived: Promise<unknown[]>): ApiAdapter {
  return new Proxy({} as ApiAdapter, {
    get: (_, name) => () =>
      name === "listArchivedProjects" ? archived : new Promise(() => undefined),
  });
}

function open(api: ApiAdapter, workspace = activeWorkspace) {
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PlatformProvider platform={webPlatform()}>
        <ApiProvider adapter={api}>
          <AuthProvider>
            <WorkspaceProvider initialWorkspace={workspace}>
              <WorkspaceGeneralRoute />
            </WorkspaceProvider>
          </AuthProvider>
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
}

describe("the link to the archived projects", () => {
  it.each([
    ["one project", [{ id: "p1" }], "See 1 project"],
    ["two projects", [{ id: "p1" }, { id: "p2" }], "See 2 projects"],
    ["an empty archive", [], "See the archive"],
  ])("counts %s", async (_name, archived, label) => {
    open(withArchive(Promise.resolve(archived)));
    expect(await screen.findByRole("button", { name: label })).toBeTruthy();
  });

  it("names no number while the archive is read", async () => {
    open(withArchive(new Promise(() => undefined)));
    expect(await screen.findByRole("button", { name: "See the archive" })).toBeTruthy();
  });
});

describe("the versions", () => {
  it("show a commit once when the build has no release tag", async () => {
    const web = {
      version: "d549d45f0c",
      commit: "d549d45f0c",
      build_date: "2026-12-27T22:37:47Z",
      component: "web",
    };
    vi.stubGlobal("fetch", (url: string) =>
      url === "/version.json" ? Promise.resolve(Response.json(web)) : new Promise(() => undefined),
    );
    try {
      open(withArchive(new Promise(() => undefined)));
      expect(await screen.findByText("d549d45f0c · 2026-12-27T22:37:47Z")).toBeTruthy();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

describe("deleting the workspace", () => {
  const deletion = { name: "Acme", projects: 3, other_members: 4, subscribed: true };

  /** An API that deletes, and that leaves the requests of the rest of the page open. */
  function withDeletion(answers: Partial<ApiAdapter>): ApiAdapter {
    return new Proxy(answers as ApiAdapter, {
      get: (own, name: keyof ApiAdapter) => own[name] ?? (() => new Promise(() => undefined)),
    });
  }

  it("is for an owner only", () => {
    open(withDeletion({}), { ...activeWorkspace, role: "admin" } as Workspace);
    expect(screen.queryByRole("button", { name: "Delete…" })).toBeNull();
  });

  it("shows what goes, and needs the name of the workspace", async () => {
    const deleteWorkspace = vi.fn(async () => undefined);
    useUIStore.getState().setLastWorkspaceSlug("acme");
    open(withDeletion({ getWorkspaceDeletion: async () => deletion, deleteWorkspace }));

    fireEvent.click(screen.getByRole("button", { name: "Delete…" }));
    expect(await screen.findByText("3 projects")).toBeTruthy();
    expect(screen.getByText("4 other members")).toBeTruthy();
    expect(screen.getByText("Subscription")).toBeTruthy();
    const confirm = screen.getByRole<HTMLButtonElement>("button", { name: "Delete workspace" });
    expect(confirm.disabled).toBe(true);
    const field = screen.getByLabelText("Type Acme to confirm");
    fireEvent.change(field, { target: { value: "acme" } });
    expect(confirm.disabled).toBe(true);
    fireEvent.submit(field);
    expect(deleteWorkspace).not.toHaveBeenCalled();

    fireEvent.change(field, { target: { value: "Acme " } });
    fireEvent.click(confirm);

    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: "/", replace: true }));
    expect(deleteWorkspace).toHaveBeenCalledExactlyOnceWith("acme", "Acme");
    expect(useUIStore.getState().lastWorkspaceSlug).toBeNull();
  });

  it("stays open with the reason when the server does not delete it", async () => {
    navigate.mockClear();
    open(
      withDeletion({
        getWorkspaceDeletion: async () => ({ ...deletion, other_members: 0, subscribed: false }),
        deleteWorkspace: () => Promise.reject(new Error("the billing is busy")),
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Delete…" }));
    fireEvent.change(await screen.findByLabelText("Type Acme to confirm"), {
      target: { value: "Acme" },
    });
    expect(screen.queryByText("Subscription")).toBeNull();
    expect(screen.queryByText(/other member/)).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Delete workspace" }));

    expect(await screen.findByText("Couldn't delete the workspace")).toBeTruthy();
    expect(navigate).not.toHaveBeenCalled();
  });
});
