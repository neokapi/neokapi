/**
 * Lists, joined the way the UI language joins them.
 *
 * "A, B and C" in English is "A, B og C" in Norwegian and "A、B、C" in
 * Japanese, so a surface that shows several names or counts in one line asks
 * `Intl.ListFormat` rather than joining with ", ". The UI language is resolved
 * the way `formatWhen` resolves it: the caller's, else what
 * `syncDocumentLocale` wrote onto `<html lang>`, else English.
 *
 * `conjunction` reads "A, B and C", `disjunction` "A, B or C", and `unit` a
 * plain enumeration ("3 suggestions, 2 corrections") for measures and
 * identifiers that carry no "and".
 */

import { uiLocaleTag } from "./locale-name";

/** How the items relate to each other. */
export type ListKind = "conjunction" | "disjunction" | "unit";

/** How a list should be joined. */
export interface FormatListOptions {
  /** Language to join the list in. Defaults to the UI language. */
  uiLocale?: string;
  /** Defaults to `conjunction`. */
  type?: ListKind;
}

interface ListFormatter {
  format: (items: string[]) => string;
}

type ListFormatConstructor = new (
  locale: string,
  options: { type: ListKind; style: "long" | "short" | "narrow" },
) => ListFormatter;

// One formatter per language and kind. `null` records a runtime that rejected
// the request, so a broken environment is asked once rather than on every
// render.
const formatters = new Map<string, ListFormatter | null>();

function formatterFor(locale: string, type: ListKind): ListFormatter | null {
  const key = `${locale}|${type}`;
  const cached = formatters.get(key);
  if (cached !== undefined) return cached;
  // The package's lib predates Intl.ListFormat; every supported runtime has it.
  const ListFormat = (Intl as unknown as { ListFormat?: ListFormatConstructor }).ListFormat;
  let made: ListFormatter | null = null;
  try {
    if (ListFormat) {
      made = new ListFormat(locale, { type, style: type === "unit" ? "short" : "long" });
    }
  } catch {
    made = null;
  }
  formatters.set(key, made);
  return made;
}

/** Join `items` the way the UI language lists them, leaving out empty ones. */
export function formatList(
  items: readonly (string | null | undefined)[],
  options: FormatListOptions = {},
): string {
  const list = items.filter((item): item is string => !!item);
  if (list.length <= 1) return list[0] ?? "";
  const locale = options.uiLocale?.trim() || uiLocaleTag();
  const formatter = formatterFor(locale, options.type ?? "conjunction");
  if (formatter) {
    try {
      return formatter.format(list);
    } catch {
      // fall through to the plain join
    }
  }
  return list.join(", ");
}
