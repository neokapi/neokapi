import { describe, it, expect, vi, afterEach } from "vite-plus/test";
import { RestApiAdapter } from "../api/rest-adapter";

// The Run now dialog starts a run on the stream the page shows. The server
// reads the stream from the request body (bowrain/server
// handlers_convergence.go) and converges main when the body names none.

function mockFetch(body: unknown, status = 201) {
  const fetchMock = vi.fn().mockResolvedValue({
    ok: status < 400,
    status,
    json: async () => body,
    text: async () => JSON.stringify(body),
    headers: { get: () => null },
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("starting a convergence run", () => {
  it("sends the stream it converges", async () => {
    const fetchMock = mockFetch({ id: "run-1", stream: "feature" });
    const run = await new RestApiAdapter("http://server").startConvergenceRun("acme", "p1", {
      trigger: "manual",
      stream: "feature",
      scope: "all",
      confirmed: true,
    });
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(new URL(url).pathname).toBe("/api/v1/acme/p1/convergence/runs");
    expect(init.method).toBe("POST");
    expect(JSON.parse(String(init.body))).toMatchObject({ trigger: "manual", stream: "feature" });
    expect(run?.id).toBe("run-1");
  });
});
