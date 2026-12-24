import { describe, expect, it } from "vite-plus/test";
import cases from "../../../core/model/testdata/character-references.json";
import names from "../../../core/model/testdata/html-character-names.json";
import { referenceWord } from "./character-reference.ts";
import { placeholderWord } from "./code-display.ts";
import { shown } from "./shown.ts";

describe("a character reference", () => {
  // The same cases as model.PlaceholderWord, so that a page and the server agree.
  it.each(cases)("$name", ({ type, sub_type: subType, data, word }) => {
    expect(placeholderWord({ type, subType, data })).toBe(word);
  });

  // Go decodes the names with a table of its own, and its test reads this file.
  it("knows every name of the HTML standard", () => {
    const wrong = Object.entries(names).filter(
      ([name, chars]) => referenceWord(`&${name};`) !== shown(chars),
    );
    expect(wrong).toEqual([]);
  });

  it("is the whole of a code's data", () => {
    for (const data of [undefined, "", "&", "&amp", "a &amp; b", "<br/>", "{name}"]) {
      expect(referenceWord(data)).toBeUndefined();
    }
  });
});
