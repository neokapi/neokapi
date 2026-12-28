// The dictionary the app activates at start-up: the device's language chosen
// among the bundled dictionaries, and a dictionary that fails validation kept
// out in favour of the last good one.
import { __t, type LastGoodStore } from "@neokapi/i18n-react/runtime";

import {
  activateTranslations,
  languageChoices,
  languageName,
  offersLanguages,
  preferredLocales,
  setLanguage,
  type LanguageStore,
} from "../lib/translations";
import * as phoneNames from "../lib/localeName";

function memoryStore(initial: Record<string, string> = {}): LastGoodStore & {
  data: Record<string, string>;
} {
  const data = { ...initial };
  return {
    data,
    read: (locale) => data[locale] ?? null,
    write: (locale, json) => {
      data[locale] = json;
    },
  };
}

describe("activateTranslations", () => {
  it("loads the dictionary of the device's language and keeps it", () => {
    const store = memoryStore();
    const { locale, result } = activateTranslations(
      ["nb-NO", "en-US"],
      { nb: { "3Wl78Vm5ZgZ": "Logg inn" } },
      store,
    );
    expect(locale).toBe("nb");
    expect(result).toEqual({ source: "loaded" });
    expect(__t("3Wl78Vm5ZgZ", "Sign in")).toBe("Logg inn");
    expect(JSON.parse(store.data.nb)).toEqual({ "3Wl78Vm5ZgZ": "Logg inn" });
  });

  it("shows English for a language the build carries no dictionary for", () => {
    const { locale } = activateTranslations(["de-DE"], { nb: {} }, memoryStore());
    expect(locale).toBe("en");
    expect(__t("3Wl78Vm5ZgZ", "Sign in")).toBe("Sign in");
  });

  it("keeps the last good dictionary when an update brings a broken one", () => {
    const store = memoryStore({ nb: JSON.stringify({ "3Wl78Vm5ZgZ": "Logg inn" }) });
    const { result } = activateTranslations(
      ["nb-NO"],
      { nb: { "3Wl78Vm5ZgZ": { one: "Logg inn" } } },
      store,
    );
    expect(result).toEqual({
      source: "last-good",
      reason: "value of 3Wl78Vm5ZgZ is object, not text",
    });
    expect(__t("3Wl78Vm5ZgZ", "Sign in")).toBe("Logg inn");
  });
});

// A development build, or a member of the dogfood workspace, can set the app's
// language on the account screen, which is how the pseudo locales are reached. The choice goes ahead of the device's.
describe("the chosen language", () => {
  function languageMemory(initial: string | null = null) {
    const s = {
      value: initial,
      read: () => s.value,
      write: (locale: string | null) => {
        s.value = locale;
      },
    };
    return s satisfies LanguageStore;
  }

  it("goes ahead of the device's languages", () => {
    expect(preferredLocales("qpa", ["nb-NO", "en-US"])).toEqual(["qpa", "nb-NO", "en-US"]);
    expect(preferredLocales(null, ["nb-NO"])).toEqual(["nb-NO"]);
  });

  it("is offered in a development build, with the pseudo locales", () => {
    expect(languageChoices(true, null, ["nb"])).toEqual(["en", "nb", "qps", "qpa"]);
  });

  it("is offered in a release build to a member of the dogfood workspace", () => {
    expect(offersLanguages(false, ["acme", "bowrain-hq"])).toBe(true);
    expect(offersLanguages(false, ["acme"])).toBe(false);
    expect(offersLanguages(true, [])).toBe(true);
    expect(languageChoices(offersLanguages(false, ["bowrain-hq"]), null, ["nb"])).toEqual([
      "en",
      "nb",
      "qps",
      "qpa",
    ]);
  });

  it("is offered in a release build only to a person who chose one", () => {
    expect(languageChoices(false, null, ["nb", "qpa"])).toEqual([]);
    expect(languageChoices(false, "qpa", ["nb"])).toEqual(["en", "nb", "qps", "qpa"]);
  });

  it("activates the chosen dictionary and keeps the choice", () => {
    const store = languageMemory();
    const locale = setLanguage(
      "qpa",
      store,
      { qpa: { "3Wl78Vm5ZgZ": "[qpa] Sign in" }, nb: { "3Wl78Vm5ZgZ": "Logg inn" } },
      ["nb-NO"],
    );
    expect(locale).toBe("qpa");
    expect(store.value).toBe("qpa");
    expect(__t("3Wl78Vm5ZgZ", "Sign in")).toBe("[qpa] Sign in");
  });

  it("falls back to the device's language when the build has no dictionary for it", () => {
    const dictionaries = { nb: { "3Wl78Vm5ZgZ": "Logg inn" } };
    expect(setLanguage("qpa", languageMemory(), dictionaries, ["nb-NO"])).toBe("nb");
    expect(__t("3Wl78Vm5ZgZ", "Sign in")).toBe("Logg inn");
  });

  it("follows the device again when cleared", () => {
    const store = languageMemory("qpa");
    expect(setLanguage(null, store, { qpa: {} }, ["en-US"])).toBe("en");
    expect(store.value).toBeNull();
    expect(__t("3Wl78Vm5ZgZ", "Sign in")).toBe("Sign in");
  });

  it("names the pseudo locales by what they are", () => {
    expect(languageName("qps")).toBe("Pseudo English");
    expect(languageName("qpa")).toBe("Pseudo English (AI)");
    expect(languageName("en")).toBe("English");
  });

  it("names a language the phone has no name for", () => {
    const phone = jest.spyOn(phoneNames, "localeName").mockReturnValue(null);
    expect(languageName("nb")).toBe("Norwegian Bokmål");
    expect(languageName("qqq")).toBe("qqq");
    phone.mockRestore();
  });
});
