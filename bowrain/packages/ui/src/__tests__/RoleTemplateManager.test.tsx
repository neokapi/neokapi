import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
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
      <QueryClientProvider client={new QueryClient()}>
        <ApiProvider adapter={api}>
          <RoleTemplateManager title="Roles" workspace={workspace} />
        </ApiProvider>
      </QueryClientProvider>,
    );
    await userEvent.click(await screen.findByTestId("role-delete-btn"));
    const notice = await screen.findByRole("alert");
    expect(notice).toHaveTextContent("Couldn't delete the role");
    expect(notice).toHaveTextContent("This role is still in use by 2 project memberships");
    expect(screen.getByText("Terms keeper")).toBeInTheDocument();
  });

  it("lists the roles in the order of the server after a role is saved", async () => {
    const reviewer = { id: "r2", name: "reviewer", display_name: "Reviewer" };
    let stored = [
      ...roles,
      { ...reviewer, description: "", permission_names: ["review"] },
    ] as RoleTemplate[];
    const api = {
      listRoleTemplates: vi.fn(async () => stored),
      updateRoleTemplate: vi.fn(async () => {
        stored = [{ ...stored[1], display_name: "Approver" }, stored[0]];
        return reviewer;
      }),
    } as unknown as ApiAdapter;
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ApiProvider adapter={api}>
          <RoleTemplateManager title="Roles" workspace={workspace} />
        </ApiProvider>
      </QueryClientProvider>,
    );
    const names = () =>
      screen
        .getAllByRole("row")
        .slice(1)
        .map((row) => within(row).getAllByRole("cell")[0].textContent);
    await screen.findByText("Reviewer");
    expect(names()).toEqual(["Terms keeper", "Reviewer"]);
    await userEvent.click(screen.getAllByTestId("role-edit-btn")[1]);
    await userEvent.click(screen.getByRole("button", { name: /save|update/i }));
    await screen.findByText("Approver");
    expect(names()).toEqual(["Approver", "Terms keeper"]);
  });
});
