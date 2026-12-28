import { useCallback } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { usePlatform } from "./platform";

/**
 * Signs the person out. The desktop app signs out at its host, which then shows
 * its own page. In a browser the page leaves for the identity provider, which ends
 * the session there too. `onSignedOut` runs when the server has no such address.
 */
export function useSignOut(onSignedOut: () => void) {
  const queryClient = useQueryClient();
  const platform = usePlatform();
  return useCallback(async () => {
    platform.analytics?.stop();
    if (platform.signOut) {
      queryClient.clear();
      await platform.signOut();
      return;
    }
    try {
      const resp = await fetch("/api/v1/auth/logout", {
        method: "POST",
        credentials: "same-origin",
        // Cookie-authenticated mutation: send the CSRF header the server
        // requires on the cookie auth path (this route bypasses RestApiAdapter).
        headers: { "X-Bowrain-Csrf": "1" },
      });
      if (resp.ok) {
        const data = (await resp.json()) as { end_session_url?: string };
        // The server returns a fully-formed, provider-appropriate end_session_url
        // (Cognito or Keycloak), and the IdP returns the browser to our origin.
        if (data.end_session_url) {
          queryClient.clear();
          window.location.href = data.end_session_url;
          return;
        }
      }
    } catch {
      // Best-effort
    }
    queryClient.clear();
    onSignedOut();
  }, [queryClient, platform, onSignedOut]);
}
