// Which way a language is written, from its BCP-47 tag. It holds nothing of a
// browser, so the phone reads it too. text-direction.tsx draws with it.

/** Writing direction of a text run. */
export type TextDirection = "ltr" | "rtl";

/**
 * Right-to-left script subtags (ISO 15924). When a tag carries an explicit
 * script, it decides — `az-Arab` is RTL, `az-Latn` is LTR — regardless of what
 * the language subtag's default script would be.
 */
const RTL_SCRIPTS = new Set([
  "adlm",
  "arab",
  "aran",
  "armi",
  "avst",
  "chrs",
  "cprt",
  "elym",
  "gara",
  "hatr",
  "hebr",
  "hung",
  "khar",
  "lydi",
  "mand",
  "mani",
  "marc",
  "mend",
  "merc",
  "mero",
  "narb",
  "nbat",
  "nkoo",
  "orkh",
  "ougr",
  "palm",
  "phli",
  "phlp",
  "phnx",
  "prti",
  "rohg",
  "samr",
  "sarb",
  "sogd",
  "sogo",
  "syrc",
  "thaa",
  "todr",
  "yezi",
]);

/**
 * Language subtags whose default script is right-to-left (CLDR
 * `characterOrder = right-to-left`). Only consulted when the tag carries no
 * explicit script subtag.
 */
const RTL_LANGUAGES = new Set([
  "aeb", // Tunisian Arabic
  "ar", // Arabic
  "arc", // Aramaic
  "arq", // Algerian Arabic
  "ary", // Moroccan Arabic
  "arz", // Egyptian Arabic
  "azb", // South Azerbaijani
  "bal", // Baluchi
  "bcc", // Southern Balochi
  "bqi", // Bakhtiari
  "brh", // Brahui
  "ckb", // Central Kurdish (Sorani)
  "dv", // Divehi
  "fa", // Persian
  "glk", // Gilaki
  "he", // Hebrew
  "iw", // Hebrew (legacy code)
  "khw", // Khowar
  "ks", // Kashmiri
  "ku", // Kurdish (Sorani-script default in CLDR's ku-Arab; see note below)
  "lrc", // Northern Luri
  "mzn", // Mazanderani
  "nqo", // N'Ko
  "pnb", // Western Punjabi
  "prs", // Dari
  "ps", // Pashto
  "sd", // Sindhi
  "sdh", // Southern Kurdish
  "skr", // Saraiki
  "syr", // Syriac
  "ug", // Uyghur
  "ur", // Urdu
  "uzs", // Southern Uzbek
  "yi", // Yiddish
  "ji", // Yiddish (legacy code)
]);

/**
 * Language subtags that CLDR defaults to a left-to-right script even though a
 * right-to-left variant exists. An explicit script subtag still wins, so this
 * only guards the bare tag (`ku` alone is Kurmanji/Latin in practice).
 */
const LTR_OVERRIDES = new Set(["ku", "kmr"]);

/** Split a BCP-47 tag into its lowercased language and script subtags. */
function subtags(locale: string): { language: string; script?: string } {
  // Accept POSIX-ish separators too — locale ids reach the UI from file names
  // (`messages_ar_EG.properties`) as often as from a recipe.
  const parts = locale
    .trim()
    .replace(/[_@.]/g, "-")
    .split("-")
    .filter((p) => p !== "");
  if (parts.length === 0) return { language: "" };
  const language = parts[0].toLowerCase();
  // BCP-47 is positional: language[-script][-region][-variant…][-extension…],
  // so the script — four alphabetic characters — can only be the subtag
  // immediately after the language. Searching the whole tag instead would let a
  // Unicode extension value masquerade as a script: `en-US-u-nu-arab` asks for
  // Arabic *numerals* in English, and would otherwise resolve as right-to-left.
  const next = parts[1];
  const script = next !== undefined && /^[A-Za-z]{4}$/.test(next) ? next.toLowerCase() : undefined;
  return script ? { language, script } : { language };
}

/**
 * The writing direction for a locale tag. Unknown, empty, and undefined tags
 * resolve to `"ltr"` — the safe default, and what the DOM would do anyway.
 *
 * ```ts
 * localeDirection("ar")        // "rtl"
 * localeDirection("ar-EG")     // "rtl"
 * localeDirection("az-Arab")   // "rtl"  (explicit script wins)
 * localeDirection("he-IL")     // "rtl"
 * localeDirection("pt-BR")     // "ltr"
 * ```
 */
export function localeDirection(locale: string | undefined | null): TextDirection {
  if (!locale) return "ltr";
  const { language, script } = subtags(locale);
  if (script) return RTL_SCRIPTS.has(script) ? "rtl" : "ltr";
  if (LTR_OVERRIDES.has(language)) return "ltr";
  return RTL_LANGUAGES.has(language) ? "rtl" : "ltr";
}

/** True when the locale is written right-to-left. */
export function isRTLLocale(locale: string | undefined | null): boolean {
  return localeDirection(locale) === "rtl";
}
