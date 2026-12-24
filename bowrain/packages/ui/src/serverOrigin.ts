// Where the app's pages are served. In a browser that is the page's own origin.
// The desktop window has an origin of its own that opens nowhere else, so the
// desktop app names the server it is connected to.

let connected: string | null = null;

/** Names the server a desktop app is connected to, or none. */
export function setServerOrigin(serverUrl: string | null): void {
  connected = serverUrl ? new URL(serverUrl).origin : null;
}

/** The origin a link to a page of the app starts with. */
export function serverOrigin(): string {
  return connected ?? window.location.origin;
}
