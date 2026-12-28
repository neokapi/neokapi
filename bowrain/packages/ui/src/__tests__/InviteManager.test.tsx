import { describe, it, expect, vi } from "vite-plus/test";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { EditorSeats } from "@neokapi/bowrain-client";
import { ApiProvider } from "../context/ApiContext";
import { InviteManager } from "../components/InviteManager";
import type { ApiAdapter } from "../api/adapter";
import type { Workspace } from "../types/api";
import { editorSeats, plans } from "../stories/billing/billingFixtures";

const workspace = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;

async function openDialog(sendsEmail?: boolean, seats?: EditorSeats, onOpenBilling?: () => void) {
  const adapter = {
    listInvites: vi.fn(async () => []),
    billingGetEditors: vi.fn(async () => {
      if (!seats) throw new Error("this server has no billing");
      return seats;
    }),
    billingGetPlans: vi.fn(async () => plans),
  } as unknown as ApiAdapter;
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <ApiProvider adapter={adapter}>
        <InviteManager
          workspace={workspace}
          sendsEmail={sendsEmail}
          onOpenBilling={onOpenBilling}
        />
      </ApiProvider>
    </QueryClientProvider>,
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
});

describe("the price of an invitation", () => {
  const options = async () => {
    await userEvent.click(screen.getByRole("combobox"));
    return screen.getAllByRole("option").map((o) => o.textContent);
  };

  it.each<[string, EditorSeats, string]>([
    [
      "in a trial",
      editorSeats(1, { trial: true }),
      "Takes an editor seat, $20 a month plus VAT after the trial",
    ],
    [
      "when all seats are taken",
      editorSeats(2, { paidSeats: 2 }),
      "Takes an editor seat, $20 a month plus VAT",
    ],
    [
      "when a paid seat is free",
      editorSeats(1, { paidSeats: 3 }),
      "Takes an editor seat. 2 of 3 are free",
    ],
    [
      "when fewer seats are planned, and one of them is free",
      editorSeats(1, { paidSeats: 4, plannedSeats: 2 }),
      "Takes an editor seat. 1 of 2 are free",
    ],
    [
      "when fewer seats are planned, and all of them are taken",
      editorSeats(2, { paidSeats: 4, plannedSeats: 2 }),
      "Not possible while a change to 2 seats is planned",
    ],
    [
      "on Free",
      editorSeats(1, { limit: 1 }),
      "Needs the Team plan, $20 a month for each editor plus VAT",
    ],
  ])("is on the role that takes a seat, %s", async (_, seats, price) => {
    await openDialog(true, seats);
    expect(await options()).toEqual(["Member", `Admin${price}`, "Viewer"]);
    await userEvent.click(screen.getByRole("option", { name: /^Admin/ }));
    expect(screen.getByRole("combobox")).toHaveTextContent(/^Admin$/);
    expect(screen.getByTestId("seat-note")).toHaveTextContent(price);
  });

  it("offers the Billing page to the owner when no seat is free", async () => {
    const onOpenBilling = vi.fn();
    await openDialog(true, editorSeats(1, { paidSeats: 1 }), onOpenBilling);
    await options();
    await userEvent.click(screen.getByRole("option", { name: /^Admin/ }));
    await userEvent.click(await screen.findByRole("button", { name: "Open Billing" }));
    expect(onOpenBilling).toHaveBeenCalledOnce();
  });

  it("sends an admin to the owner when no seat is free", async () => {
    await openDialog(true, editorSeats(1, { paidSeats: 1 }));
    await options();
    await userEvent.click(screen.getByRole("option", { name: /^Admin/ }));
    expect(await screen.findByTestId("seat-note")).toHaveTextContent("The workspace owner adds it");
  });

  it("leads to the undo of a planned change", async () => {
    const seats = editorSeats(2, { paidSeats: 4, plannedSeats: 2 });
    const onOpenBilling = vi.fn();
    await openDialog(true, seats, onOpenBilling);
    await options();
    await userEvent.click(screen.getByRole("option", { name: /^Admin/ }));
    await userEvent.click(await screen.findByRole("button", { name: "Open Billing" }));
    expect(onOpenBilling).toHaveBeenCalledOnce();
    cleanup();

    await openDialog(true, seats);
    await options();
    await userEvent.click(screen.getByRole("option", { name: /^Admin/ }));
    expect(await screen.findByTestId("seat-note")).toHaveTextContent(
      "The workspace owner can undo that change under Billing.",
    );
  });

  it("is not shown on a server without billing", async () => {
    await openDialog(true);
    expect(await options()).toEqual(["Member", "Admin", "Viewer"]);
    await userEvent.click(screen.getByRole("option", { name: /^Admin/ }));
    expect(screen.queryByTestId("seat-note")).toBeNull();
  });
});
