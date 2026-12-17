/**
 * The compiled CLDR plural rules the runtime uses in place of
 * `Intl.PluralRules`, which Hermes does not have. Node carries full ICU, so
 * its `Intl.PluralRules` is the reference the rules are checked against.
 */
import { afterEach, describe, expect, it } from "vite-plus/test";

import { pluralCategory, resolveICU } from "../src/runtime/icu.ts";
import { pluralKeyFor, pluralKeysFor } from "../src/runtime/plural.tsx";
import { cldrPluralCategories, cldrPluralCategory } from "../src/runtime/plural-rules.ts";
import { CARDINAL_LOCALES, ORDINAL_LOCALES } from "../src/runtime/plural-rules.data.ts";

const realPluralRules = Intl.PluralRules;

afterEach(() => {
  Object.defineProperty(Intl, "PluralRules", { value: realPluralRules, configurable: true });
});

/** Runs `fn` as Hermes would: with no `Intl.PluralRules` at all. */
function withoutIntlPluralRules<T>(fn: () => T): T {
  Object.defineProperty(Intl, "PluralRules", { value: undefined, configurable: true });
  try {
    return fn();
  } finally {
    Object.defineProperty(Intl, "PluralRules", { value: realPluralRules, configurable: true });
  }
}

/**
 * The languages a table has rules for. `und`, CLDR's root, is left out: Intl
 * answers for it with the default locale's rules, and it is checked apart.
 */
function locales(list: string): string[] {
  return list.split(" ").filter((l, k) => k % 2 === 0 && l !== "und");
}

const SAMPLES = [
  ...Array.from({ length: 230 }, (_, k) => k),
  1000,
  1001,
  1002,
  1011,
  1012,
  1000000,
  2000000,
  0.5,
  1.5,
  2.1,
  3.25,
  11.7,
  -1,
  -2,
  -5,
];

describe("the compiled CLDR rules", () => {
  // The rules are generated from the CLDR release Node's ICU carries
  // (process.versions.cldr), so the two agree for every language.
  it.each(locales(CARDINAL_LOCALES))("agree with Intl.PluralRules for %s cardinals", (locale) => {
    expect(realPluralRules.supportedLocalesOf([locale])).toHaveLength(1);
    const reference = new realPluralRules(locale);
    for (const n of SAMPLES) {
      expect([n, cldrPluralCategory(n, locale)]).toEqual([n, reference.select(n)]);
    }
  });

  it.each(locales(ORDINAL_LOCALES))("agree with Intl.PluralRules for %s ordinals", (locale) => {
    expect(realPluralRules.supportedLocalesOf([locale])).toHaveLength(1);
    const reference = new realPluralRules(locale, { type: "ordinal" });
    for (const n of SAMPLES.filter((s) => Number.isInteger(s))) {
      expect([n, cldrPluralCategory(n, locale, true)]).toEqual([n, reference.select(n)]);
    }
  });

  it.each(locales(CARDINAL_LOCALES))("name the cardinal categories of %s", (locale) => {
    const reference = new realPluralRules(locale).resolvedOptions().pluralCategories;
    expect([...cldrPluralCategories(locale)].sort()).toEqual([...reference].sort());
  });

  it.each(locales(ORDINAL_LOCALES))("name the ordinal categories of %s", (locale) => {
    const reference = new realPluralRules(locale, { type: "ordinal" }).resolvedOptions()
      .pluralCategories;
    expect([...cldrPluralCategories(locale, true)].sort()).toEqual([...reference].sort());
  });

  it("lists categories in CLDR order with other last", () => {
    expect(cldrPluralCategories("pl")).toEqual(["one", "few", "many", "other"]);
    expect(cldrPluralCategories("ar")).toEqual(["zero", "one", "two", "few", "many", "other"]);
    expect(cldrPluralCategories("ja")).toEqual(["other"]);
    expect(cldrPluralCategories("nb-NO")).toEqual(["one", "other"]);
  });

  it("gives the root locale only the other form", () => {
    expect(cldrPluralCategory(1, "und")).toBe("other");
    expect(cldrPluralCategory(1, "und", true)).toBe("other");
  });

  it("reads a region's own rules before its language's", () => {
    expect(cldrPluralCategory(0, "pt-BR")).toBe("one");
    expect(cldrPluralCategory(0, "pt-PT")).toBe("other");
    expect(cldrPluralCategory(0, "pt_pt")).toBe("other");
  });

  it("uses a language's rules for a regional tag", () => {
    expect(cldrPluralCategory(3, "pl-PL")).toBe("few");
    expect(cldrPluralCategory(1, "nb-NO")).toBe("one");
  });

  it("uses the English rules for a language CLDR does not know", () => {
    expect(cldrPluralCategory(1, "xx")).toBe("one");
    expect(cldrPluralCategory(0, "xx")).toBe("other");
  });

  it("answers other for a value that is not a finite number", () => {
    expect(cldrPluralCategory(Number.NaN, "pl")).toBe("other");
    expect(cldrPluralCategory(Number.POSITIVE_INFINITY, "en")).toBe("other");
  });
});

