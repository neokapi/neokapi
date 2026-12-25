import { describe, expect, it } from "vite-plus/test";
import type { QueueEntry } from "@neokapi/project-screens";
import {
  changeAddress,
  entryAt,
  itemAddress,
  questionAddress,
  reviewSearch,
  sourceAddress,
} from "./review-address";

const place = { project: "p1", stream: "main", line: "" };

describe("the address of an item of the queue", () => {
  const entries: [string, QueueEntry][] = [
    ["change:cs-1", { id: "cs-1", kind: "change", line: "" }],
    ["question:q:1", { ...place, id: "q:1", kind: "suggestion" }],
    ["source:s-1", { ...place, id: "s-1", kind: "source" }],
    ["conflict:cf-1", { ...place, id: "cf-1", kind: "conflict" }],
    [
      "term:c-1",
      {
        ...place,
        id: "c-1",
        kind: "suggestion",
        term: { item: { kind: "concept", id: "c-1" }, text: "" },
      },
    ],
    [
      "term:c-1/de",
      {
        ...place,
        id: "c-1/de",
        kind: "suggestion",
        term: { item: { kind: "term_proposal", id: "c-1/de" }, text: "" },
      },
    ],
    [
      "suggested:0op1",
      {
        ...place,
        id: "0op1",
        kind: "suggestion",
        term: { item: { kind: "op", id: "0op1" }, text: "" },
      },
    ],
    [
      "translation:u-a::b::de",
      {
        ...place,
        id: "u-a::b::de",
        kind: "translation",
        block_id: "u-a::b",
        locale: "de",
      },
    ],
  ];

  it.each(entries)("%s opens the entry it was made from", (address, entry) => {
    expect(itemAddress(entry)).toBe(address);
    expect(entryAt(address, "p1", "main")).toEqual(entry);
  });

  it("needs the project for all but a change", () => {
    for (const [address, entry] of entries) {
      expect(!!entryAt(address, undefined, "main")).toBe(entry.kind === "change");
    }
  });

  it("opens a rule from corrections only while the queue holds it", () => {
    expect(entryAt("correction:3", "p1", "main")).toBeUndefined();
  });

  it.each(["", "change", "change:", ":cs-1", "translation:u-a", "nothing:1"])(
    "names nothing for %j",
    (item) => {
      expect(entryAt(item, "p1", "main")).toBeUndefined();
    },
  );

  it("is the one other pages link to", () => {
    expect(changeAddress("cs-1")).toBe("change:cs-1");
    expect(sourceAddress("s-1")).toBe("source:s-1");
    expect(questionAddress("suggested:op-1")).toBe("question:op-1");
    expect(questionAddress("conflict:op-1")).toBe("question:op-1");
  });
});

describe("the search of the review page", () => {
  it("keeps what it knows and leaves the rest out", () => {
    expect(
      reviewSearch({
        kind: "translation",
        locale: "de",
        document: "docs/a.md",
        assigned: "me",
        written: "agent",
        item: "change:1",
        of: "p1",
        pinned: "pin",
        proposals: true,
        other: "x",
      }),
    ).toEqual({
      kind: "translation",
      locale: "de",
      document: "docs/a.md",
      assigned: "me",
      written: "agent",
      item: "change:1",
      of: "p1",
      pinned: "pin",
    });
    expect(reviewSearch({ kind: "rules", assigned: "you", written: "x", locale: "" })).toEqual({});
  });

  it("tells the documents in no collection from every document", () => {
    expect(reviewSearch({ collection: "" })).toEqual({ collection: "" });
    expect(reviewSearch({})).toEqual({});
  });

  it("reads a document whose name is a number", () => {
    expect(reviewSearch({ document: 404 })).toEqual({ document: "404" });
  });
});
