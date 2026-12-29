import { ApiError, ApiProvider, type AccountDeletion, type ApiAdapter } from "@neokapi/ui";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { BowrainApp } from "../BowrainApp";
import type { PlatformAdapter } from "../platform";
import { sampleApi } from "../stories/sample-workspace";
import { useUIStore } from "../stores/ui-store";
import { DeleteAccountPage } from "./DeleteAccountPage";

const own = {
  id: "w-1",
  slug: "dana",
  name: "Dana",
  fate: "deleted",
  other_members: 0,
  subscribed: true,
  api_token: true,
} as const;
const acme = { ...own, id: "w-2", slug: "acme", name: "Acme", fate: "left", other_members: 4 };
const fernwell = { ...own, id: "w-3", slug: "fernwell", name: "Fernwell", fate: "blocks" };

const deletion = (...workspaces: object[]): AccountDeletion => ({
  email: "dana@example.com",
  workspaces: workspaces as AccountDeletion["workspaces"],
  sign_in_stays: false,
});

function page(api: Partial<ApiAdapter>, problem?: string) {
  const leave = vi.fn();
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <ApiProvider adapter={api as ApiAdapter}>
        <DeleteAccountPage problem={problem} onCancel={vi.fn()} leave={leave} />
      </ApiProvider>
    </QueryClientProvider>,
  );
  return leave;
}

function app(path: string, api: Partial<ApiAdapter> = {}, platform?: PlatformAdapter) {
  const history = createMemoryHistory({ initialEntries: [path] });
  render(<BowrainApp api={sampleApi(api)} history={history} platform={platform} />);
  return history;
}

const button = () => screen.findByRole("button", { name: "Delete account" });

describe("the page that deletes an account", () => {
  it("shows what goes and what stays, and goes on to the sign-in", async () => {
    const deleteAccount = vi.fn(async () => ({ sign_in_url: "https://id.example.com/auth" }));
    const leave = page({ getAccountDeletion: async () => deletion(own, acme), deleteAccount });

    expect(await screen.findByText("Dana")).toBeInTheDocument();
    expect(screen.getByText("Subscription of Dana")).toBeInTheDocument();
    expect(screen.getByText("Ends today. The rest of the month is not paid back.")).toBeVisible();
    expect(screen.getByText("Acme")).toBeInTheDocument();
    expect(screen.getByText("Your API tokens in Acme")).toBeInTheDocument();
    expect(screen.queryByText("Subscription of Acme")).toBeNull();
    expect(screen.queryByText("Your sign-in")).toBeNull();

    const field = screen.getByLabelText("Type dana@example.com to confirm");
    await userEvent.type(field, "dana@example.co");
    expect(await button()).toBeDisabled();
    await userEvent.clear(field);
    await userEvent.type(field, " Dana@Example.com ");
    await userEvent.click(await button());

    await waitFor(() =>
      expect(leave).toHaveBeenCalledExactlyOnceWith("https://id.example.com/auth"),
    );
    expect(deleteAccount).toHaveBeenCalledExactlyOnceWith("dana@example.com", ["w-1"]);
    expect(await button()).toBeDisabled();

    // Back from the sign-in without confirming.
    fireEvent(window, Object.assign(new Event("pageshow"), { persisted: true }));
    await waitFor(async () => expect(await button()).toBeEnabled());
  });

  it("has a link to hand over or delete each workspace that other people use", async () => {
    page({ getAccountDeletion: async () => deletion(fernwell, own) });

    const row = (await screen.findByText("Fernwell")).closest("li")!;
    expect(within(row).getByRole("link", { name: "Hand over" })).toHaveAttribute(
      "href",
      "/fernwell/settings/people",
    );
    expect(within(row).getByRole("link", { name: "Delete…" })).toHaveAttribute(
      "href",
      "/fernwell/settings",
    );
    expect(screen.queryByText("Dana")).toBeNull();
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete account" })).toBeNull();
  });

  it("has a link to the sign-in that Bowrain can't delete", async () => {
    page({
      getAccountDeletion: async () => ({
        ...deletion(),
        sign_in_stays: true,
        account_url: "https://id.example.com/account",
      }),
    });
    expect(await screen.findByRole("link", { name: "Open your sign-in" })).toHaveAttribute(
      "href",
      "https://id.example.com/account",
    );
  });

  it.each([
    ["not_confirmed", "Nothing is deleted. Sign in to confirm."],
    ["another_person", "Nothing is deleted. Sign in as dana@example.com."],
    ["workspaces_changed", "Your workspaces changed. Read the list again."],
    ["failed", "The deletion did not finish. Try again."],
  ])("explains why the account is still there: %s", async (problem, text) => {
    page({ getAccountDeletion: async () => deletion() }, problem);
    expect(await screen.findByText(text)).toBeInTheDocument();
  });

  it("reads the list again when the workspaces have changed", async () => {
    const getAccountDeletion = vi
      .fn<ApiAdapter["getAccountDeletion"]>()
      .mockResolvedValueOnce(deletion(own))
      .mockResolvedValue(deletion(fernwell));
    const leave = page({
      getAccountDeletion,
      deleteAccount: () =>
        Promise.reject(new ApiError({ message: "changed", status: 409, bodyText: "" })),
    });
    await userEvent.type(await screen.findByRole("textbox"), "dana@example.com");
    await userEvent.click(await button());

    expect(await screen.findByText("Fernwell")).toBeInTheDocument();
    expect(screen.getByText("Your workspaces changed. Read the list again.")).toBeVisible();
    expect(leave).not.toHaveBeenCalled();
  });

  it("shows the error of the server, and lets the person try again", async () => {
    const deleteAccount = vi
      .fn<ApiAdapter["deleteAccount"]>()
      .mockRejectedValueOnce(new Error("no connection"))
      .mockResolvedValue({ sign_in_url: "https://id.example.com/auth" });
    const leave = page({ getAccountDeletion: async () => deletion(), deleteAccount }, "failed");
    await userEvent.type(await screen.findByRole("textbox"), "dana@example.com");
    await userEvent.click(await button());

    expect(await screen.findByText("Couldn't delete your account")).toBeInTheDocument();
    expect(screen.queryByText("The deletion did not finish. Try again.")).toBeNull();
    await userEvent.click(await button());
    await waitFor(() => expect(leave).toHaveBeenCalledTimes(1));
  });
});

