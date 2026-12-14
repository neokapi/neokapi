/**
 * The runtime's active locale, and the choice of one from a device's
 * preferences.
 *
 * The locale is held here rather than in the store module so that the plural
 * fallback in `plural.tsx` can read it without importing the store, which
 * re-exports it. Neither function touches `document` or `navigator`, so both
 * work the same in a browser, under server rendering and in React Native.
 */

let active = "";

/** The locale of the dictionary `setTranslations` last activated, or "". */
export function activeLocale(): string {
  return active;
}

/** Records the active locale. The store calls this; an application does not. */
export function setActiveLocale(locale: string): void {
  active = locale;
}

/**
 * Picks the locale to load from the ones the person prefers, most preferred
 * first, and the ones the application carries a dictionary for.
 *
 * A preferred tag matches an available one exactly (ignoring case and `_`
 * against `-`), or by its language alone: `nb-NO` loads `nb`, and `pt` loads
 * `pt-BR` when that is the only Portuguese the application carries. The first
 * preference with any match wins, so a person who prefers German to French
 * gets German even when only a regional French matches exactly. When nothing
 * matches, the answer is `fallback`.
 *
 * Pass React Native's `getLocales().map((l) => l.languageTag)` from
 * `expo-localization`, or a browser's `navigator.languages`.
 */
export function negotiateLocale(
  preferred: readonly string[],
  available: readonly string[],
  fallback: string,
): string {
  const norm = (tag: string) => tag.replace(/_/g, "-").toLowerCase();
  const language = (tag: string) => norm(tag).split("-")[0];
  for (const want of preferred) {
    if (!want) continue;
    const exact = available.find((have) => norm(have) === norm(want));
    if (exact) return exact;
    const sameLanguage = available.find((have) => language(have) === language(want));
    if (sameLanguage) return sameLanguage;
  }
  return fallback;
}
