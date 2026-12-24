import { describe, expect, it } from "vite-plus/test";
import {
  RELATION_COLLAPSE_THRESHOLD,
  groupRelations,
  shouldCollapse,
  termsByLocale,
} from "../grouping";
import type { Relation, Term } from "../types";

const rel = (id: string, sourceId: string, targetId: string, type: Relation["type"]): Relation => ({
  id,
  sourceId,
  targetId,
  type,
});

const term = (text: string, locale: string, status: Term["status"]): Term => ({
  text,
  locale,
  status,
});

describe("groupRelations", () => {
  it("buckets by type in canonical order and resolves the far end", () => {
    const relations = [
      rel("a", "x", "y", "RELATED"),
      rel("b", "z", "x", "BROADER"), // incoming
      rel("c", "x", "w", "RELATED"),
    ];
    const groups = groupRelations(relations, "x");
    expect(groups.map((g) => g.type)).toEqual(["BROADER", "RELATED"]);

    const broader = groups[0];
    expect(broader.items).toHaveLength(1);
    expect(broader.items[0].otherId).toBe("z");
    expect(broader.items[0].outgoing).toBe(false);

    const related = groups[1];
    expect(related.items.map((i) => i.otherId)).toEqual(["y", "w"]);
    expect(related.items.every((i) => i.outgoing)).toBe(true);
  });

  it("ignores relations that do not touch the subject and self-loops", () => {
    const relations = [rel("a", "p", "q", "RELATED"), rel("b", "x", "x", "RELATED")];
    expect(groupRelations(relations, "x")).toEqual([]);
  });
});

describe("shouldCollapse", () => {
  it("collapses only past the threshold", () => {
    const items = Array.from({ length: RELATION_COLLAPSE_THRESHOLD + 1 }, (_, i) =>
      rel(`r${i}`, "x", `t${i}`, "RELATED"),
    );
    const [group] = groupRelations(items, "x");
    expect(shouldCollapse(group)).toBe(true);

    const fewer = groupRelations(items.slice(0, RELATION_COLLAPSE_THRESHOLD), "x");
    expect(shouldCollapse(fewer[0])).toBe(false);
  });
});

describe("termsByLocale", () => {
  it("groups terms by locale preserving first-seen order", () => {
    const groups = termsByLocale([
      term("Cart", "en-US", "preferred"),
      term("Warenkorb", "de-DE", "preferred"),
      term("Basket", "en-US", "admitted"),
    ]);
    expect(groups.map((g) => g.locale)).toEqual(["en-US", "de-DE"]);
    expect(groups[0].terms).toHaveLength(2);
  });
});
