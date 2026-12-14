// UI text through @neokapi/i18n-react. The Metro transform (metro.config.js)
// rewrites the text in a screen's JSX, and each t("…") call, into lookups by
// key; this module activates the dictionary those lookups read, before the
// first render. A screen not yet moved off react-i18next (lib/i18n.ts) is
// unaffected.
//
// The dictionaries are translations/<lang>.json, compiled from the catalogs
// the dogfood recipe converges, and every one present at build time is
// bundled. A dictionary is validated before it is activated, and the last one
// that passed is kept on the device, so a broken dictionary in an update
// leaves the person with the previous text rather than a screen that cannot
// render. English is the source: it needs no dictionary.
import {
  acceptTranslations,
  negotiateLocale,
  setTranslations,
  type AcceptResult,
  type LastGoodStore,
} from "@neokapi/i18n-react/runtime";
import { getLocales } from "expo-localization";
import Storage from "expo-sqlite/kv-store";

export const SOURCE_LOCALE = "en";

const KEY_PREFIX = "bowrain.translations.";

/** The dictionaries bundled with this build, by locale. */
export function bundledDictionaries(): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  // Metro's require.context lists the dictionaries at bundle time; the call
  // has to be spelled out for Metro to see it. Jest has no require.context,
  // and tests read the source text.
  if (typeof require.context !== "function") return out;
  const files = require.context("../../translations", false, /\.json$/);
  for (const key of files.keys()) {
    out[key.replace(/^\.\//, "").replace(/\.json$/, "")] = files(key);
  }
  return out;
}

/** The last dictionary that passed, kept in the device's key-value store. */
export const lastGoodStore: LastGoodStore = {
  read: (locale) => Storage.getItemSync(KEY_PREFIX + locale),
  write: (locale, json) => Storage.setItemSync(KEY_PREFIX + locale, json),
};

/** The device's languages, most preferred first. */
export function deviceLocales(): string[] {
  return getLocales().map((l) => l.languageTag);
}

/**
 * Activates the dictionary for the device's language. Returns which locale it
 * chose and what was activated, so a caller can report a refused dictionary.
 */
export function activateTranslations(
  preferred: readonly string[] = deviceLocales(),
  dictionaries: Record<string, unknown> = bundledDictionaries(),
  store: LastGoodStore = lastGoodStore,
): { locale: string; result: AcceptResult } {
  const available = [SOURCE_LOCALE, ...Object.keys(dictionaries)];
  const locale = negotiateLocale(preferred, available, SOURCE_LOCALE);
  if (locale === SOURCE_LOCALE) {
    setTranslations(locale, {}, { syncDocumentLocale: false });
    return { locale, result: { source: "loaded" } };
  }
  const result = acceptTranslations(locale, dictionaries[locale], {
    store,
    syncDocumentLocale: false,
  });
  return { locale, result };
}

const { locale, result } = activateTranslations();
if (result.source !== "loaded" && __DEV__) {
  console.warn(
    `[translations] the ${locale} dictionary was refused (${result.reason}); ` +
      (result.source === "last-good" ? "showing the last good one." : "showing English."),
  );
}
