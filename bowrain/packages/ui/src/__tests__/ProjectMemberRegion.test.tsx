import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ProjectMemberManager } from "../components/ProjectMemberManager";
import { ApiProvider } from "../context/ApiContext";
import { apiErrorFromResponse } from "../errors/ApiError";
import type { ApiAdapter } from "../api/adapter";
import type { ProjectMembership, RoleTemplate, Workspace } from "../types/api";
import { editorSeats, plans } from "../stories/billing/billingFixtures";

const workspace: Workspace = {
  id: "ws-1",
  name: "Northsea",
  slug: "northsea",
  description: "",
  logo_url: "",
  type: "team",
  role: "owner",
};

const roles = [
  { id: "role-reviewer", name: "reviewer", display_name: "Reviewer" },
  {
    id: "role-admin",
    name: "project-admin",
    display_name: "Project Admin",
    permission_names: ["view", "manage_voice", "manage_terms"],
  },
] as RoleTemplate[];

function member(overrides: Partial<ProjectMembership> = {}): ProjectMembership {
  return {
    project_id: "p1",
    user_id: "u1",
    role_id: "role-reviewer",
    workspace_id: "ws-1",
    languages: [],
    created_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function renderManager(members: ProjectMembership[]) {
  const api = {
    listProjectMembers: vi.fn(async () => members),
    listRoleTemplates: vi.fn(async () => roles),
    updateProjectMember: vi.fn(async (_ws: string, _p: string, userId: string, patch: object) =>
      member({ user_id: userId, ...patch }),
    ),
    listMembers: vi.fn(async () => [
      { user_id: "u1", workspace_id: "ws-1", role: "member", user: { id: "u1", name: "Ada" } },
      { user_id: "u2", workspace_id: "ws-1", role: "member", user: { id: "u2", name: "Sam" } },
    ]),
    addProjectMember: vi.fn(async (_ws: string, _p: string, input: object) => member(input)),
    // u-2 is an editor already.
    billingGetEditors: vi.fn(async () => editorSeats(2, { paidSeats: 2 })),
    billingGetPlans: vi.fn(async () => plans),
  } as unknown as ApiAdapter & Record<string, ReturnType<typeof vi.fn>>;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      <ApiProvider adapter={api}>{children}</ApiProvider>
    </QueryClientProvider>
  );
  render(
    <ProjectMemberManager workspace={workspace} projectId="p1" projectLanguages={["fr", "de"]} />,
    { wrapper },
  );
  return api;
}

describe("ProjectMemberManager: the part of the content a member works on", () => {
  it("opens the member's region as axis rows and saves the edited map", async () => {
    const api = renderManager([member({ coordinates: { brand: "acme" } })]);
    await userEvent.click(await screen.findByTestId("project-member-edit-btn"));
    const editor = screen.getByTestId("project-member-coordinates");
    expect(within(editor).getByLabelText("brand")).toHaveValue("acme");

    await userEvent.type(within(editor).getByLabelText("New axis"), "channel");
    await userEvent.click(within(editor).getByRole("button", { name: /Add axis/ }));
    await userEvent.type(within(editor).getByLabelText("channel"), "support");
    await userEvent.click(screen.getByTestId("project-member-save-btn"));

    await waitFor(() =>
      expect(api.updateProjectMember).toHaveBeenCalledWith("northsea", "p1", "u1", {
        role_id: "role-reviewer",
        languages: undefined,
        coordinates: { brand: "acme", channel: "support" },
      }),
    );
  });

  it("refuses to save an axis without a value, and says which", async () => {
    const api = renderManager([member({ coordinates: { brand: "acme" } })]);
    await userEvent.click(await screen.findByTestId("project-member-edit-btn"));
    const editor = screen.getByTestId("project-member-coordinates");
    await userEvent.type(within(editor).getByLabelText("New axis"), "channel");
    await userEvent.click(within(editor).getByRole("button", { name: /Add axis/ }));
    await userEvent.click(screen.getByTestId("project-member-save-btn"));

    expect(screen.getByTestId("project-member-coordinates-error")).toHaveTextContent("channel");
    expect(within(editor).getByTestId("coordinate-value-required")).toHaveTextContent(
      "channel needs a value.",
    );
    expect(api.updateProjectMember).not.toHaveBeenCalled();
  });

  it("saves all of the content when the last axis is removed", async () => {
    const api = renderManager([member({ coordinates: { brand: "acme" } })]);
    await userEvent.click(await screen.findByTestId("project-member-edit-btn"));
    const editor = screen.getByTestId("project-member-coordinates");
    await userEvent.click(within(editor).getByRole("button", { name: "Remove brand" }));
    expect(within(editor).getByText("All of the content.")).toBeInTheDocument();
    await userEvent.click(screen.getByTestId("project-member-save-btn"));
    await waitFor(() =>
      expect(api.updateProjectMember).toHaveBeenCalledWith(
        "northsea",
        "p1",
        "u1",
        expect.objectContaining({ coordinates: undefined }),
      ),
    );
  });
});

describe("ProjectMemberManager: a change the server refuses", () => {
  it("shows the server's sentence and keeps the dialog open", async () => {
    const api = renderManager([member()]);
    const refusal = "cannot grant languages beyond your own: choose from nb";
    api.updateProjectMember.mockRejectedValueOnce(
      apiErrorFromResponse(403, JSON.stringify({ error: refusal })),
    );
    await userEvent.click(await screen.findByTestId("project-member-edit-btn"));
    await userEvent.click(screen.getByTestId("project-member-save-btn"));
    expect(await within(screen.getByRole("dialog")).findByRole("alert")).toHaveTextContent(
      "Cannot grant languages beyond your own: choose from nb",
    );
  });
});

describe("ProjectMemberManager: adding a person", () => {
  it("offers the workspace's members who are not on the project, by name", async () => {
    const api = renderManager([member({ user: { id: "u1", name: "Ada" } })]);
    expect(await screen.findByText("Ada")).toBeInTheDocument();
    await userEvent.click(screen.getByTestId("project-member-add-btn"));
    await waitFor(() => expect(api.listMembers).toHaveBeenCalledWith("northsea"));
    await userEvent.click(screen.getByRole("combobox", { name: "Person" }));
    expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual(["Sam"]);
    await userEvent.click(screen.getByRole("option", { name: "Sam" }));
    await userEvent.click(screen.getByTestId("project-member-role-select"));
    await userEvent.click(screen.getByRole("option", { name: "Reviewer" }));
    await userEvent.click(screen.getByTestId("project-member-save-btn"));
    await waitFor(() =>
      expect(api.addProjectMember).toHaveBeenCalledWith(
        "northsea",
        "p1",
        expect.objectContaining({ user_id: "u2", role_id: "role-reviewer" }),
      ),
    );
  });
});

describe("ProjectMemberManager: a role that takes an editor seat", () => {
  const roleTexts = async () => {
    await userEvent.click(screen.getByTestId("project-member-role-select"));
    return screen.getAllByRole("option").map((o) => o.textContent);
  };

  it("has its price before the choice, and reads the seats again after it", async () => {
    const api = renderManager([member({ user: { id: "u1", name: "Ada" } })]);
    await userEvent.click(await screen.findByTestId("project-member-edit-btn"));
    await waitFor(() => expect(api.billingGetPlans).toHaveBeenCalled());
    expect(await roleTexts()).toEqual([
      "Reviewer",
      "Project AdminTakes an editor seat, $20 a month plus VAT",
    ]);
    await userEvent.click(screen.getByRole("option", { name: /^Project Admin/ }));
    expect(screen.getByTestId("project-member-role-select")).toHaveTextContent(/^Project Admin$/);
    expect(screen.getByTestId("seat-note")).toHaveTextContent("$20 a month plus VAT");
    await userEvent.click(screen.getByTestId("project-member-save-btn"));
    await waitFor(() => expect(api.billingGetEditors).toHaveBeenCalledTimes(2));
  });

  it("costs nothing for a person who is an editor already", async () => {
    const api = renderManager([member({ user_id: "u-2", user: { id: "u-2", name: "Tove Lund" } })]);
    await userEvent.click(await screen.findByTestId("project-member-edit-btn"));
    await waitFor(() => expect(api.billingGetPlans).toHaveBeenCalled());
    expect(await roleTexts()).toEqual(["Reviewer", "Project Admin"]);
  });
});
