// UI text through @neokapi/i18n-react. The Metro transform (metro.config.js)
// rewrites the text in a screen's JSX, and each t("…") call, into lookups by
// key; this module activates the dictionary those lookups read, before the
// first render.
//
// The dictionaries are translations/<lang>.json, compiled from the catalogs
// the dogfood recipe converges, and every one present at build time is
// bundled. A dictionary is validated before it is activated, and the last one
// that passed is kept on the device, so a broken dictionary in an update
// leaves the person with the previous text rather than a screen that cannot
// render. English is the source: it needs no dictionary.
//
// The app follows the device's language. A development build can set a
// language of its own on the account screen, which is how the pseudo locales
// (qps, and qpa, which the pseudo-ai provider drafts) are reached. The choice
// is kept on the device and goes ahead of the device's languages.
import {
  acceptTranslations,
  negotiateLocale,
  setTranslations,
  type AcceptResult,
  type LastGoodStore,
} from "@neokapi/i18n-react/runtime";
import { getLocales } from "expo-localization";
import Storage from "expo-sqlite/kv-store";
import { useSyncExternalStore } from "react";

import { catalogLanguageName } from "./labels";
import { localeName } from "./localeName";

export const SOURCE_LOCALE = "en";

/** The pseudo locales a development build offers: classic, and AI-drafted. */
export const PSEUDO_LOCALES = ["qps", "qpa"] as const;

const KEY_PREFIX = "bowrain.translations.";
const LANGUAGE_KEY = "bowrain.ui-language";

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

/** Where the language chosen on the account screen is kept. */
export interface LanguageStore {
  read(): string | null;
  write(locale: string | null): void;
}

export const languageStore: LanguageStore = {
  read: () => Storage.getItemSync(LANGUAGE_KEY),
  write: (locale) => {
    if (locale === null) Storage.removeItemSync(LANGUAGE_KEY);
    else Storage.setItemSync(LANGUAGE_KEY, locale);
  },
};

function readLanguage(store: LanguageStore): string | null {
  try {
    return store.read() || null;
  } catch {
    return null;
  }
}

/** The languages to negotiate: the chosen one first, then the device's. */
export function preferredLocales(
  chosen: string | null,
  device: readonly string[] = deviceLocales(),
): string[] {
  return chosen ? [chosen, ...device] : [...device];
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

function report({ locale, result }: { locale: string; result: AcceptResult }) {
  if (result.source !== "loaded" && __DEV__) {
    console.warn(
      `[translations] the ${locale} dictionary was refused (${result.reason}); ` +
        (result.source === "last-good" ? "showing the last good one." : "showing English."),
    );
  }
}

/** The workspace whose members check the pseudo locales in release builds. */
export const DOGFOOD_WORKSPACE = "bowrain-hq";

/**
 * Whether the account screen offers a choice of language: in a development
 * build, and to a member of the dogfood workspace, who checks the pseudo
 * locales on the released app.
 */
export function offersLanguages(dev: boolean, workspaceSlugs: readonly string[]): boolean {
  return dev || workspaceSlugs.includes(DOGFOOD_WORKSPACE);
}

/**
 * The languages the account screen offers, or an empty list when it offers
 * none. Where languages are offered (see offersLanguages), the list is
 * English, every dictionary the build carries and the pseudo locales. Anyone
 * else sees the list only after choosing one, so they can go back to the
 * device's language.
 */
export function languageChoices(
  offered: boolean,
  chosen: string | null,
  bundled: readonly string[] = Object.keys(bundledDictionaries()),
): string[] {
  if (!offered && !chosen) return [];
  const out = [SOURCE_LOCALE, ...bundled, ...PSEUDO_LOCALES];
  if (chosen) out.push(chosen);
  return [...new Set(out)];
}

const PSEUDO_NAMES: Record<string, string> = {
  qps: "Pseudo English",
  qpa: "Pseudo English (AI)",
};

/**
 * A language's name as the picker shows it: in that language where the
 * runtime has a name for it ("norsk bokmål"), else in the UI language, and the
 * pseudo locales by what they are. A language without any name shows its code.
 */
export function languageName(code: string): string {
  if (code === SOURCE_LOCALE) return "English";
  const pseudo = PSEUDO_NAMES[code];
  if (pseudo) return pseudo;
  return localeName(code, code) ?? catalogLanguageName(code) ?? code;
}

let chosenLanguage = readLanguage(languageStore);
const languageListeners = new Set<() => void>();

/**
 * Keep a language for the app, or null to follow the device, and activate
 * the dictionary that negotiation then picks. Returns that locale. A screen
 * under <NeokapiProvider> renders in it at once.
 */
export function setLanguage(
  locale: string | null,
  store: LanguageStore = languageStore,
  dictionaries: Record<string, unknown> = bundledDictionaries(),
  device: readonly string[] = deviceLocales(),
): string {
  chosenLanguage = locale;
  try {
    store.write(locale);
  } catch {
    // The choice holds for this run; the next start follows what was kept.
  }
  const activated = activateTranslations(preferredLocales(locale, device), dictionaries);
  report(activated);
  for (const l of languageListeners) l();
  return activated.locale;
}

/** The language chosen on the account screen, or null for the device's. */
export function useChosenLanguage(): string | null {
  return useSyncExternalStore(
    (l) => {
      languageListeners.add(l);
      return () => languageListeners.delete(l);
    },
    () => chosenLanguage,
  );
}

report(activateTranslations(preferredLocales(chosenLanguage)));
