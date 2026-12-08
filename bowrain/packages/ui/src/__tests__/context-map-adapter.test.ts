import { describe, it, expect, vi, afterEach } from "vite-plus/test";
import { RestApiAdapter } from "../api/rest-adapter";

// Pins the query getContextMap sends: a zoom into one point, or a slice with
// group_by and one `where=axis=value` parameter per filter.

function mockFetch() {
  const fetchMock = vi.fn().mockResolvedValue({
    ok: true,
    status: 200,
    json: async () => ({ by: "axis", tiles: [], blocks: 0, unavailable: [], notes: [] }),
    text: async () => "{}",
    headers: { get: () => null },
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function askedURL(fetchMock: ReturnType<typeof mockFetch>): URL {
  return new URL(String(fetchMock.mock.calls[0]![0]), "http://server");
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("getContextMap", () => {
  it("asks for a slice with group_by and one where per filter", async () => {
    const fetchMock = mockFetch();
    await new RestApiAdapter("http://server").getContextMap("acme", "p1", {
      stream: "main",
      groupBy: "channel",
      where: [
        { axis: "brand", value: "kapimart" },
        { axis: "collection", value: "Online Store" },
      ],
    });
    const url = askedURL(fetchMock);
    expect(url.pathname).toMatch(/\/acme\/p1\/context\/map$/);
    expect(url.searchParams.get("group_by")).toBe("channel");
    expect(url.searchParams.getAll("where")).toEqual(["brand=kapimart", "collection=Online Store"]);
    expect(url.searchParams.get("stream")).toBe("main");
    expect(url.searchParams.has("zoom")).toBe(false);
  });

  it("zooms into a point when no slice is asked", async () => {
    const fetchMock = mockFetch();
    await new RestApiAdapter("http://server").getContextMap("acme", "p1", {
      point: "kapimart/web",
      by: "document",
    });
    const url = askedURL(fetchMock);
    expect(url.searchParams.get("zoom")).toBe("true");
    expect(url.searchParams.get("point")).toBe("kapimart/web");
    expect(url.searchParams.has("group_by")).toBe(false);
  });
});
