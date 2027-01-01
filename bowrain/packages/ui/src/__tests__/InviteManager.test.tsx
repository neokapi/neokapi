import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiProvider } from "../context/ApiContext";
import { InviteManager } from "../components/InviteManager";
import type { ApiAdapter } from "../api/adapter";
import type { Workspace } from "../types/api";
import { ApiError } from "../errors";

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

describe("a plan without room for more people", () => {
  const sentence = "Pro is for one person. More people can join after the owner changes the plan.";
  const body = {
    error: sentence,
    message: sentence,
    code: "member_limit",
    plan: "Pro",
    max_members: 1,
    members: 1,
  };

  async function invite(onOpenBilling?: () => void) {
    const adapter = {
      listInvites: vi.fn(async () => []),
      createInvite: vi.fn(async () => {
        throw new ApiError({
          message: sentence,
          status: 409,
          body,
          bodyText: JSON.stringify(body),
        });
      }),
    } as unknown as ApiAdapter;
    render(
      <ApiProvider adapter={adapter}>
        <InviteManager workspace={workspace} onOpenBilling={onOpenBilling} />
      </ApiProvider>,
    );
    await userEvent.click(await screen.findByTestId("invite-open-dialog-btn"));
    await userEvent.type(screen.getByTestId("invite-email-input"), "mika@acme.example");
    await userEvent.click(screen.getByTestId("invite-submit-btn"));
    const dialog = within(screen.getByRole("dialog"));
    expect(await dialog.findByRole("alert")).toHaveTextContent(
      "Pro is for one person · The owner can change the plan under Settings, Billing.",
    );
  }

  it("leads the owner to Billing", async () => {
    const onOpenBilling = vi.fn();
    await invite(onOpenBilling);
    await userEvent.click(screen.getByRole("button", { name: "Open Billing" }));
    expect(onOpenBilling).toHaveBeenCalledOnce();
  });

  it("has no button for a person who cannot change the plan", async () => {
    await invite();
    expect(screen.queryByRole("button", { name: "Open Billing" })).not.toBeInTheDocument();
  });
});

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
