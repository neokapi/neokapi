import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { WorkspaceMembers } from "../components/WorkspaceMembers";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import { TooltipProvider } from "@neokapi/ui-primitives";
import type { ApiAdapter } from "../api/adapter";
import { apiErrorFromResponse } from "../errors";
import type { Membership, Workspace } from "../types/api";
import { editorSeats, plans } from "../stories/billing/billingFixtures";

const members: Membership[] = [
  { user_id: "u1", workspace_id: "w", role: "owner", user: { id: "u1", name: "Ada Lovelace" } },
  { user_id: "u2", workspace_id: "w", role: "member", user: { id: "u2", name: "Sam Okafor" } },
];

const onHandedOver = vi.fn();

function renderMembers(role: Workspace["role"], over: Partial<ApiAdapter> = {}) {
  const workspace = { id: "w", slug: "northsea", name: "Northsea", role } as Workspace;
  const api = {
    listMembers: vi.fn(async () => members),
    updateMemberRole: vi.fn(async () => undefined),
    removeMember: vi.fn(async () => undefined),
    handOverWorkspace: vi.fn(async (_: string, to: string) => ({
      owner: to,
      former_owner_role: "member" as const,
    })),
    billingGetEditors: vi.fn(async () => editorSeats(1, { paidSeats: 1 })),
    billingGetPlans: vi.fn(async () => plans),
    getWorkspacePermissions: vi.fn(async () => ({
      permissions: [],
      languages: [],
      suggests_voices: false,
    })),
    ...over,
  };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      <ApiProvider adapter={api as unknown as ApiAdapter}>
        <WorkspaceProvider initialWorkspace={workspace}>
          <TooltipProvider>{children}</TooltipProvider>
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>
  );
  onHandedOver.mockReset();
  render(<WorkspaceMembers workspace={workspace} onHandedOver={onHandedOver} />, { wrapper });
  return api;
}

const row = async (name: string) => (await screen.findByText(name)).closest("li")!;

