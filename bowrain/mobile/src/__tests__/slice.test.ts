import type { MapAxis, MapTile } from "@neokapi/bowrain-client";

import {
  defaultGroup,
  filterKey,
  isSlice,
  nextGroup,
  placeGroups,
  placeName,
  rangeBounds,
  readMap,
  tapTile,
} from "../lib/slice";

const axes: MapAxis[] = [
  { name: "brand", kind: "category", values: 2 },
  { name: "product", kind: "category", values: 1 },
  { name: "channel", kind: "category", values: 5 },
  { name: "market", kind: "geo", values: 6 },
  { name: "lifecycle", kind: "ordered", values: 2 },
  { name: "collection", kind: "structure", values: 5 },
  { name: "file", kind: "structure", values: 18 },
];

function tile(over: Partial<MapTile>): MapTile {
  return {
    ref: { kind: "coordinate", id: over.value ?? "" },
    blocks: 10,
    translatable: 10,
    health: {},
    ...over,
  };
}

describe("readMap", () => {
  it("reads nothing from a cached entry that is not an object", () => {
    expect(readMap(undefined)).toBeUndefined();
    expect(readMap("map")).toBeUndefined();
    expect(readMap([1, 2])).toBeUndefined();
  });

  it("reads an old point map as a map with no axes", () => {
    const m = readMap({ by: "point", tiles: [{ ref: { kind: "point", id: "a/b" }, blocks: 3 }] });
    expect(m?.by).toBe("point");
    expect(m?.tiles[0]).toMatchObject({ blocks: 3, translatable: 0, health: {} });
    expect(isSlice(m)).toBe(false);
  });

  it("drops tiles and axes it cannot read, and keeps the rest", () => {
    const m = readMap({
      by: "axis",
      tiles: [null, { ref: "x" }, { ref: { kind: "coordinate", id: "no" }, value: "no" }],
      axes: [{ name: "brand", kind: "category", values: 2 }, { kind: "geo" }, 7],
      where: [{ axis: "brand", value: "kapimart" }, { axis: 3 }],
    });
    expect(m?.tiles.map((t) => t.value)).toEqual(["no"]);
    expect(m?.axes?.map((a) => a.name)).toEqual(["brand"]);
    expect(m?.where).toEqual([{ axis: "brand", value: "kapimart" }]);
    expect(isSlice(m)).toBe(true);
  });

  it("reads an unknown axis kind as a category", () => {
    const m = readMap({ by: "axis", axes: [{ name: "x", kind: "spiral", values: 2 }], tiles: [] });
    expect(m?.axes?.[0].kind).toBe("category");
  });
});

describe("the axis a slice groups by", () => {
  it("opens on the coarsest axis that splits the project", () => {
    expect(defaultGroup(axes)).toBe("brand");
    expect(defaultGroup([{ name: "product", kind: "category", values: 1 }])).toBe("product");
    expect(defaultGroup([])).toBe("collection");
  });

  it("moves to the next finer axis that splits the slice and has no filter", () => {
    expect(nextGroup(axes, "brand", [{ axis: "brand", value: "kapimart" }])).toBe("channel");
    expect(
      nextGroup(axes, "channel", [
        { axis: "brand", value: "kapimart" },
        { axis: "channel", value: "app" },
      ]),
    ).toBe("market");
  });

  it("wraps to a coarser axis, and ends at the files", () => {
    expect(nextGroup(axes, "collection", [{ axis: "collection", value: "Docs" }])).toBe("file");
    const few: MapAxis[] = [
      { name: "brand", kind: "category", values: 2 },
      { name: "collection", kind: "structure", values: 1 },
      { name: "file", kind: "structure", values: 1 },
    ];
    expect(nextGroup(few, "collection", [{ axis: "collection", value: "Docs" }])).toBe("brand");
    expect(nextGroup(few, "brand", [{ axis: "brand", value: "k" }])).toBe("file");
  });
});

describe("tapping a tile", () => {
  const slice = { by: "axis" as const, tiles: [], blocks: 0, unavailable: [], notes: [], axes };

  it("adds the tile's value as a filter and groups by the next axis", () => {
    const a = tapTile({ ...slice, group_by: "brand" }, [], tile({ value: "kapimart" }), "KapiMart");
    expect(a).toEqual({
      kind: "filter",
      filters: [{ axis: "brand", value: "kapimart", label: "KapiMart" }],
      groupBy: "channel",
    });
  });

  it("opens a file's page", () => {
    const a = tapTile(
      { ...slice, group_by: "file" },
      [],
      tile({ ref: { kind: "document", id: "web/en/a.md" }, value: "web/en/a.md" }),
    );
    expect(a).toEqual({ kind: "open", ref: { kind: "document", id: "web/en/a.md" } });
  });

  it("filters Not set to the files on no value of the axis", () => {
    const a = tapTile({ ...slice, group_by: "brand" }, [], tile({ value: "" }), "Not set");
    expect(a).toEqual({
      kind: "filter",
      filters: [{ axis: "brand", value: "", label: "Not set" }],
      groupBy: "channel",
    });
  });

  it("keys the filters in one order", () => {
    expect(
      filterKey([
        { axis: "market", value: "no" },
        { axis: "brand", value: "k" },
      ]),
    ).toBe(
      filterKey([
        { axis: "brand", value: "k" },
        { axis: "market", value: "no" },
      ]),
    );
  });
});

describe("range values", () => {
  it("reads both bounds, an open top and an open bottom", () => {
    expect(rangeBounds("13-17")).toEqual({ lo: "13", hi: "17" });
    expect(rangeBounds("18-")).toEqual({ lo: "18", hi: undefined });
    expect(rangeBounds("-12")).toEqual({ lo: undefined, hi: "12" });
  });
});

describe("places", () => {
  const place = (value: string, path: string[], name?: string) =>
    tile({ value, place: { name, path } });
  const tiles = [
    place("nordics", ["world", "europe", "northern-europe", "nordics"], "Nordics"),
    place("world", ["world"], "World"),
    place("no", ["world", "europe", "northern-europe", "no"], "Norway"),
    place("de", ["world", "europe", "western-europe", "de"], "Germany"),
    place("oslo", ["world", "europe", "northern-europe", "no", "no-03", "oslo"], "Oslo"),
    tile({ value: "" }),
  ];

  it("groups the tiles under the places that hold them, outermost first, Not set last", () => {
    expect(placeGroups(tiles).map((g) => [g.path.join("/"), g.tiles.map((t) => t.value)])).toEqual([
      ["", ["world"]],
      ["world/europe/northern-europe", ["nordics", "no"]],
      ["world/europe/western-europe", ["de"]],
      ["world/europe/northern-europe/no/no-03", ["oslo"]],
      ["", [""]],
    ]);
  });

  it("names a place by a tile's name, else by its id", () => {
    expect(placeName("no", tiles)).toBe("Norway");
    expect(placeName("northern-europe", tiles)).toBe("Northern europe");
  });
});
