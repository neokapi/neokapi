import {
  render,
  renderHook,
  screen,
  fireEvent,
  act,
  cleanup,
  waitFor,
} from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vite-plus/test";
import { Events } from "@wailsio/runtime";

const backend = vi.hoisted(() => ({
  GetDefaultServerURL: vi.fn(),
  TakeDeepLink: vi.fn(),
}));
vi.mock("../api/backend", () => ({ Backend: backend }));

import { ServerConnect } from "./ServerConnect";
import { dropDeepLink, followDeepLinks, useDeepLink } from "../lib/deepLink";

const waiting = () => renderHook(() => useDeepLink()).result.current;

function setup(dev = true) {
  const onConnect = vi.fn().mockResolvedValue({ state: "connected" });
  const onStartLogin = vi.fn().mockResolvedValue(undefined);
  render(
    <ServerConnect
      onConnect={onConnect}
      onStartLogin={onStartLogin}
      onWaitForLogin={vi.fn().mockResolvedValue(true)}
      onCancelLogin={vi.fn().mockResolvedValue(undefined)}
      dev={dev}
    />,
  );
  return { onConnect, onStartLogin };
}

const signIn = () => fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
const openServer = () => fireEvent.click(screen.getByTestId("server-settings"));

describe("ServerConnect server choice", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.clearAllMocks();
    backend.GetDefaultServerURL.mockResolvedValue("https://app.bowrain.cloud");
  });
  afterEach(cleanup);

  it("signs in to Bowrain Cloud by default", async () => {
    const { onConnect } = setup();
    await act(async () => {});

    signIn();

    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("https://app.bowrain.cloud"));
    expect(screen.queryByTestId("server-host")).toBeNull();
  });

  it("falls back to Bowrain Cloud when the backend default cannot be read", async () => {
    backend.GetDefaultServerURL.mockRejectedValue(new Error("no backend"));
    const { onConnect } = setup();
    await act(async () => {});

    signIn();

    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("https://app.bowrain.cloud"));
  });

  it("follows a default the configuration sets, for a self-hosted server", async () => {
    backend.GetDefaultServerURL.mockResolvedValue("https://bowrain.acme.example");
    const { onConnect } = setup();
    await act(async () => {});

    signIn();

    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("https://bowrain.acme.example"));
  });

  it("offers Cloud, the local stack and a typed server, and remembers the choice", async () => {
    const { onConnect } = setup();
    await act(async () => {});
    openServer();

    expect(screen.getByTestId("server-option-cloud")).toHaveAttribute("aria-checked", "true");
    fireEvent.click(screen.getByTestId("server-option-local"));
    expect(screen.getByTestId("server-host")).toHaveTextContent("localhost:8080");
    signIn();
    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("http://localhost:8080"));
    expect(localStorage.getItem("bowrain.server")).toBe("http://localhost:8080");

    cleanup();
    setup();
    await act(async () => {});
    expect(screen.getByTestId("server-option-local")).toHaveAttribute("aria-checked", "true");
  });

  it("signs in to a typed server and refuses an address that is not one", async () => {
    const { onConnect } = setup();
    await act(async () => {});
    openServer();
    fireEvent.click(screen.getByTestId("server-option-custom"));

    fireEvent.change(screen.getByTestId("server-url"), { target: { value: "ftp://nope" } });
    signIn();
    expect(screen.getByTestId("server-invalid")).toBeInTheDocument();
    expect(onConnect).not.toHaveBeenCalled();

    fireEvent.change(screen.getByTestId("server-url"), {
      target: { value: "bowrain.example.com/" },
    });
    signIn();
    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("https://bowrain.example.com"));
  });

  it("hides the local stack outside development builds", async () => {
    setup(false);
    await act(async () => {});
    openServer();

    expect(screen.queryByTestId("server-option-local")).toBeNull();
  });

  // A link the system hands over: the backend keeps it and says that it waits.
  async function openLink(server_url: string) {
    backend.TakeDeepLink.mockResolvedValueOnce(null).mockResolvedValueOnce({
      server_url,
      path: "/acme/p/p1/s/main/at/a.md",
    });
    stopFollowing = followDeepLinks();
    const handler = vi
      .mocked(Events.On)
      .mock.calls.findLast(([name]) => name === "deep-link")?.[1] as () => void;
    await act(async () => handler());
  }
  let stopFollowing = () => {};
  afterEach(() => {
    stopFollowing();
    act(dropDeepLink);
  });

  it("switches at once to a server the app knows", async () => {
    const { onConnect } = setup();
    await act(async () => {});

    await openLink("http://localhost:8080");

    expect(screen.queryByTestId("server-confirm")).toBeNull();
    expect(localStorage.getItem("bowrain.server")).toBe("http://localhost:8080");
    expect(waiting()?.path).toBe("/acme/p/p1/s/main/at/a.md");
    signIn();
    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("http://localhost:8080"));
  });

  it("switches at once to the server an organisation preset", async () => {
    // A managed preference, KAPI_SERVER_URL or the config file: the
    // backend answers with whichever names a server first.
    backend.GetDefaultServerURL.mockResolvedValue("https://bowrain.acme.example");
    localStorage.setItem("bowrain.server", "https://bowrain.other.example");
    const { onConnect } = setup(false);
    await act(async () => {});

    await openLink("https://bowrain.acme.example");

    expect(screen.queryByTestId("server-confirm")).toBeNull();
    expect(localStorage.getItem("bowrain.server")).toBeNull();
    signIn();
    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("https://bowrain.acme.example"));
  });

  it("asks before it switches to a server the app does not know", async () => {
    const { onConnect } = setup();
    await act(async () => {});

    await openLink("https://bowrain.acme.example");

    expect(await screen.findByTestId("server-confirm")).toHaveTextContent("bowrain.acme.example");
    expect(localStorage.getItem("bowrain.server")).toBeNull();
    fireEvent.click(screen.getByTestId("server-confirm-accept"));

    expect(localStorage.getItem("bowrain.server")).toBe("https://bowrain.acme.example");
    signIn();
    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("https://bowrain.acme.example"));
  });

  it("leaves the choice unchanged when the person cancels", async () => {
    const { onConnect } = setup();
    await act(async () => {});

    await openLink("https://bowrain.acme.example");
    fireEvent.click(await screen.findByTestId("server-confirm-cancel"));
    expect(waiting()).toBeNull();

    await waitFor(() => expect(screen.queryByTestId("server-confirm")).toBeNull());
    expect(localStorage.getItem("bowrain.server")).toBeNull();
    signIn();
    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("https://app.bowrain.cloud"));
  });

  it("judges a link once, so a server picked afterwards stays", async () => {
    const { onConnect } = setup();
    await act(async () => {});

    await openLink("http://localhost:8080");
    fireEvent.click(screen.getByTestId("server-option-cloud"));

    signIn();
    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("https://app.bowrain.cloud"));
  });

  it("refuses a plain http server that is not this machine", async () => {
    const { onConnect } = setup();
    await act(async () => {});

    await openLink("http://bowrain.acme.example");

    expect(waiting()).toBeNull();
    expect(screen.queryByTestId("server-confirm")).toBeNull();
    expect(localStorage.getItem("bowrain.server")).toBeNull();
    signIn();
    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("https://app.bowrain.cloud"));
  });
});
