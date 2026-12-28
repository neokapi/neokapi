import { describe, expect, it } from "vite-plus/test";
import { browserZone, countries, formatDollars, guessCountry, VAT_RATES, withVat } from "./vat";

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
    ["Europe/Oslo", ["en-GB"], "NO"],
    ["Europe/Vienna", ["de-DE"], "AT"],
    ["Europe/Oslo", [], "NO"],
    ["America/New_York", ["en-GB"], ""],
    ["Asia/Taipei", ["zh-Hant-TW"], ""],
    ["UTC", ["nb-NO", "en-US"], "NO"],
    ["Etc/GMT-1", ["en-US", "de-DE"], "DE"],
    ["", ["en"], ""],
    ["", ["not a language"], ""],
    ["", [], ""],
  ])("in the zone %j with the languages %j is %j", (zone, languages, want) => {
    expect(guessCountry(zone, languages)).toBe(want);
  });

  it("comes from the zone the browser gives", () => {
    expect(browserZone()).not.toBe("");
  });

  it("can be found by a zone for every country with a rate", () => {
    const zones = [...Intl.supportedValuesOf("timeZone"), "Europe/Nicosia"];
    const found = new Set(zones.map((zone) => guessCountry(zone, [])));
    found.delete("");
    expect([...found].sort()).toEqual(Object.keys(VAT_RATES).sort());
  });

  it("has a name for every rate, in the order of the names", () => {
    const list = countries("en");
    expect(list).toHaveLength(Object.keys(VAT_RATES).length);
    expect(list[0].name).toBe("Austria");
    expect(list.find(({ code }) => code === "GB")?.name).toBe("United Kingdom");
    expect(list.every(({ code, name }) => name !== code)).toBe(true);
  });
});
