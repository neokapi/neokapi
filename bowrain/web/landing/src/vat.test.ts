import { describe, expect, it } from "vite-plus/test";
import { countries, formatDollars, guessCountry, VAT_RATES, withVat } from "./vat";

describe("the price with VAT", () => {
  it.each([
    ["NO", "$25"],
    ["DE", "$23.80"],
    ["FI", "$25.10"],
    ["CH", "$21.62"],
    ["", "$20"],
  ])("of a $20 seat in %j is %s", (country, want) => {
    expect(formatDollars(withVat(20, country))).toBe(want);
  });
});

describe("the country", () => {
  it.each([
    [["nb-NO", "en-US"], "NO"],
    [["en-US", "de-DE"], "DE"],
    [["zh-Hant-TW"], ""],
    [["en"], ""],
    [["not a language"], ""],
    [[], ""],
  ])("for %j is %j", (languages, want) => {
    expect(guessCountry(languages)).toBe(want);
  });

  it("has a name for every rate, in the order of the names", () => {
    const list = countries("en");
    expect(list).toHaveLength(Object.keys(VAT_RATES).length);
    expect(list[0].name).toBe("Austria");
    expect(list.find(({ code }) => code === "GB")?.name).toBe("United Kingdom");
    expect(list.every(({ code, name }) => name !== code)).toBe(true);
  });
});