describe("the way to the page", () => {
  beforeEach(() => useUIStore.getState().setLastWorkspaceSlug("acme"));
  afterEach(() => vi.restoreAllMocks());

  it("is at the end of the account page", async () => {
    const history = app("/acme/user-settings");
    await userEvent.click(await screen.findByRole("button", { name: "Delete…" }));
    await waitFor(() => expect(history.location.pathname).toBe("/account/delete"));
    expect(await screen.findByText("Delete your account?")).toBeInTheDocument();
  });

  it("opens the browser from the desktop app", async () => {
    const openExternal = vi.fn();
    const history = app(
      "/acme/user-settings",
      {},
      {
        kind: "desktop",
        openExternal,
        webBaseUrl: async () => "https://app.example.com/",
      },
    );
    await userEvent.click(await screen.findByRole("button", { name: "Delete…" }));
    await waitFor(() =>
      expect(openExternal).toHaveBeenCalledExactlyOnceWith(
        "https://app.example.com/account/delete",
      ),
    );
    expect(history.location.pathname).toBe("/acme/user-settings");
  });

  it("is on the start page of a person without a workspace", async () => {
    const history = app("/", { listWorkspaces: async () => [] });
    await userEvent.click(await button());
    await waitFor(() => expect(history.location.pathname).toBe("/account/delete"));
  });

  it("ends on a page that needs no session", async () => {
    const getCurrentUser = vi.fn(async () => null);
    app("/account/deleted", { getCurrentUser });
    expect(await screen.findByText("Your account is deleted")).toBeInTheDocument();
    expect(getCurrentUser).not.toHaveBeenCalled();
    expect(useUIStore.getState().lastWorkspaceSlug).toBeNull();
  });
});
