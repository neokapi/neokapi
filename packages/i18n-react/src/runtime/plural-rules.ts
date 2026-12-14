/**
 * CLDR plural rules, without `Intl.PluralRules`.
 *
 * Hermes, the engine React Native runs, has no `Intl.PluralRules`. The rules
 * for every CLDR language are compiled into `plural-rules.data.ts` by
 * `scripts/gen-plural-rules.mjs`, and the runtime chooses a plural form with
 * them on every engine, so a browser and a phone pick the same form for the
 * same count.
 */

import {
  CARDINAL_CATEGORIES,
  CARDINAL_LOCALES,
  CARDINAL_RULES,
  ORDINAL_CATEGORIES,
  ORDINAL_LOCALES,
  ORDINAL_RULES,
} from "./plural-rules.data.ts";

/** A CLDR plural category. */
export type PluralCategory = "zero" | "one" | "two" | "few" | "many" | "other";

/**
 * One compiled rule. The arguments are the CLDR operands of the number: its
 * absolute value, integer digits, visible fraction digit count with and
 * without trailing zeros, the fraction digits with and without trailing
 * zeros, and the compact exponent.
 */
export type PluralRule = (
  n: number,
  i: number,
  v: number,
  w: number,
  f: number,
  t: number,
  e: number,
) => PluralCategory;

function index(list: string): Map<string, number> {
  const out = new Map<string, number>();
  const parts = list.split(" ");
  for (let k = 0; k < parts.length; k += 2) out.set(parts[k].toLowerCase(), Number(parts[k + 1]));
  return out;
}

let cardinal: Map<string, number> | undefined;
let ordinal: Map<string, number> | undefined;

/**
 * The index of the rule for `locale`: the whole tag when CLDR has rules for it
 * (`pt-PT`), then its language (`nb-NO` → `nb`), then English, which is also
 * what `Intl.PluralRules` answers for a locale it does not know.
 */
function ruleIndex(locale: string, isOrdinal: boolean): number {
  const table = isOrdinal
    ? (ordinal ??= index(ORDINAL_LOCALES))
    : (cardinal ??= index(CARDINAL_LOCALES));
  const tag = locale.replace(/_/g, "-").toLowerCase();
  return table.get(tag) ?? table.get(tag.split("-")[0]) ?? table.get("en") ?? 0;
}

function ruleFor(locale: string, isOrdinal: boolean): PluralRule {
  return (isOrdinal ? ORDINAL_RULES : CARDINAL_RULES)[ruleIndex(locale, isOrdinal)];
}

/**
 * The CLDR plural categories `locale` uses, in CLDR order, "other" last: the
 * forms a translation into the language writes.
 */
export function cldrPluralCategories(locale: string, isOrdinal = false): PluralCategory[] {
  const lists = isOrdinal ? ORDINAL_CATEGORIES : CARDINAL_CATEGORIES;
  return lists[ruleIndex(locale, isOrdinal)].split(" ") as PluralCategory[];
}

/** The CLDR plural category of `n` in `locale`. */
export function cldrPluralCategory(n: number, locale: string, isOrdinal = false): PluralCategory {
  if (!Number.isFinite(n)) return "other";
  const abs = Math.abs(n);
  const text = String(abs);
  // A number JavaScript writes with an exponent is either huge, so has no
  // fraction, or tiny, which no plural rule reads past the first digits.
  const dot = text.includes("e") ? -1 : text.indexOf(".");
  const fraction = dot < 0 ? "" : text.slice(dot + 1);
  const i = Math.floor(abs);
  const v = fraction.length;
  const f = v === 0 ? 0 : Number(fraction);
  // JavaScript writes a number without trailing zeros, so w = v and t = f.
  return ruleFor(locale, isOrdinal)(abs, i, v, v, f, f, 0);
}
