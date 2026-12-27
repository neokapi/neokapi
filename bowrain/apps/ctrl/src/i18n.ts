import { setTranslations } from "@neokapi/i18n-react/runtime";

/**
 * Activates the UI locale the person picked in the Bowrain app, which stores it
 * under the same key. A text without a translation, or a file that does not
 * load, leaves the English source.
 */
export async function applyStoredLocale(): Promise<void> {
  const locale = localStorage.getItem("bowrain.ui-locale");
  if (!locale || locale === "en") return;
  try {
    // The file has the same name in every deployment, and the CDN sends it with
    // a header that keeps it in the browser for a year. With "no-cache" the
    // browser checks for a new version each time. An unchanged file is not sent
    // again.
    const response = await fetch(`/translations/${locale}.json`, { cache: "no-cache" });
    setTranslations(locale, await response.json());
  } catch {
    // The English texts stay.
  }
}
