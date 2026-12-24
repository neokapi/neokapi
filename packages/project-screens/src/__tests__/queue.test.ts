import { describe, expect, it } from "vite-plus/test";
import { entryLine, type QueueEntry } from "../queue";

const suggestion = (over: Partial<QueueEntry>): QueueEntry => ({
  id: "s1",
  kind: "suggestion",
  line: "the server's words",
  ...over,
});
const item = { kind: "term_proposal", id: "c-1" } as const;

describe("the line of an item", () => {
  it.each<[string, Partial<QueueEntry>, string]>([
    [
      "one word for another",
      { term: { item, text: "use", avoid: "utilize" } },
      "Write “use”, not “utilize”",
    ],
    ["a word to leave out", { term: { item, text: "", avoid: "easily" } }, "Avoid “easily”"],
    [
      "a word in another language",
      { term: { item, text: "cart", translation: "kurv" } },
      "Translate “cart” as “kurv”",
    ],
    ["a new term", { term: { item, text: "workbench" } }, "Add “workbench” to the terms"],
    [
      "a change to a term",
      { term: { item, text: "workbench", edit: true } },
      "Change the term “workbench”",
    ],
    [
      "several terms at once",
      { term: { item, text: "workbench", more: 2 } },
      "Add “workbench” and 2 more terms",
    ],
    [
      "a change to several terms",
      { term: { item, text: "workbench", edit: true, more: 1 } },
      "Change “workbench” and 1 more term",
    ],
    [
      "a change to a term of another project",
      { term: { item, text: "workbench", other_project: true } },
      "Change a term of another project",
    ],
    [
      "a term to remove",
      { term: { item, text: "", removes: "bench" } },
      "Remove “bench” from the terms",
    ],
    [
      "everything a proposal does",
      { term: { item, text: "workbench", removes: "bench", removes_more: 1, links: 2 } },
      "Add “workbench” to the terms · Remove “bench” and 1 more term · Change 2 links between terms",
    ],
    ["links alone", { term: { item, text: "", links: 1 } }, "Change 1 link between terms"],
    [
      "what corrections repeat",
      {
        correction: {
          profile_id: "vp",
          term: "utilize",
          replacement: "use",
          corrections: 4,
          dimension: "vocabulary",
        },
      },
      "Write “use”, not “utilize”",
    ],
    ["an entry that says no more", {}, "the server's words"],
  ])("says %s", (_, over, want) => {
    expect(entryLine(suggestion(over))).toBe(want);
  });
});
