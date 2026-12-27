import { setTranslations } from "@neokapi/i18n-react/runtime";

/** The longest time the first page is held back for the texts of its locale. */
const TEXTS_LIMIT_MS = 2_000;

/**
 * Activates the UI locale the person picked in the Bowrain app, which stores it
 * under the same key. A text without a translation, or a file that does not
 * load, leaves the English source. The returned promise resolves after the time
 * limit at the latest, and pages opened after the file has loaded use its texts.
 */
export async function applyStoredLocale(): Promise<void> {
  const locale = localStorage.getItem("bowrain.ui-locale");
  if (!locale || locale === "en") return;
  const limit = new Promise<void>((resolve) => setTimeout(resolve, TEXTS_LIMIT_MS));
  await Promise.race([loadTexts(locale), limit]);
}

async function loadTexts(locale: string): Promise<void> {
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
