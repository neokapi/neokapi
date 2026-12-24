import { describe, expect, it } from "vite-plus/test";
import type { Run } from "@neokapi/kapi-format";

import { runsEdition } from "../changes";

const ref = { doc: "app.kbf", block: "b1", edition: "nb" };
const file: Run[] = [
  { ph: { id: "1", type: "code:variable", data: "{n}", equiv: "n", disp: "{n}" } },
  { text: " " },
  { pcOpen: { id: "2", type: "fmt:bold", data: "<b>", equiv: "<b>" } },
  { text: "filer" },
  { pcClose: { id: "2", type: "fmt:bold", data: "</b>", equiv: "</b>" } },
];

describe("an edition read off its runs", () => {
  it("holds the text in placeholder form, and each code once", () => {
    expect(runsEdition(ref, "r:1", file)).toEqual({
      ref,
      rev: "r:1",
      text: '<x id="1/"/> <x id="2"/>filer<x id="/2"/>',
      codes: {
        "1/": { kind: "placeholder", type: "code:variable", equiv: "n" },
        "2": { kind: "paired", type: "fmt:bold" },
      },
      structures: [],
    });
  });

  it("labels a character reference with the character it stands for", () => {
    const dash = { id: "1", type: "code:entity", data: "&mdash;", equiv: "&mdash;" };
    expect(runsEdition(ref, "r:1", [{ ph: dash }]).codes).toEqual({
      "1/": { kind: "placeholder", type: "code:entity", disp: "\u2014" },
    });
  });

  it("takes in the codes of the original, which a translation can lack", () => {
    const original = runsEdition({ doc: ref.doc, block: ref.block }, "r:0", file);
    const written = runsEdition(ref, "r:1", [{ text: "Filer" }], original.codes);
    expect(written.text).toBe("Filer");
    expect(Object.keys(written.codes ?? {}).sort()).toEqual(["1/", "2"]);
  });

  it("lists the codes of every form of a plural", () => {
    const plural: Run[] = [
      { plural: { pivot: "n", forms: { one: [{ text: "Én fil" }], other: file } } },
    ];
    const edition = runsEdition(ref, "r:1", plural);
    expect(Object.keys(edition.codes ?? {}).sort()).toEqual(["1/", "2"]);
    expect(edition.structures).toHaveLength(1);
  });
});
