import { useCallback, useEffect, useState } from "react";
import type { ConnectionState } from "@neokapi/ui";
import { usePlatform } from "../platform";

export interface ConnectivityStatus {
  /** Undefined on web (no connectivity seam) — the chrome then shows nothing. */
  state?: ConnectionState;
  /** Present only when the host can attempt a reconnection on demand. */
  retry?: () => void;
}

/**
 * Surface the desktop's server connection to the shared chrome: whether it is
 * online, and a way to try again now. Backed by `platform.connectivity`, which
 * the desktop wires to the Go connection state. No-op on web, where the
 * connectivity seam member is absent and every field stays undefined.
 */
export function useConnectivity(): ConnectivityStatus {
  const platform = usePlatform();
  const conn = platform.connectivity;

  const [state, setState] = useState<ConnectionState | undefined>(() => conn?.state());

  useEffect(() => {
    if (!conn) return;
    setState(conn.state());
    return conn.onChange(setState);
  }, [conn]);

  const retry = useCallback(() => {
    void conn?.retry?.();
  }, [conn]);

  return {
    state,
    retry: conn?.retry ? retry : undefined,
  };
}
