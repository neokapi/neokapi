import { createMemoryHistory } from "@tanstack/react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiProvider, apiErrorFromResponse, type ApiAdapter, type User } from "@neokapi/ui";
import { afterEach, expect, it, vi } from "vite-plus/test";
import { BowrainApp } from "../BowrainApp";
import { sampleApi } from "../stories/sample-workspace";
import { PasskeyOfferPage } from "./PasskeyOfferPage";

const bytes = new Uint8Array([1]).buffer;
const created = {
  id: "AQ",
  rawId: bytes,
  type: "public-key",
  getClientExtensionResults: () => ({}),
  response: { clientDataJSON: bytes, attestationObject: bytes },
};
const started = {
  options: { challenge: "AQ", user: { id: "AQ", name: "ada", displayName: "Ada" } },
  nonce: "n-1",
};

function withPasskeys(create: () => Promise<unknown>) {
  vi.stubGlobal("PublicKeyCredential", class {});
  const credentials = { create: vi.fn(create), get: vi.fn() };
  vi.stubGlobal("navigator", Object.create(navigator, { credentials: { value: credentials } }));
}

function open(api: Partial<ApiAdapter> = {}) {
  const leave = vi.fn();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ApiProvider adapter={sampleApi({ passkeyRegisterStart: async () => started, ...api })}>
        <PasskeyOfferPage next="/welcome" leave={leave} />
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { leave };
}

const press = (name: string) => userEvent.click(screen.getByRole("button", { name }));

afterEach(() => vi.unstubAllGlobals());

it("adds a passkey and goes on", async () => {
  withPasskeys(async () => created);
  const passkeyRegisterFinish = vi.fn(async () => {});
  const { leave } = open({ passkeyRegisterFinish });
  await press("Add a passkey");
  await waitFor(() => expect(leave).toHaveBeenCalledExactlyOnceWith("/welcome"));
  expect(passkeyRegisterFinish).toHaveBeenCalledExactlyOnceWith({
    nonce: "n-1",
    attestation: expect.objectContaining({ id: "AQ", type: "public-key" }),
  });
});

it("goes on without one", async () => {
  withPasskeys(async () => created);
  const passkeyRegisterStart = vi.fn();
  const { leave } = open({ passkeyRegisterStart });
  await press("Not now");
  expect(leave).toHaveBeenCalledExactlyOnceWith("/welcome");
  expect(passkeyRegisterStart).not.toHaveBeenCalled();
});

it("stays when the person cancels in the browser's dialog", async () => {
  withPasskeys(() => Promise.reject(new DOMException("cancelled", "NotAllowedError")));
  const { leave } = open();
  await press("Add a passkey");
  await waitFor(() => expect(screen.getByRole("button", { name: "Add a passkey" })).toBeEnabled());
  expect(screen.queryByRole("alert")).toBeNull();
  expect(leave).not.toHaveBeenCalled();
});

it("goes on when the time to add one is over", async () => {
  withPasskeys(async () => created);
  const { leave } = open({
    passkeyRegisterStart: async () => {
      throw apiErrorFromResponse(409, JSON.stringify({ error: "elevation_required" }));
    },
  });
  await press("Add a passkey");
  expect(await screen.findByRole("status")).toHaveTextContent("You can add a passkey later");
  await press("Continue");
  expect(leave).toHaveBeenCalledExactlyOnceWith("/welcome");
});

it("is left at once by a browser without passkeys", () => {
  const { leave } = open();
  expect(leave).toHaveBeenCalledExactlyOnceWith("/welcome");
  expect(screen.queryByRole("button")).toBeNull();
});

it.each([
  ["/signin/passkey?next=%2Fwelcome%3Freturn_to%3D%252Facme", "/welcome?return_to=%2Facme"],
  ["/signin/passkey?next=https%3A%2F%2Fevil.example", "/"],
  ["/signin/passkey?next=javascript%3Aalert(1)", "/"],
  ["/signin/passkey?next=%2F%2Fevil.example", "/"],
  ["/signin/passkey?next=%2F%5Cevil.example", "/"],
  ["/signin/passkey?next=%2Fa%40evil.example", "/"],
  ["/signin/passkey?next=%2F%09%2Fevil.example", "/"],
  ["/signin/passkey", "/"],
])("%s goes on to %s", async (address, next) => {
  withPasskeys(async () => created);
  const assign = vi.fn();
  const { protocol, host, hostname, origin, pathname, search, href } = window.location;
  vi.stubGlobal("location", { protocol, host, hostname, origin, pathname, search, href, assign });
  render(
    <BowrainApp api={sampleApi()} history={createMemoryHistory({ initialEntries: [address] })} />,
  );
  await screen.findByRole("button", { name: "Not now" });
  await press("Not now");
  expect(assign).toHaveBeenCalledExactlyOnceWith(next);
});

it("leads a new person to the welcome page, with the terms of service", async () => {
  withPasskeys(async () => created);
  const assign = vi.fn();
  const { protocol, host, hostname, origin, pathname, search, href } = window.location;
  vi.stubGlobal("location", { protocol, host, hostname, origin, pathname, search, href, assign });
  const api = sampleApi({
    getCurrentUser: async () =>
      ({
        id: "u-1",
        email: "dana@example.com",
        avatar_url: "",
        terms: {
          url: "https://example.com/terms",
          privacy_url: "https://example.com/privacy",
          version: "2 June 2026",
          accepted: false,
        },
      }) as User,
    listWorkspaces: async () => [],
  });
  const at = (address: string) =>
    render(<BowrainApp api={api} history={createMemoryHistory({ initialEntries: [address] })} />);

  // The address that the server returns for a new account.
  const offer = at("/signin/passkey?next=%2F");
  await screen.findByRole("button", { name: "Not now" });
  await press("Not now");
  expect(assign).toHaveBeenCalledExactlyOnceWith("/");
  offer.unmount();

  at(assign.mock.calls[0][0]);
  expect(await screen.findByRole("link", { name: "terms of service" })).toHaveAttribute(
    "href",
    "https://example.com/terms",
  );
});
