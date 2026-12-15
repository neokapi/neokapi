import { afterEach, describe, expect, it } from "vitest";
import { getStoredUILocale, UI_LOCALE_STORAGE_KEY } from "./i18n";

describe("getStoredUILocale", () => {
  afterEach(() => window.localStorage.clear());

  it.each(["en", "nb", "qps", "qpa"])("keeps a stored %s", (locale) => {
    window.localStorage.setItem(UI_LOCALE_STORAGE_KEY, locale);
    expect(getStoredUILocale()).toBe(locale);
  });

  it("falls back to English for a locale the app does not offer", () => {
    window.localStorage.setItem(UI_LOCALE_STORAGE_KEY, "xx");
    expect(getStoredUILocale()).toBe("en");
  });
});
