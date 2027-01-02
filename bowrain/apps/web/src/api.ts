import { signIn } from "@neokapi/bowrain-app";
import { RestApiAdapter } from "@neokapi/ui";

export const api = new RestApiAdapter();

// When both access and refresh tokens are invalid, redirect to OIDC.
// Skip redirect for /claim/, /join/, /device/, /github/setup — those pages
// handle auth themselves (and preserve their context across the round-trip) —
// and for the sign-in page itself.
api.onSessionExpired = () => {
  const path = window.location.pathname;
  if (
    path === "/signin" ||
    path.startsWith("/claim/") ||
    path.startsWith("/join/") ||
    path.startsWith("/device/") ||
    path.startsWith("/github/setup")
  ) {
    return;
  }
  // The page asked for opens again after sign-in: a shared link, a bookmark.
  signIn();
};