describe("WorkspaceMembers", () => {
  it("names each person and their role to a member, with nothing to change", async () => {
    renderMembers("member");
    expect(await row("Ada Lovelace")).toHaveTextContent("Owner");
    expect(await row("Sam Okafor")).toHaveTextContent("Member");
    expect(screen.queryByRole("combobox")).toBeNull();
    expect(screen.queryByRole("button", { name: /Remove/ })).toBeNull();
  });

  it("lets an admin change everybody but an owner, and make nobody one", async () => {
    const api = renderMembers("admin");
    expect(within(await row("Ada Lovelace")).queryByRole("combobox")).toBeNull();
    await userEvent.click(screen.getByRole("combobox", { name: "Role of Sam Okafor" }));
    expect(screen.queryByRole("option", { name: "Owner" })).toBeNull();
    await userEvent.click(screen.getByRole("option", { name: "Viewer" }));
    await waitFor(() =>
      expect(api.updateMemberRole).toHaveBeenCalledWith("northsea", "u2", "viewer"),
    );
    expect(api.listMembers).toHaveBeenCalledTimes(2);
  });

  it("shows the price of a role that takes an editor seat", async () => {
    const api = renderMembers("owner");
    await row("Sam Okafor");
    await waitFor(() => expect(api.billingGetPlans).toHaveBeenCalled());
    const role = screen.getByRole("combobox", { name: "Role of Sam Okafor" });
    expect(role).toHaveTextContent(/^Member$/);
    await userEvent.click(role);
    const price = "Takes an editor seat, $20 a month plus VAT";
    expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
      `Owner${price}`,
      `Admin${price}`,
      "Member",
      "Viewer",
    ]);
  });

  it("keeps the only owner", async () => {
    renderMembers("owner");
    await row("Ada Lovelace");
    expect(screen.queryByRole("button", { name: "Remove Ada Lovelace" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Role of Ada Lovelace" })).toBeNull();
  });

  it("changes roles in a workspace with too many editors, and reads its state again", async () => {
    const api = renderMembers("owner", {
      billingGetEditors: vi.fn(async () => editorSeats(2)),
      getWorkspacePermissions: vi.fn(async () => ({
        permissions: [],
        languages: [],
        suggests_voices: false,
        read_only: { reason: "too_many_editors" as const, message: "", editors: 2, seats: 1 },
      })),
    });
    await row("Sam Okafor");
    await waitFor(() => expect(api.getWorkspacePermissions).toHaveBeenCalledOnce());
    await userEvent.click(screen.getByRole("combobox", { name: "Role of Sam Okafor" }));
    await userEvent.click(screen.getByRole("option", { name: /^Viewer/ }));
    await waitFor(() => expect(api.getWorkspacePermissions).toHaveBeenCalledTimes(2));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  describe("in a read-only workspace, where a role cannot be changed", () => {
    const readOnly = {
      billingGetEditors: vi.fn(async () => editorSeats(1)),
      getWorkspacePermissions: vi.fn(async () => ({
        permissions: [],
        languages: [],
        suggests_voices: false,
        read_only: { reason: "trial_ended" as const, message: "" },
      })),
    };
    const chooseOwner = async (api: ReturnType<typeof renderMembers>) => {
      await row("Sam Okafor");
      await waitFor(() => expect(api.getWorkspacePermissions).toHaveBeenCalled());
      await userEvent.click(screen.getByRole("combobox", { name: "Role of Sam Okafor" }));
      const owner = screen.getByRole("option", { name: /^Owner/ });
      expect(owner).toHaveTextContent("OwnerHands over the workspace");
      expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
        "OwnerHands over the workspace",
        "Member",
      ]);
      await userEvent.click(owner);
      return screen.findByRole("dialog");
    };

    it("shows both roles before it hands over the workspace", async () => {
      const api = renderMembers("owner", readOnly);
      const dialog = await chooseOwner(api);

      expect(dialog).toHaveTextContent("Hand over the workspace to Sam Okafor?");
      expect([...dialog.querySelectorAll("dl > div")].map((line) => line.textContent)).toEqual([
        "Sam OkaforOwnerManages the members and the plan, and changes the voice and the terms.",
        "YouMemberIn a project where you are an admin or an editor, you become a developer.",
      ]);
      expect(dialog).toHaveTextContent("Only Sam Okafor can make you the owner again.");
      expect(api.handOverWorkspace).not.toHaveBeenCalled();

      await userEvent.click(within(dialog).getByRole("button", { name: "Hand over" }));
      await waitFor(() => expect(api.handOverWorkspace).toHaveBeenCalledWith("northsea", "u2"));
      await waitFor(() => expect(onHandedOver).toHaveBeenCalledWith("member"));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(api.updateMemberRole).not.toHaveBeenCalled();
      expect(api.listMembers).toHaveBeenCalledTimes(2);
    });

    it("changes nothing when the owner cancels", async () => {
      const api = renderMembers("owner", readOnly);
      const dialog = await chooseOwner(api);
      await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(api.handOverWorkspace).not.toHaveBeenCalled();
      expect(await row("Sam Okafor")).toHaveTextContent("Member");
    });

    it("shows why the server rejected it", async () => {
      const api = renderMembers("owner", {
        ...readOnly,
        handOverWorkspace: vi.fn(async () => {
          throw apiErrorFromResponse(
            409,
            '{"error":"already_owner","message":"This member is already an owner of the workspace."}',
          );
        }),
      });
      const dialog = await chooseOwner(api);
      await userEvent.click(within(dialog).getByRole("button", { name: "Hand over" }));
      expect(
        await screen.findByText("This member is already an owner of the workspace."),
      ).toBeInTheDocument();
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(onHandedOver).not.toHaveBeenCalled();
    });

    it("lets an admin remove a person and change no role", async () => {
      renderMembers("admin", readOnly);
      const sam = await row("Sam Okafor");
      await waitFor(() => expect(within(sam).queryByRole("combobox")).toBeNull());
      expect(sam).toHaveTextContent("Member");
      expect(within(sam).getByRole("button", { name: "Remove Sam Okafor" })).toBeInTheDocument();
    });
  });

  it("makes a second owner on Team, with their seat", async () => {
    const api = renderMembers("owner", {
      billingGetEditors: vi.fn(async () => editorSeats(1, { paidSeats: 2 })),
    });
    await row("Sam Okafor");
    await userEvent.click(screen.getByRole("combobox", { name: "Role of Sam Okafor" }));
    await userEvent.click(screen.getByRole("option", { name: /^Owner/ }));
    await waitFor(() =>
      expect(api.updateMemberRole).toHaveBeenCalledWith("northsea", "u2", "owner"),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(api.handOverWorkspace).not.toHaveBeenCalled();
  });

  it("calls an account without a name an unnamed member, and never shows its id", async () => {
    const nameless: Membership = {
      user_id: "x7Qp2LmA",
      workspace_id: "w",
      role: "member",
      joined_at: "2026-11-14T09:00:00Z",
      user: { id: "x7Qp2LmA", name: "" },
    };
    renderMembers("owner", { listMembers: vi.fn(async () => [...members, nameless]) });
    expect(await screen.findByText(/^Unnamed member, joined .*2026$/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /^Remove Unnamed member, joined/ }));
    expect(screen.getByRole("dialog")).toHaveTextContent(/Unnamed member, joined .*2026/);
    expect(document.body).not.toHaveTextContent("x7Qp2LmA");
  });

  it("asks before it removes a person", async () => {
    const api = renderMembers("owner");
    await row("Sam Okafor");
    await userEvent.click(screen.getByRole("button", { name: "Remove Sam Okafor" }));
    expect(api.removeMember).not.toHaveBeenCalled();
    await userEvent.click(
      within(screen.getByRole("dialog")).getByRole("button", { name: "Remove" }),
    );
    await waitFor(() => expect(api.removeMember).toHaveBeenCalledWith("northsea", "u2"));
  });

  it("says so when the server refuses the change", async () => {
    renderMembers("owner", {
      removeMember: vi.fn(async () => {
        throw new Error("not allowed");
      }),
    });
    await row("Sam Okafor");
    await userEvent.click(screen.getByRole("button", { name: "Remove Sam Okafor" }));
    await userEvent.click(
      within(screen.getByRole("dialog")).getByRole("button", { name: "Remove" }),
    );
    expect(await screen.findByText("Couldn't change the member")).toBeInTheDocument();
  });
});
