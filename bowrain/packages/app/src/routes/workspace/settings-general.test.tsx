// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiProvider,
  AuthProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type Workspace,
} from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../../platform";
import { WorkspaceGeneralRoute } from "./settings-general";

const activeWorkspace = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => vi.fn(),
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

function open(api: ApiAdapter) {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <PlatformProvider platform={webPlatform()}>
        <ApiProvider adapter={api}>
          <AuthProvider>
            <WorkspaceProvider initialWorkspace={activeWorkspace}>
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
