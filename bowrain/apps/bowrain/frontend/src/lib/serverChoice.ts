// The server the sign-in screen signs in to: the app's default, or one the
// person chose under the Sign in button. The same choice as the mobile app's
// server sheet (bowrain/mobile/src/lib/serverChoice.ts): Bowrain Cloud, the
// local stack in development builds, or a server the person types in.
//
// The default comes from the backend (GetDefaultServerURL), which answers
// with BOWRAIN_SERVER_URL when the environment sets it, so an organisation
// that runs its own server can preset it, and with Bowrain Cloud otherwise.
// The choice is the server the next sign-in uses; a signed-in session stays on
// its own server. The last choice is kept in the webview's storage, so it
// outlives a sign-out and a restart. The default is never stored.

export const cloudServerUrl = "https://app.bowrain.cloud";
export const localServerUrl = "http://localhost:8080";

/** Whether this is a development build, where the local stack is offered. */
export const devBuild: boolean = import.meta.env.DEV;

/**
 * The rows of the server choice. `local` is offered only in development
 * builds.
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

/** The default server: the backend's answer when it is a URL, else Bowrain Cloud. */
export function defaultServer(backendDefault: string | null | undefined): string {
  return normalizeServerUrl(backendDefault ?? "") ?? cloudServerUrl;
}

const SERVER_KEY = "bowrain.server";

/** The stored choice, or null when the person has not chosen one. */
export function loadServerChoice(storage: Pick<Storage, "getItem"> = localStorage): string | null {
  try {
    return normalizeServerUrl(storage.getItem(SERVER_KEY) ?? "");
  } catch {
    return null;
  }
}

/**
 * Keep a server as the choice, or forget it with null. A server equal to the
 * default is forgotten too, so a changed default reaches everyone who never
 * chose another server.
 */
export function saveServerChoice(
  url: string | null,
  defaultUrl: string,
  storage: Pick<Storage, "setItem" | "removeItem"> = localStorage,
): void {
  const next = url === null ? null : normalizeServerUrl(url);
  try {
    if (next && next !== defaultUrl) storage.setItem(SERVER_KEY, next);
    else storage.removeItem(SERVER_KEY);
  } catch {
    /* storage unavailable: the choice lasts for this window only */
  }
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
 * development build, as is anything that is not an http URL with a host. The
 * backend's HandleDeepLink refuses the same links before they reach here.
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
