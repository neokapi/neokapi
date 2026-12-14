// The dictionary the app activates at start-up: the device's language chosen
// among the bundled dictionaries, and a dictionary that fails validation kept
// out in favour of the last good one.
import { __t, type LastGoodStore } from "@neokapi/i18n-react/runtime";

import { activateTranslations } from "../lib/translations";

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
