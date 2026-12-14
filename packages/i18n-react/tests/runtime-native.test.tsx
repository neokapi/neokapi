/**
 * The runtime where there is no DOM, as in React Native: this file runs in
 * Node, with no `document` and a `navigator` that names no language. Also the
 * choice of a locale from a device's preferences, and the validation that
 * keeps a dictionary the runtime cannot render from out of the store.
 */
import { afterEach, describe, expect, it } from "vite-plus/test";

import {
  __t,
  acceptTranslations,
  activeLocale,
  negotiateLocale,
  pluralKeyFor,
  setTranslations,
  validateTranslations,
  type LastGoodStore,
} from "../src/runtime/index.ts";

afterEach(() => {
  setTranslations("", {});
});

describe("the runtime without a DOM", () => {
  it("activates a dictionary", () => {
    expect(typeof document).toBe("undefined");
    setTranslations("nb", { abc: "Lagre" });
    expect(activeLocale()).toBe("nb");
    expect(__t("abc", "Save")).toBe("Lagre");
  });

  it("chooses a plural form by the active locale when no locale is named", () => {
    setTranslations("pl", {});
    expect(pluralKeyFor(3)).toBe("few");
    setTranslations("en", {});
    expect(pluralKeyFor(3)).toBe("other");
  });
});

describe("negotiateLocale", () => {
  const available = ["en", "nb", "pt-BR"];

  it("matches a regional preference to the language", () => {
    expect(negotiateLocale(["nb-NO"], available, "en")).toBe("nb");
  });

  it("matches a language to the one region carried", () => {
    expect(negotiateLocale(["pt"], available, "en")).toBe("pt-BR");
  });

  it("ignores case and underscores", () => {
    expect(negotiateLocale(["PT_br"], available, "en")).toBe("pt-BR");
  });

  it("takes the first preference with any match", () => {
    expect(negotiateLocale(["de-DE", "nb-NO", "en-US"], available, "en")).toBe("nb");
  });

  it("falls back when nothing matches", () => {
    expect(negotiateLocale(["de-DE"], available, "en")).toBe("en");
    expect(negotiateLocale([], available, "en")).toBe("en");
  });
});

describe("validateTranslations", () => {
  it("accepts a dictionary of hash to text", () => {
    expect(
      validateTranslations({
        "2T79MHAEjBm": "Lagre",
        x1: "{count, plural, one {# fil} other {# filer}}",
      }).ok,
    ).toBe(true);
    expect(validateTranslations({}).ok).toBe(true);
  });

  it.each([
    [null, /got null/],
    [["Lagre"], /got an array/],
    ["Lagre", /got string/],
    [{ "account.name.save": "Lagre" }, /is not a hash/],
    [{ abc: 3 }, /number, not text/],
    [{ abc: { nested: "Lagre" } }, /object, not text/],
    [{ abc: "Lagre {name" }, /does not close/],
    [{ abc: "Lagre }" }, /does not close/],
  ])("refuses %j", (payload, reason) => {
    const result = validateTranslations(payload);
    expect(result.ok).toBe(false);
    if (!result.ok) expect(result.reason).toMatch(reason);
  });

  it("refuses a dictionary that shares no key with the build", () => {
    const result = validateTranslations({ other1: "X" }, { knownKeys: ["abc", "def"] });
    expect(result).toEqual({ ok: false, reason: "no key matches a string this build shows" });
    expect(validateTranslations({ abc: "X", zzz: "Y" }, { knownKeys: ["abc"] }).ok).toBe(true);
  });
});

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

describe("acceptTranslations", () => {
  it("activates a valid dictionary and keeps it as the last good one", () => {
    const store = memoryStore();
    expect(acceptTranslations("nb", { abc: "Lagre" }, { store })).toEqual({ source: "loaded" });
    expect(__t("abc", "Save")).toBe("Lagre");
    expect(JSON.parse(store.data.nb)).toEqual({ abc: "Lagre" });
  });

  it("falls back to the last good dictionary when the payload fails", () => {
    const store = memoryStore({ nb: JSON.stringify({ abc: "Lagre" }) });
    const result = acceptTranslations("nb", { abc: 42 }, { store });
    expect(result).toEqual({ source: "last-good", reason: "value of abc is number, not text" });
    expect(__t("abc", "Save")).toBe("Lagre");
    expect(JSON.parse(store.data.nb)).toEqual({ abc: "Lagre" });
  });

  it("keeps what was active when neither the payload nor the store will do", () => {
    setTranslations("nb", { abc: "Lagre" });
    const store = memoryStore({ nb: "{not json" });
    const result = acceptTranslations("nb", "garbage", { store });
    expect(result.source).toBe("none");
    expect(__t("abc", "Save")).toBe("Lagre");
  });

  it("shows the source text when nothing valid was ever loaded", () => {
    expect(acceptTranslations("nb", [1, 2], {}).source).toBe("none");
    expect(__t("abc", "Save")).toBe("Save");
  });

  it("survives a store that throws", () => {
    const broken: LastGoodStore = {
      read: () => {
        throw new Error("disk");
      },
      write: () => {
        throw new Error("disk");
      },
    };
    expect(acceptTranslations("nb", { abc: "Lagre" }, { store: broken })).toEqual({
      source: "loaded",
    });
    expect(acceptTranslations("nb", null, { store: broken }).source).toBe("none");
  });
});
