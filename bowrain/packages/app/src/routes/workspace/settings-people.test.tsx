// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiError,
  ApiProvider,
  AuthProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type Workspace,
} from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../../platform";
import { WorkspacePeopleRoute } from "./settings-people";

let role: Workspace["role"] = "owner";
const activeWorkspace = {
  id: "w1",
  slug: "acme",
  name: "Acme",
  get role() {
    return role;
  },
} as Workspace;
const other = { id: "w2", slug: "other", name: "Other", role: "owner" } as Workspace;
const invalidate = vi.fn(async () => undefined);
const navigate = vi.fn();

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => navigate,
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

/** The page of the people, with an API that has these replies. */
function showPeople(api: ApiAdapter, queryClient = new QueryClient()) {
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
}

beforeEach(() => {
  role = "owner";
  navigate.mockClear();
});

describe("an invitation to a workspace whose plan is full", () => {
  async function invite() {
    const sentence = "Pro is for one person.";
    const body = { error: sentence, code: "member_limit", plan: "Pro", max_members: 1, members: 1 };
    showPeople(
      replies({
        listMembers: async () => [],
        listInvites: async () => [],
        createInvite: () =>
          Promise.reject(
            new ApiError({ message: sentence, status: 409, body, bodyText: JSON.stringify(body) }),
          ),
        getWorkspacePermissions: async () => ({
          permissions: [],
          languages: [],
          suggests_voices: false,
        }),
      }),
    );
    const open = await screen.findByTestId("invite-open-dialog-btn");
    await waitFor(() => expect(open).toBeEnabled());
    await userEvent.click(open);
    await userEvent.type(screen.getByTestId("invite-email-input"), "mika@acme.example");
    await userEvent.click(screen.getByTestId("invite-submit-btn"));
    expect(await within(screen.getByRole("dialog")).findByRole("alert")).toHaveTextContent(
      "Pro is for one person",
    );
  }

  it("leads the owner to Billing", async () => {
    await invite();
    await userEvent.click(screen.getByRole("button", { name: "Open Billing" }));
    expect(navigate).toHaveBeenCalledWith({
      to: "/$workspace/settings/billing",
      params: { workspace: "acme" },
    });
  });

  it("has no way to Billing for an admin, who cannot change the plan", async () => {
    role = "admin";
    await invite();
    expect(screen.queryByRole("button", { name: "Open Billing" })).toBeNull();
  });
});

describe("the people of a workspace", () => {
  it("loads the pages again with the role that the former owner has now", async () => {
    const queryClient = new QueryClient();
    queryClient.setQueryData(["workspaces"], [activeWorkspace, other]);
    const api = replies({
      listMembers: async () => [
        { user_id: "u1", workspace_id: "w1", role: "owner", user: { id: "u1", name: "Ada" } },
        { user_id: "u2", workspace_id: "w1", role: "member", user: { id: "u2", name: "Sam" } },
      ],
      getWorkspacePermissions: async () => ({
        permissions: [],
        languages: [],
        suggests_voices: false,
        read_only: { reason: "trial_ended", message: "" },
      }),
      billingGetPlans: () => Promise.reject(new Error("no plans")),
      handOverWorkspace: async (_, owner) => ({ owner, former_owner_role: "member" }),
    });
    showPeople(api, queryClient);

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
