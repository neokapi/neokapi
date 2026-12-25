import { describe, it, expect } from "vite-plus/test";
import { DECIDE_VIEW, DISAGREEMENT } from "@neokapi/project-screens/fixtures";
import {
  listsQuestions,
  orderTexts,
  questionEntry,
  stillListed,
  waitingCounts,
  waitingList,
  type ReviewNarrowing,
} from "../lib/reviewQueue";
import type { ReviewItem } from "../types/api";

const text = (locale: string, key: string, more: Partial<ReviewItem> = {}): ReviewItem => ({
  locale,
  file: `${locale}.json`,
  key,
  source: key,
  target: key,
  has_findings: false,
  collection: "App",
  ...more,
});
const ORIGINAL = text("en", "o", { is_source: true, has_findings: undefined });
const TEXTS = [
  ORIGINAL,
  text("fr", "a", { has_findings: true }),
  text("fr", "b"),
  text("de", "c", { collection: "Docs" }),
];
const { decisions } = DECIDE_VIEW;
const keys = (n: ReviewNarrowing) =>
  waitingList(decisions, TEXTS, n).flatMap((w) => (w.text ? w.text.key : []));

describe("what waits in Review", () => {
  it("names a disagreement by its first side", () => {
    expect(questionEntry(DISAGREEMENT).entry.id).toBe(DISAGREEMENT.options[0].id);
  });

  it("says which word a disagreement is about", () => {
    expect(questionEntry(DISAGREEMENT).entry.line).toBe("Which one holds? shop");
  });

  it("orders the original first, then the languages as the app lists them, findings first", () => {
    const languages = [{ language: "fr" }, { language: "de" }] as never;
    const shuffled = [
      text("de", "z"),
      text("fr", "b"),
      text("fr", "c", { has_findings: true }),
      ORIGINAL,
    ];
    expect(orderTexts(shuffled, languages).map((it) => it.key)).toEqual(["o", "c", "b", "z"]);
  });

  it("narrows a language to its translations, and leaves the rest", () => {
    expect(keys({ locale: "de" })).toEqual(["o", "c"]);
    expect(listsQuestions({ locale: "de" })).toBe(true);
    expect(keys({ kind: "translation", locale: "de" })).toEqual(["c"]);
  });

  it("narrows a collection and the findings to texts, which no suggestion is", () => {
    expect(keys({ collection: "App" })).toEqual(["o", "a", "b"]);
    expect(listsQuestions({ collection: "App" })).toBe(false);
    expect(keys({ kind: "translation", findings: "with" })).toEqual(["a"]);
    expect(keys({ kind: "translation", findings: "without" })).toEqual(["b", "c"]);
  });

  it("counts for each kind what choosing it lists", () => {
    for (const n of [
      {},
      { locale: "fr" },
      { collection: "App" },
      { kind: "translation", findings: "without" },
    ] satisfies ReviewNarrowing[]) {
      for (const { kind, waiting } of waitingCounts(decisions, TEXTS, [], n).kinds) {
        expect(waitingList(decisions, TEXTS, { ...n, kind })).toHaveLength(waiting);
      }
    }
    expect(waitingCounts(decisions, TEXTS, [], { locale: "fr" }).languages).toEqual([
      { locale: "de", waiting: 1 },
      { locale: "fr", waiting: 2 },
    ]);
  });
});

describe("whether a text still reads as its row lists it", () => {
  it.each([
    ["the same words, spaced otherwise", "a  b\nc", "a b c", true],
    ["another text", "a b d", "a b c", false],
    ["a long text cut short", "a long text that goes on", "a long text…", true],
    ["a text cut inside a character", "caf\u00e9 au lait", "caf\ufffd…", true],
    ["another long text", "some other text", "a long text…", false],
    ["a text no row shows", "a", undefined, false],
    ["a row that shows nothing", "a", "…", false],
  ])("%s", (_, now, listed, answer) => {
    expect(stillListed(now, listed)).toBe(answer);
  });
});
