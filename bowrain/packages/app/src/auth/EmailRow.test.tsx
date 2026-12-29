import { apiErrorFromResponse, ApiProvider, type ApiAdapter, type EmailChange } from "@neokapi/ui";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { PlatformProvider, webPlatform, type PlatformAdapter } from "../platform";
import { EmailRow } from "./EmailRow";

const old = "dana@example.com";
const next = "dana@new.example";

const fails = (status: number, error: string) =>
  apiErrorFromResponse(status, JSON.stringify({ error }));

/** A server with one person, whose change goes on as the calls come in. */
function server(proof: "code" | "link" = "code") {
  let email = old;
  let change: EmailChange = { available: true };
  const waits = () => {
    change = {
      available: true,
      pending: { new_email: next, proof, expires_at: new Date(Date.now() + 9e5).toISOString() },
    };
  };
  const api = {
    getCurrentUser: vi.fn(async () => ({ id: "u-1", email, name: "Dana" })),
    getEmailChange: vi.fn(async () => change),
    requestEmailChange: vi.fn(async () => ({ sign_in_url: "https://id.example.com/auth" })),
    confirmEmailCode: vi.fn(async (code: string) => {
      if (code !== "123456") throw fails(422, "wrong_email_code");
      email = next;
      change = { available: true };
      return { status: "email updated", new_email: next };
    }),
    cancelEmailChange: vi.fn(async () => {
      change = { available: true };
    }),
  };
  return { api, waits, end: () => (change = { available: true }) };
}

function row(api: object, platform: PlatformAdapter = webPlatform()) {
  const leave = vi.fn();
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PlatformProvider platform={platform}>
        <ApiProvider adapter={api as ApiAdapter}>
          <EmailRow leave={leave} />
        </ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>,
  );
  return leave;
}

const change = () => screen.findByRole("button", { name: "Change email" });

beforeEach(() => window.history.replaceState(null, "", "/acme/user-settings"));
afterEach(() => window.history.replaceState(null, "", "/"));

describe("the email address on the account page", () => {
  it("goes on to a fresh sign-in with the new address", async () => {
    const { api } = server();
    const leave = row(api);
    await userEvent.click(await change());
    await userEvent.type(screen.getByLabelText("New email"), ` ${next}`);
    expect(screen.getByText("Next, you sign in once more.")).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "Continue" }));
    await waitFor(() =>
      expect(leave).toHaveBeenCalledExactlyOnceWith("https://id.example.com/auth"),
    );
    expect(api.requestEmailChange).toHaveBeenCalledExactlyOnceWith(next, "/acme/user-settings");
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();

    // The browser's Back button shows the page as it was left.
    fireEvent(window, Object.assign(new Event("pageshow"), { persisted: true }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled());
  });

  it("changes with the code from the email", async () => {
    const { api, waits } = server();
    waits();
    row(api);
    const field = await screen.findByLabelText(`Code we sent to ${next}`);
    expect(field).toHaveAttribute("autocomplete", "one-time-code");
    expect(screen.queryByRole("button", { name: "Change email" })).toBeNull();
    expect(screen.getByText(old)).toBeVisible();

    await userEvent.type(field, "000000");
    await userEvent.click(screen.getByRole("button", { name: "Confirm" }));
    expect(await screen.findByText(/That is not the code from the email/)).toBeVisible();
    await userEvent.clear(field);
    await userEvent.type(field, " 123456 ");
    await userEvent.click(screen.getByRole("button", { name: "Confirm" }));

    expect(await screen.findByText(`Sign in with ${next} from now on.`)).toBeVisible();
    expect(await screen.findByText(next)).toBeVisible();
    expect(api.confirmEmailCode).toHaveBeenLastCalledWith("123456");
    expect(await change()).toBeVisible();
  });

  it("shows no address that the server has not stored", async () => {
    const { api, waits, end } = server();
    waits();
    row({
      ...api,
      confirmEmailCode: async () => {
        end();
        return { status: "email updated", new_email: "" };
      },
    });
    await userEvent.type(await screen.findByLabelText(`Code we sent to ${next}`), "123456");
    await userEvent.click(screen.getByRole("button", { name: "Confirm" }));
    expect(await change()).toBeVisible();
    expect(screen.queryByText(/from now on/)).toBeNull();
  });

  it("starts again when the code is no longer valid", async () => {
    const { api, waits, end } = server();
    waits();
    row({
      ...api,
      confirmEmailCode: async () => {
        end();
        throw fails(409, "email_change_ended");
      },
    });
    await userEvent.type(await screen.findByLabelText(`Code we sent to ${next}`), "123456");
    await userEvent.click(screen.getByRole("button", { name: "Confirm" }));
    expect(await screen.findByText(/The code is no longer valid/)).toBeVisible();
    await userEvent.click(await change());
    expect(screen.queryByText(/The code is no longer valid/)).toBeNull();
    expect(screen.getByLabelText("New email")).toBeVisible();
  });

  it("waits for the link, until the person cancels", async () => {
    const { api, waits } = server("link");
    waits();
    row(api);
    expect(await screen.findByText(`Open the link we sent to ${next}.`)).toBeVisible();
    expect(screen.queryByRole("textbox")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(await change()).toBeVisible();
    expect(api.cancelEmailChange).toHaveBeenCalledOnce();
  });

  it.each([
    ["not_confirmed", "Your address has not changed. Sign in to confirm."],
    ["another_person", `Your address has not changed. Sign in as ${old}.`],
    ["taken", "Another account has that address."],
    ["too_many", "There were too many tries. Try again later."],
    ["failed", "We couldn't send the email. Try again."],
  ])("shows what stopped the change: %s", async (stopped, text) => {
    window.history.replaceState(
      null,
      "",
      `/acme/user-settings?email_change=${stopped}&show=emails`,
    );
    row(server().api);
    expect(await screen.findByText(text)).toBeVisible();
    expect(window.location.search).toBe("?show=emails");
  });

  it.each([
    ["a server that cannot change it", async () => ({ available: false })],
    ["an older server", () => Promise.reject(fails(405, "method not allowed"))],
  ])("has no button with %s", async (_name, getEmailChange) => {
    const get = vi.fn(getEmailChange);
    row({ ...server().api, getEmailChange: get });
    expect(await screen.findByText(old)).toBeVisible();
    await waitFor(() => expect(get).toHaveBeenCalled());
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("opens the browser from the desktop app", async () => {
    const { api, waits } = server();
    const openExternal = vi.fn();
    waits();
    row(api, {
      kind: "desktop",
      openExternal,
      webBaseUrl: async () => "https://app.example.com/",
    });
    await userEvent.click(await change());
    await waitFor(() =>
      expect(openExternal).toHaveBeenCalledExactlyOnceWith("https://app.example.com/settings"),
    );
    expect(screen.queryByRole("textbox")).toBeNull();
  });
});
