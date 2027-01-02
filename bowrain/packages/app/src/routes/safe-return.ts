/** A safe internal return path, or null. */
export function safeReturnTo(raw: unknown): string | null {
  if (typeof raw !== "string") return null;
  // Internal, absolute-path only: no protocol-relative or authority tricks. The browser
  // drops tabs and line ends from an address, so "/\t/host" would be one of them.
  if (!raw.startsWith("/") || raw.startsWith("//") || /[\\@\t\r\n]/.test(raw)) return null;
  return raw;
}

/**
 * Where a finished sign-in goes: a path of this app, or the address of an app or a terminal
 * on this device. It is null for any other address, because a script or a foreign site in it
 * would open with the person's session. The server has the same rule (checkDesktopRedirect).
 */
export function safeNext(raw: unknown): string | null {
  const own = safeReturnTo(raw);
  if (own || typeof raw !== "string" || !URL.canParse(raw)) return own;
  const { protocol, hostname, username, password } = new URL(raw);
  if (username || password) return null;
  const loopback = protocol === "http:" && (hostname === "127.0.0.1" || hostname === "localhost");
  return loopback || protocol === "bowrain:" ? raw : null;
}
