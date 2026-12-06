import { describe, expect, it } from "vite-plus/test";

import {
  createBowrainClient,
  mapFromServer,
  neighboursFromServer,
  UNIT_SCAN_PAGE,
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

  it("finds a block by its unit id, a page of its file at a time", async () => {
    const page = (n: number, from: number) =>
      Array.from({ length: n }, (_, i) => ({
        id: `b${from + i}`,
        source_id: `u-${from + i}`,
        source: "",
        targets: {},
      }));
    const { client, calls } = clientWith((url) =>
      url.includes("offset=") ? page(3, UNIT_SCAN_PAGE) : page(UNIT_SCAN_PAGE, 0),
    );
    const found = await client.blockOfUnit(scope, "web/en/faq.md", `u-${UNIT_SCAN_PAGE + 1}`);
    expect(found?.id).toBe(`b${UNIT_SCAN_PAGE + 1}`);
    expect(calls).toHaveLength(2);
    expect(calls[0]).toBe(
      `http://server/api/v1/ws/p/blocks/main?item=web%2Fen%2Ffaq.md&limit=${UNIT_SCAN_PAGE}`,
    );
    expect(await client.blockOfUnit(scope, "web/en/faq.md", "u-missing")).toBeNull();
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
