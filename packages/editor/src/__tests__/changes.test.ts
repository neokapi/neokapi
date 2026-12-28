import { describe, expect, it } from "vite-plus/test";

import type { ChangeOp, ChangeResult, OpResult, Passage } from "@neokapi/contract-types";

import {
  changeSet,
  decideOp,
  rebaseOps,
  refusalMessage,
  shownText,
  staleRefusal,
  wordsInPlainText,
} from "../changes";

describe("wordsInPlainText", () => {
  it.each([
    {
      name: "words in plain text",
      text: "Please utilize the dashboard",
      words: "utilize",
      want: true,
    },
    {
      name: "words beside a code",
      text: 'Please utilize <x id="1"/>the dashboard<x id="/1"/>',
      words: "utilize",
      want: true,
    },
    {
      name: "words inside a code's span",
      text: 'Please <x id="1"/>utilize the<x id="/1"/> dashboard',
      words: "utilize the",
      want: true,
    },
    {
      name: "words with a link among them",
      text: 'First read the <x id="1"/>setup guide<x id="/1"/> carefully.',
      words: "read the setup guide",
      want: false,
    },
    {
      name: "words with a placeholder among them",
      text: 'You have <x id="1/"/> items',
      words: "have  items",
      want: false,
    },
    {
      name: "words once in plain text and once across a code",
      text: 'use the gadget, use <x id="1"/>the gadget<x id="/1"/>',
      words: "use the gadget",
      want: false,
    },
    {
      name: "words that are gone",
      text: "Please use the dashboard",
      words: "utilize",
      want: false,
    },
    { name: "no words", text: "Please utilize the dashboard", words: "", want: false },
  ])("$name", ({ text, words, want }) => {
    expect(wordsInPlainText(text, words)).toBe(want);
  });
});

describe("decideOp", () => {
  // A held-back draft reads as absent; the decision names it so, never "*", so a
  // file written meanwhile refuses it rather than taking it.
  it.each([
    { rev: "r:0123456789abcdef", want: "r:0123456789abcdef" },
    { rev: "absent", want: "absent" },
  ])("names the revision $rev read", ({ rev, want }) => {
    const at = { doc: "src/en.json", block: "title", edition: "nl" };
    const op = decideOp(at, { rev }, "establish");
    expect(op).toEqual({
      op: "decide",
      at: { doc: "src/en.json", block: "title", edition: "nl" },
      if_match: want,
      outcome: "establish",
    });
  });
});

describe("a decision beside an original", () => {
  const at = { doc: "src/en.json", block: "title", edition: "nl" };

  it("is held to that original, and one that showed none is not", () => {
    const beside = decideOp(at, { rev: "r:1", basis: "r:0" }, "establish");
    expect(changeSet([beside], { note: "Fine" })).toEqual({
      ops: [{ op: "decide", at, if_match: "r:1", basis: "r:0", outcome: "establish" }],
      note: "Fine",
      require_basis: true,
    });
    const alone = decideOp(at, { rev: "r:1" }, "establish");
    expect(changeSet([alone])).toEqual({ ops: [alone] });
  });

  it("names the texts a document shows", () => {
    const passage = (edition?: string) =>
      ({
        ref: { doc: at.doc, block: at.block, ...(edition && { edition }) },
        units: [
          { ref: { block: "intro" }, source: { rev: "r:8" }, edition: { rev: "r:9" } },
          { ref: { block: at.block }, source: { rev: "r:0" }, edition: { rev: "r:1" } },
        ],
      }) as Passage;
    expect(shownText(passage("nl"))).toEqual({ rev: "r:1", basis: "r:0" });
    expect(shownText(passage())).toEqual({ rev: "r:0" });
    expect(shownText({ ...passage("nl"), units: [] })).toBeUndefined();
  });
});

describe("rebaseOps", () => {
  const save = (block: string, edition: string): ChangeOp => ({
    op: "set_content",
    at: { doc: "messages.json", block, edition },
    if_match: "r:old",
    text: "Hallo",
  });
  const refused = (i: number, block: string): OpResult => ({
    i,
    op: "set_content",
    status: "refused",
    at: { doc: "messages.json", block, edition: "de" },
    error: { code: "stale", message: "moved" },
  });
  const current = { rev: "r:new", text: "Hallo {name}" };
  const revs = (ops: ChangeOp[]) => ops.map((o) => ("if_match" in o ? o.if_match : undefined));

  it("sends the refused operation again on the current revision", () => {
    expect(revs(rebaseOps([save("b1", "de")], { op: refused(0, "b1"), current }))).toEqual([
      "r:new",
    ]);
  });

  // A server answers with the block under its source id.
  it("finds the refused operation by its place when the host renames the block", () => {
    const ops = rebaseOps([save("b0", "de"), save("b1", "de")], {
      op: refused(1, "u-80eb62307a9b1cce"),
      current,
    });
    expect(revs(ops)).toEqual(["r:old", "r:new"]);
  });

  it("leaves an operation on another edition alone", () => {
    expect(revs(rebaseOps([save("b1", "nl")], { op: refused(0, "u-1"), current }))).toEqual([
      "r:old",
    ]);
  });
});

describe("an approval of a translation with a newer one not written yet", () => {
  it("reads as what to do next, and not as a text that changed under the person", () => {
    const refused: ChangeResult = {
      schema: "kapi.change-result/v1",
      status: "refused",
      record: null,
      docs: [],
      ops: [
        {
          i: 0,
          op: "decide",
          status: "refused",
          error: {
            code: "stale",
            subcode: "newer_edition",
            field: "at/edition",
            message: "edition nl of block save was made for an earlier text",
          },
        },
      ],
    };
    expect(staleRefusal(refused)).toBeNull();
    expect(refusalMessage(refused)).toBe(
      "A newer translation is ready, and the file does not have it yet. Write it to the file with `kapi merge`, then review it.",
    );
  });
});
