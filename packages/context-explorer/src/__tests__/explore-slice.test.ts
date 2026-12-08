import { describe, expect, it } from "vite-plus/test";
import {
  defaultAxis,
  drawingFor,
  formatFilter,
  needsALook,
  nextAxis,
  parseFilter,
  parseRange,
  placeTree,
  shouldAdvance,
  withFilter,
  withoutFilter,
} from "../explore/slice";
import { rangeLabel, sliceValueLabel } from "../explore/labels";
import type { MapAxis } from "../types";
import { SLICE_AXES, SLICE_BRAND, SLICE_MARKET } from "../stories/slice-fixtures";

const axes = (spec: Record<string, number>): MapAxis[] =>
  Object.entries(spec).map(([name, values]) => ({ name, kind: "category", values }));

describe("nextAxis", () => {
  it("moves to the next axis that splits the slice and is not filtered", () => {
    const where = [{ axis: "brand", value: "kapimart" }];
    // product holds one value, so channel is next.
    expect(nextAxis(SLICE_AXES, where, "brand")).toBe("channel");
  });

  it("skips an axis already filtered", () => {
    const list = axes({ brand: 2, channel: 3, mode: 2 });
    const where = [
      { axis: "brand", value: "a" },
      { axis: "channel", value: "web" },
    ];
    expect(nextAxis(list, where, "brand")).toBe("mode");
  });

  it("falls to the files when no later axis splits the slice", () => {
    const list = axes({ brand: 2, product: 1, collection: 1, file: 4 });
    expect(nextAxis(list, [{ axis: "brand", value: "a" }], "brand")).toBe("file");
    expect(nextAxis(axes({ brand: 2 }), [], "brand")).toBe("file");
  });

  it("reads every axis when the current one is not listed", () => {
    expect(nextAxis(axes({ brand: 1, mode: 3 }), [], "gone")).toBe("mode");
  });
});

describe("defaultAxis", () => {
  it("picks the coarsest axis that splits the project", () => {
    expect(defaultAxis(SLICE_AXES, [])).toBe("brand");
    expect(defaultAxis(axes({ brand: 1, product: 1, channel: 4 }), [])).toBe("channel");
  });

  it("passes over filtered axes and falls to the files", () => {
    expect(defaultAxis(axes({ brand: 2 }), [{ axis: "brand", value: "a" }])).toBe("file");
  });
});

describe("shouldAdvance", () => {
  const where = [{ axis: "brand", value: "a" }];

  it("moves past an axis that holds one value when a later one splits", () => {
    expect(shouldAdvance(axes({ brand: 1, channel: 1, mode: 3 }), where, "channel")).toBe(true);
  });

  it("stays on an axis that splits the slice, and on the files", () => {
    expect(shouldAdvance(axes({ channel: 2, mode: 3 }), where, "channel")).toBe(false);
    expect(shouldAdvance(axes({ channel: 1, file: 1 }), where, "file")).toBe(false);
  });
});

describe("filters", () => {
  it("adds a chip, and replaces one on the same axis", () => {
    const one = withFilter([], { axis: "market", value: "nordics" });
    expect(one).toEqual([{ axis: "market", value: "nordics" }]);
    const two = withFilter(one, { axis: "brand", value: "kapimart" });
    expect(two.map(formatFilter)).toEqual(["market=nordics", "brand=kapimart"]);
    const narrower = withFilter(two, { axis: "market", value: "no" });
    expect(narrower.map(formatFilter)).toEqual(["market=no", "brand=kapimart"]);
  });

  it("removes one chip and keeps the rest", () => {
    const where = [
      { axis: "brand", value: "kapimart" },
      { axis: "channel", value: "app" },
      { axis: "mode", value: "ui" },
    ];
    expect(withoutFilter(where, 1).map(formatFilter)).toEqual(["brand=kapimart", "mode=ui"]);
  });

  it("reads and writes axis=value", () => {
    expect(parseFilter("collection=Online Store")).toEqual({
      axis: "collection",
      value: "Online Store",
    });
    expect(parseFilter("file=a/b=c.md")).toEqual({ axis: "file", value: "a/b=c.md" });
    // An empty value keeps the files on no value of the axis.
    expect(parseFilter("brand=")).toEqual({ axis: "brand", value: "" });
    expect(formatFilter({ axis: "brand", value: "" })).toBe("brand=");
    expect(parseFilter("=x")).toBeUndefined();
    expect(parseFilter("brand")).toBeUndefined();
  });
});

describe("drawingFor", () => {
  it("draws each kind of axis its own way", () => {
    expect(drawingFor("category")).toBe("treemap");
    expect(drawingFor("structure")).toBe("treemap");
    expect(drawingFor("ordered")).toBe("sequence");
    expect(drawingFor("range")).toBe("bands");
    expect(drawingFor("geo")).toBe("geo");
    expect(drawingFor(undefined)).toBe("treemap");
  });
});

describe("ranges", () => {
  it("reads bounded and open intervals", () => {
    expect(parseRange("13-17")).toEqual({ low: 13, high: 17 });
    expect(parseRange("18-")).toEqual({ low: 18, high: undefined });
    expect(parseRange("-12")).toEqual({ low: undefined, high: 12 });
    expect(parseRange("teen")).toBeUndefined();
    expect(parseRange("-")).toBeUndefined();
  });

  it("labels an interval with its unit", () => {
    expect(rangeLabel("13-17", "years")).toBe("13 to 17 years");
    expect(rangeLabel("18-", "years")).toBe("18 years and over");
    expect(rangeLabel("-12")).toBe("up to 12");
    expect(rangeLabel("teen", "years")).toBe("teen");
  });
});

describe("sliceValueLabel", () => {
  it("names a place by its label and the files on no value as Not set", () => {
    const norway = SLICE_MARKET.tiles.find((t) => t.value === "no")!;
    expect(sliceValueLabel(norway, SLICE_MARKET.axis)).toBe("Norway");
    expect(
      sliceValueLabel({ ...norway, value: "", ref: { kind: "coordinate", id: "" } }, undefined),
    ).toBe("Not set");
  });
});

describe("needsALook", () => {
  it("ranks the slice's tiles over a limit before stale and leaves the settled out", () => {
    expect(needsALook(SLICE_BRAND.tiles).map((t) => t.value)).toEqual(["bowmart", "kapimart"]);
    expect(needsALook(SLICE_MARKET.tiles).map((t) => t.value)).toEqual(["de"]);
  });
});

describe("placeTree", () => {
  it("orders the places of a geo slice under the places that contain them", () => {
    const tree = placeTree(SLICE_MARKET.tiles).map(({ tile, depth }) => [tile.value, depth]);
    expect(tree).toEqual([
      ["world", 0],
      // Norway's path runs through Northern Europe, not the Nordics territory.
      ["nordics", 1],
      ["no", 1],
      ["oslo", 2],
      ["grunerlokka", 3],
      ["de", 1],
    ]);
  });

  it("puts the files on no place last", () => {
    const tiles = [
      { value: "", blocks: 9 },
      { value: "de", blocks: 1, place: { path: ["world", "de"] } },
    ];
    expect(placeTree(tiles).map((n) => n.tile.value)).toEqual(["de", ""]);
  });
});
