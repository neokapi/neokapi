// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiProvider,
  AuthProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type Workspace,
} from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../../platform";
import { WorkspacePeopleRoute } from "./settings-people";

const activeWorkspace = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;
const other = { id: "w2", slug: "other", name: "Other", role: "owner" } as Workspace;
const invalidate = vi.fn(async () => undefined);

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => vi.fn(),
  useRouter: () => ({ invalidate }),
  useParams: () => ({ workspace: "acme" }),
  useSearch: () => ({}),
  useRouteContext: () => ({ activeWorkspace, sendsEmail: true }),
}));

/** An API with these replies, which leaves every other request open. */
function replies(known: Partial<ApiAdapter>): ApiAdapter {
  return new Proxy(known as ApiAdapter, {
    get: (api, name) => Reflect.get(api, name) ?? (() => new Promise(() => undefined)),
  });
}

describe("the people of a workspace", () => {
  it("loads the pages again with the role that the former owner has now", async () => {
    const queryClient = new QueryClient();
    queryClient.setQueryData(["workspaces"], [activeWorkspace, other]);
    const api = replies({
      listMembers: async () => [
        { user_id: "u1", workspace_id: "w1", role: "owner", user: { id: "u1", name: "Ada" } },
        { user_id: "u2", workspace_id: "w1", role: "member", user: { id: "u2", name: "Sam" } },
      ],
      billingGetEditors: async () => ({
        editors: [{ userId: "u1", name: "Ada", role: "owner", projects: [] }],
        trial: false,
        roles: ["owner", "admin"],
      }),
      getWorkspacePermissions: async () => ({
        permissions: [],
        languages: [],
        suggests_voices: false,
        read_only: { reason: "trial_ended", message: "" },
      }),
      billingGetPlans: () => Promise.reject(new Error("no plans")),
      handOverWorkspace: async (_, owner) => ({ owner, former_owner_role: "member" }),
    });
    render(
      <QueryClientProvider client={queryClient}>
        <PlatformProvider platform={webPlatform()}>
          <ApiProvider adapter={api}>
            <AuthProvider>
              <WorkspaceProvider initialWorkspace={activeWorkspace}>
                <WorkspacePeopleRoute />
              </WorkspaceProvider>
            </AuthProvider>
          </ApiProvider>
        </PlatformProvider>
      </QueryClientProvider>,
    );

    await userEvent.click(await screen.findByRole("combobox", { name: "Role of Sam" }));
    await userEvent.click(
      await screen.findByRole("option", { name: /^Owner.*Hands over the workspace/ }),
    );
    await userEvent.click(
      within(await screen.findByRole("dialog")).getByRole("button", { name: "Hand over" }),
    );

    await waitFor(() => expect(invalidate).toHaveBeenCalled());
    expect(queryClient.getQueryData(["workspaces"])).toEqual([
      { ...activeWorkspace, role: "member" },
      other,
    ]);
  });
});
