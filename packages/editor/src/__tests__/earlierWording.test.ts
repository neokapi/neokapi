import { describe, expect, it } from "vite-plus/test";
import type { Run } from "@neokapi/kapi-format";
import { earlierWording } from "../changes";

const link = (id: string, href: string, text: string): Run[] => [
  {
    pcOpen: { id, type: "link:hyperlink", data: `<a href="${href}">`, equiv: "", attrs: { href } },
  },
  { text },
  { pcClose: { id, type: "link:hyperlink", data: "</a>", equiv: "" } },
];
const name = (equiv: string): Run => ({
  ph: { id: "2", type: "code:variable", data: equiv, equiv },
});
const named = (id: string, type: string) => ({ id, type, data: "", equiv: "" });

describe("an earlier wording", () => {
  it("names the codes the text still holds, and not what they said then", () => {
    const was = [...link("1", "/old", "Pay"), { text: " " }, name("{user}")];
    expect(earlierWording(was, [...link("1", "/new", "Payer"), name("{member}")])).toEqual([
      { pcOpen: named("1", "link:hyperlink") },
      { text: "Pay" },
      { pcClose: named("1", "link:hyperlink") },
      { text: " " },
      { ph: named("2", "code:variable") },
    ]);
  });

  it("keeps what a code says that the text no longer holds", () => {
    const was = link("9", "/only-here", "Help");
    expect(earlierWording(was, [{ text: "Aide" }])).toEqual(was);
  });

  it("reaches into every form of a plural and every case of a select", () => {
    const forms = (href: string): Run => ({
      plural: { pivot: "n", forms: { one: link("1", href, "a day"), other: [name("{n}")] } },
    });
    const both = (href: string): Run[] => [
      forms(href),
      { select: { pivot: "g", cases: { other: link("1", href, "them") } } },
    ];
    const written = JSON.stringify(earlierWording(both("/old"), both("/new")));
    expect(written).not.toContain("/old");
    expect(written).not.toContain("/new");
    expect(written).toContain("a day");
    expect(written).toContain("them");
  });
});
