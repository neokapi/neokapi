// The server a Bowrain client signs in to: Bowrain Cloud, the local stack in a
// development build, or a server the person types in. The mobile app's server
// sheet and the desktop app's sign-in screen share these rules; each app keeps
// the choice in its own storage and draws its own UI. Everything here is a
// pure function, so it runs in React Native and in a browser alike.

export const cloudServerUrl = "https://app.bowrain.cloud";
export const localServerUrl = "http://localhost:8080";

/**
 * The rows of the server choice. `local` is offered only in development
 * builds, where the local stack is the default.
 */
export type ServerOption = "cloud" | "local" | "custom";

/** Which row a server URL selects. */
export function serverOption(server: string, dev: boolean): ServerOption {
  if (server === cloudServerUrl) return "cloud";
  if (dev && server === localServerUrl) return "local";
  return "custom";
}

/** The server a fixed row stands for. */
export function optionServer(option: Exclude<ServerOption, "custom">): string {
  return option === "cloud" ? cloudServerUrl : localServerUrl;
}

/**
 * A server URL as typed, made canonical: trimmed, `https://` added when no
 * scheme is given, trailing slashes dropped. Anything that is not an http or
 * https URL with a host is null.
 */
export function normalizeServerUrl(input: string): string | null {
  let s = input.trim();
  if (s === "") return null;
  if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(s)) s = `https://${s}`;
  const m = /^(https?):\/\/([^/?#\s]+)([^?#\s]*)$/i.exec(s);
  if (!m) return null;
  const host = m[2];
  if (host.startsWith(":") || host.endsWith(":") || host.includes("@")) return null;
  return `${m[1].toLowerCase()}://${host}${m[3]}`.replace(/\/+$/, "");
}

/** The host a URL names, for display: `app.bowrain.cloud`, `localhost:8080`. */
export function serverHost(url: string): string {
  return url.replace(/^[a-z]+:\/\//i, "").replace(/\/.*$/, "");
}

/** The default server: the configured one when it is a URL, else Bowrain Cloud. */
export function defaultServer(configured: string | null | undefined): string {
  return normalizeServerUrl(configured ?? "") ?? cloudServerUrl;
}

/**
 * The storage key of the remembered choice. Its value is a canonical server
 * URL; the key is absent while the person follows the default.
 */
export const serverChoiceKey = "bowrain.server";

/** The remembered choice as read from storage: a canonical URL, or null. */
export function storedServerChoice(raw: string | null | undefined): string | null {
  return normalizeServerUrl(raw ?? "");
}

/**
 * The value to remember for a choice, or null to forget it. A server equal to
 * the default is forgotten too, so a changed default reaches everyone who
 * never chose another server.
 */
export function serverChoiceToStore(url: string | null, defaultUrl: string): string | null {
  const next = url === null ? null : normalizeServerUrl(url);
  return next && next !== defaultUrl ? next : null;
}

/** The server the next sign-in uses. */
export function currentServer(stored: string | null, defaultUrl: string): string {
  return stored ?? defaultUrl;
}

/**
 * What a deep link may do to the server choice. A link comes from outside the
 * app, so the server it names is untrusted. `switch` changes the choice at
 * once, `confirm` asks the person first, `refuse` ignores the server.
 */
export type DeepLinkVerdict = "switch" | "confirm" | "refuse";

const loopbackHosts = new Set(["localhost", "127.0.0.1", "[::1]"]);

/**
 * Judge the server a deep link names. A server the app already knows (Bowrain
 * Cloud, the configured default, the current choice, and the local stack in a
 * development build) switches at once. Any other https server needs the
 * person's confirmation. Plain http is refused except on this machine in a
 * development build, as is anything that is not an http URL with a host.
 */
export function deepLinkVerdict(
  raw: string,
  known: { defaultUrl: string; chosen: string; dev: boolean },
): { verdict: DeepLinkVerdict; url: string | null } {
  const refuse = { verdict: "refuse" as const, url: null };
  let parsed: URL;
  try {
    parsed = new URL(raw);
  } catch {
    return refuse;
  }
  if (parsed.username || parsed.password || parsed.host === "") return refuse;
  if (parsed.protocol === "http:") {
    if (!known.dev || !loopbackHosts.has(parsed.hostname)) return refuse;
  } else if (parsed.protocol !== "https:") {
    return refuse;
  }
  const url = normalizeServerUrl(parsed.origin);
  if (!url) return refuse;
  const knownServers = [cloudServerUrl, known.defaultUrl, known.chosen];
  if (known.dev) knownServers.push(localServerUrl);
  return { verdict: knownServers.includes(url) ? "switch" : "confirm", url };
}
