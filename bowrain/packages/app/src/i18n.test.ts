import { __t, setTranslations } from "@neokapi/i18n-react/runtime";
import { afterEach, describe, expect, it, vi } from "vitest";
import { applyUILocale, getStoredUILocale, UI_LOCALE_STORAGE_KEY } from "./i18n";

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

describe("applyUILocale", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    setTranslations("en", {});
  });

  it("loads a changed file that the browser has in its cache", async () => {
    // The file has the same name in every deployment, and the CDN sends it with
    // a header that keeps it in the browser for a year.
    const server = { key: "Priser" };
    let kept: string | undefined;
    vi.stubGlobal("fetch", async (_url: string, init?: RequestInit) => {
      if (kept === undefined || init?.cache === "no-cache") kept = JSON.stringify(server);
      return new Response(kept);
    });
    await applyUILocale("nb");
    server.key = "Prisliste";
    await applyUILocale("nb");
    expect(__t("key", "Pricing")).toBe("Prisliste");
  });
});
