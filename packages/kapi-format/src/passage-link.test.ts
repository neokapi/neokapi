import { readFileSync } from "node:fs";

import { describe, expect, it } from "vite-plus/test";

import {
  isPassagePath,
  parsePassageLink,
  passageLink,
  type PassageLink,
  type PassageLinkAddress,
} from "./passage-link.ts";

interface Case extends Pick<PassageLink, "server" | "workspace" | "project" | "stream"> {
  name: string;
  at: PassageLinkAddress;
  link: string;
}

// The links Go writes and reads (core/passage/link_test.go).
const cases: Case[] = JSON.parse(
  readFileSync(new URL("../../../core/passage/testdata/links.json", import.meta.url), "utf8"),
);

describe("a passage link", () => {
  it("has cases", () => {
    expect(cases.length).toBeGreaterThan(0);
  });

  it.each(cases)(
    "$name: is written as Go writes it, and read back",
    ({ name: _, at, link, ...on }) => {
      const passage: PassageLink = { ...on, ...at };
      expect(passageLink(passage)).toBe(link);
      expect(parsePassageLink(link)).toEqual(passage);
    },
  );

  it("reads as a path, as a page has it", () => {
    const at = parsePassageLink("/acme/p/p1/s/main/at/docs/a%20b.md?block=u-1#words=vær+og+vind");
    expect(at).toEqual({
      server: "",
      workspace: "acme",
      project: "p1",
      stream: "main",
      doc: "docs/a b.md",
      block: "u-1",
      words: "vær og vind",
    });
  });

  it("puts the words in the fragment and nowhere else", () => {
    const link = passageLink({
      server: "https://x.example",
      workspace: "w",
      project: "p1",
      stream: "main",
      doc: "a.md",
      block: "u-1",
      words: "hemmelig pris",
      occurrence: 2,
    });
    const url = new URL(link);
    expect(decodeURIComponent(url.hash)).toContain("hemmelig pris");
    expect(url.pathname + url.search).toBe("/w/p/p1/s/main/at/a.md?block=u-1");
  });

  it("names the main stream when none is given, and one slash after the server", () => {
    const at = { workspace: "w", project: "p1", stream: "", doc: "a.md" };
    expect(passageLink({ server: "https://x.example/", ...at })).toBe(
      "https://x.example/w/p/p1/s/main/at/a.md",
    );
    expect(passageLink({ server: "", ...at })).toBe("");
    expect(passageLink({ server: "https://x.example", ...at, doc: "" })).toBe("");
  });

  it.each([
    "",
    "docs/guide.md#u-1",
    "https://x.example/",
    "https://x.example/w/p/p1/s/main/read/a.md",
    "https://x.example/w/p/p1/s/main/at/",
    "https://x.example/w/p/p1/s/main/at/a%zz.md",
    "https://x.example/w/p/p1/s/main/at/a.md#words=hello",
    "https://x.example/w/p/p1/s/main/at/a.md?block=u-1#occurrence=2",
    "https://x.example/w/p/p1/s/main/at/a.md?block=u-1#words=x&occurrence=two",
    "https://x.example/w/p/p1/s/main/at/a.md?block=u-1#words=%zz",
  ])("refuses %s", (link) => {
    expect(parsePassageLink(link)).toBeUndefined();
  });

  it("knows its path whatever follows it", () => {
    expect(isPassagePath("/w/p/p1/s/main/at/docs/a.md")).toBe(true);
    expect(isPassagePath("/w/p/p1/s/main/read/docs/a.md")).toBe(false);
    expect(isPassagePath("/w/p/p1/s/main/attic/a.md")).toBe(false);
    expect(isPassagePath("/w/p/p1/s/main/at/")).toBe(true);
    expect(isPassagePath("/w/p/p1/s/main/at/a%zz.md")).toBe(true);
  });
});
