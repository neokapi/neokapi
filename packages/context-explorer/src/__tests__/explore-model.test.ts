import { describe, expect, it } from "vite-plus/test";
import {
  bars,
  parseRef,
  pointAxes,
  refString,
  squarify,
  tileTint,
  tileTone,
  trailOf,
} from "../explore/model";

describe("parseRef", () => {
  it("reads kind:id, and term: as a concept", () => {
    expect(parseRef("block:k1_abc")).toEqual({ kind: "block", id: "k1_abc" });
    expect(parseRef("term:km-001")).toEqual({ kind: "concept", id: "km-001" });
  });

  it("keeps a colon inside the id", () => {
    expect(parseRef("document:a:b.md")).toEqual({ kind: "document", id: "a:b.md" });
  });

  it("allows an empty point and person, and nothing else", () => {
    expect(parseRef("point:")).toEqual({ kind: "point", id: "" });
    expect(parseRef("block:")).toBeUndefined();
    expect(parseRef("planet:x")).toBeUndefined();
    expect(parseRef("no-colon")).toBeUndefined();
    expect(parseRef(undefined)).toBeUndefined();
  });

  it("round-trips through refString", () => {
    expect(refString({ kind: "point", id: "kapimart/web" })).toBe("point:kapimart/web");
    expect(parseRef(refString({ kind: "point", id: "kapimart/web" }))).toEqual({
      kind: "point",
      id: "kapimart/web",
    });
  });
});

describe("pointAxes", () => {
  it("splits profile/channel into product and channel", () => {
    expect(pointAxes("kapimart/web")).toEqual([
      { axis: "product", value: "kapimart" },
      { axis: "channel", value: "web" },
    ]);
  });

  it("reads a lone half as a channel and the default as nothing", () => {
    expect(pointAxes("web")).toEqual([{ axis: "channel", value: "web" }]);
    expect(pointAxes("")).toEqual([]);
    expect(pointAxes(undefined)).toEqual([]);
  });
});

describe("tileTone", () => {
  it("puts over a limit before stale before awaiting review", () => {
    expect(tileTone({ blocks: 5, health: { over_limit: 1, stale: 2 } })).toBe("over_limit");
    expect(tileTone({ blocks: 5, health: { stale: 2, awaiting_review: 1 } })).toBe("stale");
    expect(tileTone({ blocks: 5, health: { awaiting_review: 1 } })).toBe("awaiting_review");
    expect(tileTone({ blocks: 5, health: {} })).toBe("settled");
    expect(tileTone({ blocks: 0, health: {} })).toBe("empty");
  });

  it("tints by share of the largest tile", () => {
    expect(tileTint(100, 100)).toBe(4);
    expect(tileTint(50, 100)).toBe(3);
    expect(tileTint(20, 100)).toBe(2);
    expect(tileTint(1, 100)).toBe(1);
    expect(tileTint(0, 0)).toBe(1);
  });
});

describe("squarify", () => {
  const items = [{ n: 346 }, { n: 273 }, { n: 177 }, { n: 39 }, { n: 0 }];
  const rects = squarify(items, (i) => i.n, 600, 300);

  it("leaves out tiles of weight zero", () => {
    expect(rects).toHaveLength(4);
  });

  it("gives each tile an area proportional to its weight", () => {
    const total = 346 + 273 + 177 + 39;
    for (const r of rects) {
      expect(r.w * r.h).toBeCloseTo((r.item.n / total) * 600 * 300, 3);
    }
  });

  it("stays inside the box without overlap", () => {
    for (const r of rects) {
      expect(r.x).toBeGreaterThanOrEqual(-1e-9);
      expect(r.y).toBeGreaterThanOrEqual(-1e-9);
      expect(r.x + r.w).toBeLessThanOrEqual(600 + 1e-6);
      expect(r.y + r.h).toBeLessThanOrEqual(300 + 1e-6);
    }
    for (let i = 0; i < rects.length; i++) {
      for (let j = i + 1; j < rects.length; j++) {
        const a = rects[i]!;
        const b = rects[j]!;
        const overlapW = Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x);
        const overlapH = Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y);
        expect(overlapW <= 1e-6 || overlapH <= 1e-6).toBe(true);
      }
    }
  });

  it("answers nothing for an empty or zero-sized box", () => {
    expect(squarify([], () => 1, 100, 100)).toEqual([]);
    expect(squarify(items, (i) => i.n, 0, 100)).toEqual([]);
  });
});

describe("trailOf", () => {
  it("climbs from a block to its point and its file", () => {
    const steps = trailOf({
      ref: { kind: "block", id: "k1" },
      text: "Frequently asked questions",
      document: "web/en/faq.md",
      point: "kapimart/web",
    });
    expect(steps.map((s) => s.label)).toEqual([
      "kapimart/web",
      "faq.md",
      "Frequently asked questions",
    ]);
    expect(steps[0]!.ref).toEqual({ kind: "point", id: "kapimart/web" });
    expect(steps[1]!.ref).toEqual({ kind: "document", id: "web/en/faq.md" });
  });

  it("names a point once and a term by its label", () => {
    expect(
      trailOf({ ref: { kind: "point", id: "kapimart/web" }, point: "kapimart/web" }),
    ).toHaveLength(1);
    expect(trailOf({ ref: { kind: "concept", id: "km-1", label: "cart" } })[0]!.label).toBe("cart");
  });
});

describe("bars", () => {
  it("measures each item against the largest", () => {
    const out = bars([
      { ref: { kind: "point", id: "a" }, weight: 10 },
      { ref: { kind: "point", id: "b" }, weight: 5 },
      { ref: { kind: "point", id: "c" } },
    ]);
    expect(out.map((b) => b.share)).toEqual([1, 0.5, 0]);
  });
});
