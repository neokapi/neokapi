import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiProvider } from "../context/ApiContext";
import { InviteManager } from "../components/InviteManager";
import type { ApiAdapter } from "../api/adapter";
import type { Workspace } from "../types/api";

const workspace = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;

async function openDialog(sendsEmail?: boolean) {
  const adapter = {
    listInvites: vi.fn(async () => []),
  } as unknown as ApiAdapter;
  render(
    <ApiProvider adapter={adapter}>
      <InviteManager workspace={workspace} sendsEmail={sendsEmail} />
    </ApiProvider>,
  );
  await userEvent.click(await screen.findByTestId("invite-open-dialog-btn"));
}

describe("the invitation dialog", () => {
  it("sends the invitation on a server that sends emails", async () => {
    await openDialog(true);
    expect(screen.getByRole("button", { name: "Send invitation" })).toBeInTheDocument();
    expect(screen.queryByText(/sends no emails/)).not.toBeInTheDocument();
  });

  it("makes a link to copy on a server that sends none", async () => {
    await openDialog(false);
    expect(screen.getByRole("button", { name: "Create link" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Send invitation" })).not.toBeInTheDocument();
    expect(screen.getByText(/Copy the link from the list/)).toBeInTheDocument();
  });

  it("has the roles by name, and shows the one that was selected", async () => {
    await openDialog(true);
    await userEvent.click(screen.getByRole("combobox"));
    expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
      "Member",
      "Admin",
      "Viewer",
    ]);
    await userEvent.click(screen.getByRole("option", { name: "Admin" }));
    expect(screen.getByRole("combobox")).toHaveTextContent(/^Admin$/);
  });
});
