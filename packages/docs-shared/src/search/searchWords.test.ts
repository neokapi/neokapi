import { describe, expect, it } from "vite-plus/test";
import { hasWord, searchWords, titleFirst } from "./searchWords";

describe("searchWords", () => {
  it.each([
    ["how do I add a language?", "add language"],
    ["  review   rules ", "review rules"],
    ["What is it", "What is it"],
    ["import a Glossary", "import terms"],
    ["", ""],
  ])("searches %j as %j", (typed, want) => {
    expect(searchWords(typed)).toBe(want);
  });
});

describe("hasWord", () => {
  it.each([
    ["the <mark>language</mark> of", "languages", true],
    ["run <mark>--no-cache</mark>", "no-cache", true],
    ["<mark>-q,</mark> --brief", "qqqqzzzz", false],
    ["<mark>add</mark> a file", "add language", true],
    ["no mark here", "file", false],
  ])("%j for %j: %s", (excerpt, query, want) => {
    expect(hasWord(excerpt, query)).toBe(want);
  });
});

describe("titleFirst", () => {
  it.each([
    ["install", ["kapi plugin install", "Installation"], ["Installation", "kapi plugin install"]],
    [
      "redaction",
      ["Redaction reference", "Redact tool", "Redaction"],
      ["Redaction", "Redaction reference", "Redact tool"],
    ],
    // The filler words of a title count as little as those of the search.
    [
      searchWords("review on my phone"),
      ["Troubleshooting", "Review", "Review on your phone"],
      ["Review on your phone", "Troubleshooting", "Review"],
    ],
    ["add language", ["Files and languages", "Terms"], ["Files and languages", "Terms"]],
  ])("orders the results of %j", (query, titles, want) => {
    const results = titles.map((title) => ({ title }));
    expect(titleFirst(results, query).map((result) => result.title)).toEqual(want);
  });
});
