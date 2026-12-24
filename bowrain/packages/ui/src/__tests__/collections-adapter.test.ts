import { describe, it, expect, vi, afterEach } from "vite-plus/test";
import { RestApiAdapter } from "../api/rest-adapter";

/** The server registers every collection route below the stream it reads. */
const LIST = "http://server/api/v1/acme/p1/collections/main";

function serving(body: unknown) {
  const fetchMock = vi.fn().mockResolvedValue({
    ok: true,
    status: 200,
    json: async () => body,
    text: async () => JSON.stringify(body),
    headers: { get: () => null },
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

afterEach(() => vi.unstubAllGlobals());

describe("the addresses of a project's collections", () => {
  const api = () => new RestApiAdapter("http://server");
  const site = { name: "site", kind: "uploaded", item_label: "file" } as const;

  it.each([
    ["list", "GET", LIST, () => api().listCollections("acme", "p1")],
    ["create", "POST", LIST, () => api().createCollection("acme", "p1", site)],
    ["read", "GET", `${LIST}/c%2F1`, () => api().getCollection("acme", "p1", "c/1")],
    ["update", "PUT", `${LIST}/c1`, () => api().updateCollection("acme", "p1", "c1", site)],
    ["delete", "DELETE", `${LIST}/c1`, () => api().deleteCollection("acme", "p1", "c1")],
  ])("%s", async (_name, method, url, call) => {
    const fetchMock = serving({});
    await call();
    const [calledURL, init] = fetchMock.mock.calls[0];
    expect(String(calledURL)).toBe(url);
    expect(init?.method ?? "GET").toBe(method);
  });
});
