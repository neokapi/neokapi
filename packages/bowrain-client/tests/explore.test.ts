import { describe, expect, it } from "vite-plus/test";

import {
  createBowrainClient,
  lensFromServer,
  mapFromServer,
  neighboursFromServer,
  type MapSummary,
  type NeighboursAnswer,
} from "../src/index.ts";

function clientWith(answer: (url: string) => unknown) {
  const calls: string[] = [];
  const client = createBowrainClient({
    baseUrl: "http://server/",
    getAccessToken: () => "t",
    fetch: (async (url: string) => {
      calls.push(url);
      return new Response(JSON.stringify(answer(url)), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch,
  });
  return { client, calls };
}

const scope = { workspace: "ws", project: "p" };

describe("explore answers", () => {
  it("reads a list the server writes as null as an empty list", () => {
    const ans = neighboursFromServer({
      subject: { ref: { kind: "block", id: "k1" } },
      shelves: [{ relation: "uses_term", kind: "concept", total: 0, items: null }],
      notes: null,
    } as unknown as NeighboursAnswer);
    expect(ans.shelves[0].items).toEqual([]);
    expect(ans.notes).toEqual([]);

    const map = mapFromServer({ by: "point", tiles: null, blocks: 3 } as unknown as MapSummary);
    expect(map.tiles).toEqual([]);
    expect(map.unavailable).toEqual([]);
  });

  it("carries a block's runs and markup, and drops runs the server sent as null", () => {
    const ans = neighboursFromServer({
      subject: { ref: { kind: "block", id: "k1" } },
      content: {
        source: { locale: "en", text: "Use `x`", runs: [{ text: "Use `x`" }] },
        targets: [{ locale: "nb", text: "Bruk", runs: null }],
        cap: 2000,
        markup: "markdown",
      },
      shelves: [],
      notes: [],
    } as unknown as NeighboursAnswer);
    expect(ans.content?.source.runs).toEqual([{ text: "Use `x`" }]);
    expect(ans.content?.targets[0].runs).toBeUndefined();
    expect(ans.content?.markup).toBe("markdown");
  });

  it("reads an answer an older server or cache left without fields", () => {
    const ans = neighboursFromServer(undefined);
    expect(ans.shelves).toEqual([]);
    const map = mapFromServer({
      by: "point",
      tiles: [{ ref: { kind: "point", id: "web" } }],
    } as unknown as MapSummary);
    expect(map.tiles[0]).toMatchObject({ blocks: 0, health: {} });
  });

  it("asks the navigation routes with the node and the zoom", async () => {
    const { client, calls } = clientWith(() => ({ by: "document", tiles: [], blocks: 0 }));
    await client.contextMap(scope);
    await client.contextMap(scope, { point: "kapimart/web", by: "document" });
    await client.contextNeighbours(scope, "concept:km-001", { relation: "used_in", offset: 20 });
    await client.contextSimilar(scope, "k1", "wording");
    await client.contextExplain(scope, { block: "k1" });
    expect(calls).toEqual([
      "http://server/api/v1/ws/p/context/map",
      "http://server/api/v1/ws/p/context/map?zoom=true&point=kapimart%2Fweb&by=document",
      "http://server/api/v1/ws/p/context/neighbours?node=concept%3Akm-001&relation=used_in&offset=20",
      "http://server/api/v1/ws/p/context/similar?block=k1&mode=wording",
      "http://server/api/v1/ws/p/context/explain?block=k1",
    ]);
  });

  it("asks for a slice with the axis and one parameter per filter", async () => {
    const { client, calls } = clientWith(() => ({
      by: "axis",
      group_by: "channel",
      axis: { name: "channel", kind: "category", values: 2 },
      where: [{ axis: "market", value: "nordics" }],
      axes: null,
      tiles: [{ ref: { kind: "coordinate", id: "docs" }, value: "docs", files: 3, blocks: 9 }],
      blocks: 9,
    }));
    const map = await client.contextMap(scope, {
      groupBy: "channel",
      where: [
        { axis: "market", value: "nordics" },
        { axis: "product", value: "support" },
      ],
    });
    await client.contextMap(scope, { where: [{ axis: "collection", value: "Docs" }] });
    expect(calls).toEqual([
      "http://server/api/v1/ws/p/context/map?group_by=channel&where=market%3Dnordics&where=product%3Dsupport",
      "http://server/api/v1/ws/p/context/map?where=collection%3DDocs",
    ]);
    expect(map.by).toBe("axis");
    expect(map.group_by).toBe("channel");
    expect(map.axes).toBeUndefined();
    expect(map.tiles[0]).toMatchObject({ value: "docs", files: 3, health: {} });
  });

  it("asks the feed, re-draft and pinned routes", async () => {
    const { client, calls } = clientWith((url) =>
      url.includes("/touched")
        ? { entry: "e1", kind: "push", total: 1, items: null }
        : url.endsWith("/context/pinned")
          ? {
              collections: [
                { id: "c1", name: "Release", created_by: "u1", created_at: "", updated_at: "" },
              ],
            }
          : { id: "c1", name: "Release", items: null, job_id: "j1", status: "queued" },
    );
    const touched = await client.feedTouched("ws", "p", "e1", { offset: 50 });
    expect(touched.items).toEqual([]);
    const cols = await client.pinnedCollections(scope);
    expect(cols[0].items).toEqual([]);
    await client.pin(scope, "c1", [{ ref: "block:k1" }]);
    await client.unpin(scope, "c1", ["block:k1"]);
    const job = await client.redraft(scope, { decision: "a.json|u-1|nb" });
    expect(job.status).toBe("queued");
    expect(calls).toEqual([
      "http://server/api/v1/ws/p/feed/e1/touched?offset=50",
      "http://server/api/v1/ws/p/context/pinned",
      "http://server/api/v1/ws/p/context/pinned/c1/items",
      "http://server/api/v1/ws/p/context/pinned/c1/items/remove",
      "http://server/api/v1/ws/p/context/redraft",
    ]);
  });

  it("asks for a lens with its filters and fills what the server leaves out", async () => {
    const { client, calls } = clientWith(() => ({
      lens: "terms",
      size: "blocks",
      tiles: [{ ref: { kind: "concept", id: "c1" }, size: 3, shade: null }],
      where: null,
      unavailable: null,
      notes: null,
    }));
    const l = await client.contextLens(scope, {
      lens: "terms",
      groupBy: "status",
      where: [{ axis: "market", value: "nordics" }],
    });
    expect(calls).toEqual([
      "http://server/api/v1/ws/p/context/lens?lens=terms&group_by=status&where=market%3Dnordics",
    ]);
    expect(l.tiles[0].shade).toEqual({});
    expect(l.where).toEqual([]);
    expect(l.unavailable).toEqual([]);

    const empty = lensFromServer(null, "people");
    expect(empty.size).toBe("decisions");
    expect(empty.tiles).toEqual([]);
  });

  it("reads a concept's uses with the discouraged ones marked", async () => {
    const { client } = clientWith(() => ({
      uses: [
        { project_id: "p", term: "basket", discouraged: true, occurrences: 2, text: "Your basket" },
        { project_id: "p", term: "cart", occurrences: 1 },
      ],
      uses_total: 2,
    }));
    const uses = await client.conceptUses("ws", "p", "km-001");
    expect(uses.uses.map((u) => [u.term, u.discouraged])).toEqual([
      ["basket", true],
      ["cart", false],
    ]);
  });
});
