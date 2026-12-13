import { describe, it, expect, vi, beforeEach } from "vite-plus/test";

// Replace the Wails bindings namespace the adapter imports. `vi.hoisted` builds
// the mock before the hoisted `vi.mock` factory runs, so the factory can close
// over it.
const backend = vi.hoisted(() => ({
  ProxyRequest: vi.fn(),
  ProxyMultipart: vi.fn(),
  Logout: vi.fn(),
}));
vi.mock("./backend", () => ({ Backend: backend }));

import { createDesktopAdapter, ProxyConnectivityError } from "./desktopAdapter";

describe("createDesktopAdapter", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("sends a server call through the ProxyRequest transport", async () => {
    backend.ProxyRequest.mockResolvedValue({
      status: 200,
      body: JSON.stringify({ mode: "server", version: "test" }),
    });
    const api = createDesktopAdapter();

    const config = await api.getConfig();

    expect(backend.ProxyRequest).toHaveBeenCalledWith("GET", "/api/v1/info", "");
    expect(config).toMatchObject({ mode: "server" });
  });

  it("saves a change set through the server's API, like the web app", async () => {
    const result = { schema: "kapi.change-result/v1", status: "applied", docs: [], ops: [] };
    backend.ProxyRequest.mockResolvedValue({ status: 200, body: JSON.stringify(result) });
    const api = createDesktopAdapter();
    const set = { schema: "kapi.change-set/v1", ops: [] };

    await api.applyChanges("acme", "proj-1", set as never, "main");

    expect(backend.ProxyRequest).toHaveBeenCalledTimes(1);
    const [method, path, body] = backend.ProxyRequest.mock.calls[0];
    expect(method).toBe("POST");
    expect(path).toBe("/api/v1/acme/projects/proj-1/streams/main/changes");
    expect(JSON.parse(body)).toMatchObject({ schema: "kapi.change-set/v1" });
  });

  it("reports an unreachable server as a connectivity error, never a local fallback", async () => {
    backend.ProxyRequest.mockRejectedValue(new Error("not connected"));
    const api = createDesktopAdapter();

    await expect(api.getProject("bowmart", "utulp9hb", "main")).rejects.toBeInstanceOf(
      ProxyConnectivityError,
    );
  });

  it("propagates a server HTTP error (404)", async () => {
    backend.ProxyRequest.mockResolvedValue({ status: 404, body: "not found" });
    const api = createDesktopAdapter();

    await expect(api.getProject("bowmart", "gone", "main")).rejects.toThrow(/404/);
  });

  it("sends a multipart upload through the ProxyMultipart transport", async () => {
    backend.ProxyMultipart.mockResolvedValue({ status: 200, body: "{}" });
    const api = createDesktopAdapter();
    const file = new File(["hello"], "hello.txt", { type: "text/plain" });

    await api.uploadFiles("acme", "proj-1", [file]).catch(() => undefined);

    expect(backend.ProxyMultipart).toHaveBeenCalled();
    const [method, , payload] = backend.ProxyMultipart.mock.calls[0];
    expect(method).toBe("POST");
    expect(JSON.parse(payload).files[0]).toMatchObject({ filename: "hello.txt" });
  });

  it("logs out (returning to ServerConnect) when a 401 cannot be refreshed", async () => {
    // Both the original request and the refresh POST 401 → session expired.
    backend.ProxyRequest.mockResolvedValue({ status: 401, body: "" });
    const api = createDesktopAdapter();

    // fetchJSON blocks forever once onSessionExpired fires, so don't await.
    void api.getConfig();

    await vi.waitFor(() => expect(backend.Logout).toHaveBeenCalled());
  });
});
