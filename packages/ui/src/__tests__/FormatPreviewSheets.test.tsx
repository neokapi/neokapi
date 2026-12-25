// @vitest-environment jsdom
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vite-plus/test";

import FormatPreview from "../components/preview/FormatPreview";
import type { ContentTree } from "../components/preview/types";

const sheet = (n: number, tab: string, text: string) => ({
  kind: "layer",
  id: `L${n}`,
  name: `xl/worksheets/sheet${n}.xml`,
  children: [
    {
      kind: "block",
      id: `tab${n}`,
      source: [{ text: tab }],
      structure: { role: "heading", level: 2 },
    },
    {
      kind: "block",
      id: `t${n}`,
      translatable: true,
      source: [{ text }],
      geometry: { page: n, x: 1, y: 1, w: 1, h: 1, origin: "cell-grid" },
      structure: { role: "table-cell" },
    },
  ],
});

describe("FormatPreview: a workbook", () => {
  it("draws every sheet under the name on its tab, in the order of the tabs", () => {
    const tree = {
      format: "openxml",
      root: [sheet(2, "Plan", "Crane"), sheet(1, "Boats", "Stella")],
    } as unknown as ContentTree;
    render(<FormatPreview tree={tree} />);
    expect(screen.getAllByRole("heading").map((h) => h.textContent)).toEqual(["Plan", "Boats"]);
    const tables = screen.getAllByRole("table");
    expect(tables).toHaveLength(2);
    expect(tables[0].textContent).toContain("Crane");
    expect(tables[1].textContent).toContain("Stella");
  });
});
