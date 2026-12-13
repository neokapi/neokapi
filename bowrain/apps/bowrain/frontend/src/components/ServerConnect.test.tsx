import { render, screen, fireEvent, act, cleanup, waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vite-plus/test";
import { Events } from "@wailsio/runtime";

const backend = vi.hoisted(() => ({
  GetDefaultServerURL: vi.fn(),
}));
vi.mock("../api/backend", () => ({ Backend: backend }));

import { ServerConnect } from "./ServerConnect";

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

  it("picks the server a Bowrain web link belongs to", async () => {
    const { onConnect } = setup();
    await act(async () => {});
    const handler = vi
      .mocked(Events.On)
      .mock.calls.findLast(([name]) => name === "deep-link-project")?.[1] as (e: {
      data: unknown;
    }) => void;

    act(() =>
      handler({
        data: { server_url: "https://bowrain.acme.example", project_id: "p1", workspace: "acme" },
      }),
    );
    signIn();

    await waitFor(() => expect(onConnect).toHaveBeenCalledWith("https://bowrain.acme.example"));
    expect(screen.getByTestId("server-option-custom")).toHaveAttribute("aria-checked", "true");
  });
});
