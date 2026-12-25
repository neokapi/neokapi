import { describe, it, expect } from "vite-plus/test";
import {
  coordinateAxes,
  defaultGroupingAxis,
  groupCollectionsByAxis,
} from "../components/collectionGrouping";

const rollup = (id: string, coordinates?: Record<string, string>) => ({ id, coordinates });

describe("coordinateAxes", () => {
  it("collects every axis any collection carries, alphabetically", () => {
    expect(
      coordinateAxes([
        rollup("a", { product: "bowrain", channel: "app" }),
        rollup("b", { product: "neokapi", market: "de" }),
      ]),
    ).toEqual(["channel", "market", "product"]);
  });

  it("is empty when no collection carries coordinates", () => {
    expect(coordinateAxes([rollup("a"), rollup("b")])).toEqual([]);
  });
});

describe("defaultGroupingAxis", () => {
  it("prefers the axis that cuts equal coverage into fewer groups", () => {
    // Both axes cover all four; product has two values, channel four.
    const collections = [
      rollup("a", { product: "bowrain", channel: "app" }),
      rollup("b", { product: "bowrain", channel: "docs" }),
      rollup("c", { product: "neokapi", channel: "cli" }),
      rollup("d", { product: "neokapi", channel: "engine" }),
    ];
    expect(defaultGroupingAxis(collections)).toBe("product");
  });

  it("prefers the axis that places more collections over the coarser one", () => {
    const collections = [
      rollup("a", { product: "bowrain", tier: "free" }),
      rollup("b", { product: "neokapi" }),
      rollup("c", { product: "neokapi" }),
    ];
    expect(defaultGroupingAxis(collections)).toBe("product");
  });

  it("names no axis when no collection carries coordinates", () => {
    expect(defaultGroupingAxis([rollup("a"), rollup("b")])).toBeUndefined();
  });

  it("ignores an axis every collection leaves empty", () => {
    expect(defaultGroupingAxis([rollup("a", { product: "", channel: "app" })])).toBe("channel");
  });
});

describe("groupCollectionsByAxis", () => {
  it("orders named values alphabetically and the axis-less remainder last", () => {
    const groups = groupCollectionsByAxis(
      [
        rollup("a", { product: "neokapi" }),
        rollup("b"),
        rollup("c", { product: "bowrain" }),
        rollup("d", { product: "neokapi" }),
      ],
      "product",
    );
    expect(groups.map((g) => g.value)).toEqual(["bowrain", "neokapi", ""]);
    expect(groups[1].collections.map((c) => c.id)).toEqual(["a", "d"]);
  });

  it("returns one nameless group when no axis is given", () => {
    const groups = groupCollectionsByAxis([rollup("a", { product: "bowrain" }), rollup("b")]);
    expect(groups).toHaveLength(1);
    expect(groups[0].value).toBe("");
    expect(groups[0].collections).toHaveLength(2);
  });
});
