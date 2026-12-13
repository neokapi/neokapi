import { describe, it, expect, vi, beforeEach } from "vite-plus/test";

const backend = vi.hoisted(() => ({
  GetConnectionState: vi.fn(),
  RetryConnection: vi.fn(),
}));
const events = vi.hoisted(() => ({ On: vi.fn(() => () => {}) }));
vi.mock("./backend", () => ({ Backend: backend }));
vi.mock("@wailsio/runtime", () => ({ Events: events, Browser: { OpenURL: vi.fn() } }));
vi.mock("../analytics", () => ({
  analyticsAvailable: () => false,
  captureEvent: vi.fn(),
  identifyUser: vi.fn(),
  isTelemetryEnabled: () => false,
  resetAnalytics: vi.fn(),
  groupAnalytics: vi.fn(),
  setTelemetryEnabled: vi.fn(),
}));

import { createDesktopPlatform } from "./desktopPlatform";

describe("createDesktopPlatform connectivity", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("tells a new subscriber the state the backend reports, with no event", async () => {
    backend.GetConnectionState.mockResolvedValue({ state: "connected" });
    const conn = createDesktopPlatform().connectivity!;
    const seen: string[] = [];

    conn.onChange((s) => seen.push(s));

    await vi.waitFor(() => expect(seen).toEqual(["connected"]));
    expect(conn.state()).toBe("connected");
  });

  it("tells an unsubscribed listener nothing", async () => {
    let resolve!: (v: { state: string }) => void;
    backend.GetConnectionState.mockReturnValue(new Promise((r) => (resolve = r)));
    const conn = createDesktopPlatform().connectivity!;
    const seen: string[] = [];

    const off = conn.onChange((s) => seen.push(s));
    off();
    resolve({ state: "connected" });
    await Promise.resolve();
    await Promise.resolve();

    expect(seen).toEqual([]);
  });
});
