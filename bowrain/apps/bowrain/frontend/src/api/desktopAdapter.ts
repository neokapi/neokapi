import type { ApiAdapter } from "@neokapi/ui";
import { NetworkError, RestApiAdapter, type ApiTransport } from "@neokapi/ui";
import { Backend } from "./backend";

/**
 * The desktop's ApiAdapter: the web app's RestApiAdapter, sending every call
 * to the server the user connected to. The transport is the only difference
 * from the web app. The webview's origin is not the server, and the session is
 * a keychain token rather than a cookie, so each request goes through the Go
 * ProxyRequest / ProxyMultipart bindings, which add the Bearer token and send
 * it on. The desktop keeps no content of its own.
 */

/** A raw {status, body} pair as returned by the Go proxy bindings. */
type ProxyResult = { status: number; body: string };

/**
 * Thrown by the proxy transport when a `Backend.ProxyRequest` /
 * `Backend.ProxyMultipart` binding call itself rejects — i.e. the Go side could
 * not reach or authenticate the server (no connection, dead token, or transport
 * failure). A reachable server that returns an HTTP error status comes back as a
 * ProxyResult (status + body), not a rejection, so it never becomes this error.
 */
export class ProxyConnectivityError extends NetworkError {
  constructor(cause: unknown) {
    super(cause, cause instanceof Error ? cause.message : String(cause));
    this.name = "ProxyConnectivityError";
  }
}

/**
 * Await a proxy binding call, converting a rejection (never an HTTP status —
 * that returns a ProxyResult) into a typed {@link ProxyConnectivityError}.
 */
async function callProxyBinding(call: Promise<unknown>): Promise<ProxyResult> {
  try {
    return (await call) as ProxyResult;
  } catch (err) {
    throw new ProxyConnectivityError(err);
  }
}

/** 204/205/304 must not carry a body (the Response constructor throws otherwise). */
function proxyResponse(res: ProxyResult): Response {
  const noBody = res.status === 204 || res.status === 205 || res.status === 304;
  return new Response(noBody ? null : res.body, { status: res.status });
}

/** Base64-encode a Blob's bytes (the Wails bridge carries strings, not bytes). */
function blobToBase64(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      // readAsDataURL yields "data:<type>;base64,<payload>" — keep the payload.
      const s = reader.result as string;
      const comma = s.indexOf(",");
      resolve(comma >= 0 ? s.slice(comma + 1) : s);
    };
    reader.onerror = () => reject(reader.error ?? new Error("file read failed"));
    reader.readAsDataURL(blob);
  });
}

/** Serialize a FormData and forward it through the Go ProxyMultipart binding. */
async function proxyMultipart(method: string, path: string, form: FormData): Promise<Response> {
  const fields: Record<string, string> = {};
  const files: { field: string; filename: string; contentType: string; dataB64: string }[] = [];
  for (const [key, value] of form.entries()) {
    if (typeof value === "string") {
      fields[key] = value;
    } else {
      files.push({
        field: key,
        filename: value.name || "file",
        contentType: value.type || "application/octet-stream",
        dataB64: await blobToBase64(value),
      });
    }
  }
  const payload = JSON.stringify({ fields, files });
  const res = await callProxyBinding(Backend.ProxyMultipart(method, path, payload));
  return proxyResponse(res);
}

/**
 * fetch-compatible transport that forwards to the connected server through the
 * Go proxy bindings. createDesktopAdapter constructs RestApiAdapter with an empty
 * baseUrl, so `input` is the request path (e.g. "/api/v1/acme/projects"). A
 * string body goes through ProxyRequest; a FormData (multipart upload) goes
 * through ProxyMultipart.
 */
const proxyTransport: ApiTransport = async (input, init) => {
  const method = (init?.method ?? "GET").toUpperCase();
  const rawBody = init?.body;
  if (rawBody instanceof FormData) {
    return proxyMultipart(method, input, rawBody);
  }
  const body = typeof rawBody === "string" ? rawBody : "";
  const res = await callProxyBinding(Backend.ProxyRequest(method, input, body));
  return proxyResponse(res);
};

/** Build the desktop adapter. */
export function createDesktopAdapter(): ApiAdapter {
  const rest = new RestApiAdapter("", null, proxyTransport);

  // A 401 the adapter can't refresh means the keychain token is dead. The web
  // default here redirects to /api/v1/auth/login (a cookie/OIDC browser flow
  // that is meaningless in the webview). Instead, clear the bad token and
  // disconnect: Backend.Logout fires connection-state-changed, and App.tsx's
  // gate demotes to ServerConnect for a fresh sign-in.
  rest.onSessionExpired = () => {
    void Backend.Logout();
  };
  return rest;
}
