import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { RoleTemplateManager } from "../components/RoleTemplateManager";
import { ApiProvider } from "../context/ApiContext";
import { apiErrorFromResponse } from "../errors/ApiError";
import type { ApiAdapter } from "../api/adapter";
import type { RoleTemplate, Workspace } from "../types/api";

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
  { id: "r1", name: "terms", display_name: "Terms keeper", permission_names: ["manage_terms"] },
] as RoleTemplate[];

describe("RoleTemplateManager", () => {
  it("keeps a role that is in use and shows who has it", async () => {
    const refusal =
      "this role is still in use by 2 project memberships: give them another role before you delete it";
    const api = {
      listRoleTemplates: vi.fn(async () => roles),
      deleteRoleTemplate: vi.fn(async () => {
        throw apiErrorFromResponse(409, JSON.stringify({ error: refusal, code: "role_in_use" }));
      }),
    } as unknown as ApiAdapter;
    render(
      <ApiProvider adapter={api}>
        <RoleTemplateManager title="Roles" workspace={workspace} />
      </ApiProvider>,
    );
    await userEvent.click(await screen.findByTestId("role-delete-btn"));
    const notice = await screen.findByRole("alert");
    expect(notice).toHaveTextContent("Couldn't delete the role");
    expect(notice).toHaveTextContent("This role is still in use by 2 project memberships");
    expect(screen.getByText("Terms keeper")).toBeInTheDocument();
  });
});
