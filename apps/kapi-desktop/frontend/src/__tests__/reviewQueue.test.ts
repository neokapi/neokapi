import { describe, it, expect } from "vite-plus/test";
import { DECIDE_VIEW, DISAGREEMENT } from "@neokapi/project-screens/fixtures";
import {
  countsByLanguage,
  listsQuestions,
  orderTexts,
  questionEntry,
  waitingCounts,
  waitingList,
  type ReviewNarrowing,
} from "../lib/reviewQueue";
import type { ReviewItem, ReviewLanguage } from "../types/api";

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
    expect(questionEntry(DISAGREEMENT).entry.line).toBe("Which one applies? shop");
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

  it("counts the same from the numbers per language as from the texts", () => {
    // The backend sums these over the list it would answer with (ReviewCounts).
    const languages: ReviewLanguage[] = [
      { language: "en", pending: 1, source: true },
      { language: "de", pending: 1 },
      { language: "fr", pending: 2 },
    ];
    expect(countsByLanguage(decisions, languages)).toEqual(
      waitingCounts(decisions, TEXTS, languages, {}),
    );
  });
});
