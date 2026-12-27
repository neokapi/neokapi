import { describe, expect, it } from "vite-plus/test";
import { hasWord, searchWords } from "./searchWords";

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
