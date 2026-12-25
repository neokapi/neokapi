import { describe, expect, it } from "vite-plus/test";
import { DECISION_PROPS, decisionPages, type MenuItem } from "./decisionPages";

const page = (name: string): MenuItem => ({ type: "link", label: name, href: `/${name}` });
const decision = (name: string, notes: string[]): MenuItem => ({
  type: "category",
  label: name,
  href: `/${name}`,
  customProps: DECISION_PROPS,
  items: notes.map(page),
});
const menu: MenuItem[] = [
  page("overview"),
  {
    type: "category",
    label: "Engine",
    items: [
      decision("formats", ["readers", "writers"]),
      decision("tools", ["writers"]),
      page("lone"),
    ],
  },
];
const at = (name: string) => {
  const pages = decisionPages(menu, (href) => href === `/${name}`);
  return pages && [pages.decisions.map((d) => d.label), pages.notes.map((n) => n.label)];
};

describe("decisionPages", () => {
  it("gives a decision its implementation pages", () => {
    expect(at("formats")).toEqual([[], ["readers", "writers"]]);
  });

  it("gives an implementation page its decision and the pages beside it", () => {
    expect(at("readers")).toEqual([["formats"], ["readers", "writers"]]);
  });

  it("names every decision of a shared page, and the pages of the first", () => {
    expect(at("writers")).toEqual([
      ["formats", "tools"],
      ["readers", "writers"],
    ]);
  });

  it("gives nothing to a decision without such pages, and to any other page", () => {
    expect([at("lone"), at("overview"), at("gone")]).toEqual([undefined, undefined, undefined]);
  });
});