describe("plural forms without Intl.PluralRules", () => {
  const files = "{count, plural, one {# plik} few {# pliki} many {# plików} other {# pliku}}";

  it("chooses Polish forms", () => {
    withoutIntlPluralRules(() => {
      expect(resolveICU(files, { count: 1 }, "pl")).toBe("1 plik");
      expect(resolveICU(files, { count: 3 }, "pl")).toBe("3 pliki");
      expect(resolveICU(files, { count: 22 }, "pl")).toBe("22 pliki");
      expect(resolveICU(files, { count: 5 }, "pl")).toBe("5 plików");
      expect(resolveICU(files, { count: 12 }, "pl")).toBe("12 plików");
      expect(resolveICU(files, { count: 1.5 }, "pl")).toBe("1,5 pliku");
    });
  });

  it("chooses Norwegian Bokmål forms", () => {
    const msg = "{count, plural, one {# fil} other {# filer}}";
    withoutIntlPluralRules(() => {
      expect(resolveICU(msg, { count: 1 }, "nb")).toBe("1 fil");
      expect(resolveICU(msg, { count: 0 }, "nb")).toBe("0 filer");
      expect(resolveICU(msg, { count: 2 }, "nb")).toBe("2 filer");
    });
  });

  it("chooses the one Japanese form", () => {
    const msg = "{count, plural, one {one} other {# 件}}";
    withoutIntlPluralRules(() => {
      expect(resolveICU(msg, { count: 1 }, "ja")).toBe("1 件");
      expect(resolveICU(msg, { count: 7 }, "ja")).toBe("7 件");
    });
  });

  it("chooses English ordinals", () => {
    const msg = "{n, selectordinal, one {#st} two {#nd} few {#rd} other {#th}}";
    withoutIntlPluralRules(() => {
      expect(resolveICU(msg, { n: 1 }, "en")).toBe("1st");
      expect(resolveICU(msg, { n: 22 }, "en")).toBe("22nd");
      expect(resolveICU(msg, { n: 13 }, "en")).toBe("13th");
    });
  });

  it("gives <Plural> and an ICU template the same form for every count", () => {
    withoutIntlPluralRules(() => {
      for (const locale of ["en", "nb", "pl", "ja", "ar", "fr"]) {
        for (const n of [0, 1, 2, 3, 5, 11, 22, 100, 101, 1.5]) {
          expect([locale, n, pluralKeyFor(n, locale)]).toEqual([
            locale,
            n,
            pluralCategory(n, locale),
          ]);
        }
      }
    });
  });

  it("names only forms pluralKeyFor can choose", () => {
    withoutIntlPluralRules(() => {
      for (const locale of ["en", "fr", "pl", "ar", "ja"]) {
        const keys = pluralKeysFor(locale);
        for (const n of SAMPLES) expect(keys).toContain(pluralKeyFor(n, locale));
      }
    });
  });

  it("gives English 0 the other form in both", () => {
    withoutIntlPluralRules(() => {
      expect(pluralKeyFor(0, "en")).toBe("other");
      expect(pluralCategory(0, "en")).toBe("other");
      expect(pluralKeyFor(0, "ar")).toBe("zero");
    });
  });
});
