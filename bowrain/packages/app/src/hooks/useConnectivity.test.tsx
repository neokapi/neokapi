import { describe, it, expect, vi } from "vite-plus/test";
import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import type { ConnectionState } from "@neokapi/ui";
import { PlatformProvider, type PlatformAdapter } from "../platform";
import { useConnectivity } from "./useConnectivity";

function wrap(platform: PlatformAdapter) {
  return ({ children }: { children: ReactNode }) => (
    <PlatformProvider platform={platform}>{children}</PlatformProvider>
  );
}

describe("useConnectivity", () => {
  it("follows the desktop's connection state and retries on demand", () => {
    let notify: (s: ConnectionState) => void = () => {};
    const retry = vi.fn(async () => {});
    const platform: PlatformAdapter = {
      kind: "desktop",
      openExternal: () => {},
      connectivity: {
        state: () => "connected",
        onChange: (cb) => {
          notify = cb;
          return () => {};
        },
        retry,
      },
    };
    const { result } = renderHook(() => useConnectivity(), { wrapper: wrap(platform) });
    expect(result.current.state).toBe("connected");

    act(() => notify("offline"));
    expect(result.current.state).toBe("offline");

    act(() => result.current.retry?.());
    expect(retry).toHaveBeenCalledTimes(1);
  });

  it("reports nothing on the web, where there is no connectivity seam", () => {
    const platform: PlatformAdapter = { kind: "web", openExternal: () => {} };
    const { result } = renderHook(() => useConnectivity(), { wrapper: wrap(platform) });
    expect(result.current).toEqual({ state: undefined, retry: undefined });
  });
});
