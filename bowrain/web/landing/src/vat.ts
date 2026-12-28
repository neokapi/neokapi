// The price a private person pays, with the VAT of their country. A company sees
// the price without it. Stripe calculates the amount of a purchase, and these
// rates only show it before that.

/**
 * The standard rate in percent, by ISO 3166 code: the EU member states, Norway,
 * Iceland, Switzerland and the United Kingdom. Checked on 28 December 2026
 * against https://europa.eu/youreurope/business/taxation/vat/vat-rules-rates/
 * and the tax authorities of the other four.
 */
export const VAT_RATES: Readonly<Record<string, number>> = {
  AT: 20,
  BE: 21,
  BG: 20,
  CH: 8.1,
  CY: 19,
  CZ: 21,
  DE: 19,
  DK: 25,
  EE: 24,
  ES: 21,
  FI: 25.5,
  FR: 20,
  GB: 20,
  GR: 24,
  HR: 25,
  HU: 27,
  IE: 23,
  IS: 24,
  IT: 22,
  LT: 21,
  LU: 17,
  LV: 21,
  MT: 18,
  NL: 21,
  NO: 25,
  PL: 23,
  PT: 23,
  RO: 21,
  SE: 25,
  SI: 22,
  SK: 23,
};

/**
 * The country of each time zone, for the countries of the list. Browsers give
 * Cyprus its older zone names too.
 */
const ZONES: Readonly<Record<string, string>> = {
  "Asia/Famagusta": "CY",
  "Asia/Nicosia": "CY",
  "Atlantic/Azores": "PT",
  "Atlantic/Madeira": "PT",
  "Atlantic/Reykjavik": "IS",
  "Europe/Amsterdam": "NL",
  "Europe/Athens": "GR",
  "Europe/Berlin": "DE",
  "Europe/Bratislava": "SK",
  "Europe/Brussels": "BE",
  "Europe/Bucharest": "RO",
  "Europe/Budapest": "HU",
  "Europe/Copenhagen": "DK",
  "Europe/Dublin": "IE",
  "Europe/Helsinki": "FI",
  "Europe/Lisbon": "PT",
  "Europe/Ljubljana": "SI",
  "Europe/London": "GB",
  "Europe/Luxembourg": "LU",
  "Europe/Madrid": "ES",
  "Europe/Malta": "MT",
  "Europe/Nicosia": "CY",
  "Europe/Oslo": "NO",
  "Europe/Paris": "FR",
  "Europe/Prague": "CZ",
  "Europe/Riga": "LV",
  "Europe/Rome": "IT",
  "Europe/Sofia": "BG",
  "Europe/Stockholm": "SE",
  "Europe/Tallinn": "EE",
  "Europe/Vienna": "AT",
  "Europe/Vilnius": "LT",
  "Europe/Warsaw": "PL",
  "Europe/Zagreb": "HR",
  "Europe/Zurich": "CH",
};

/** The time zone of the browser, or "" when it gives none. */
export function browserZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone ?? "";
}

/**
 * The country of the visitor, or "" when it is not in the list. The time zone
 * comes first, because many people in Europe use a browser in English. The
 * languages count only when the zone gives no place, such as "UTC".
 */
export function guessCountry(zone: string, languages: readonly string[]): string {
  if (zone.includes("/") && !zone.startsWith("Etc/")) return ZONES[zone] ?? "";
  for (const language of languages) {
    const region = regionOf(language);
    if (region && region in VAT_RATES) return region;
  }
  return "";
}

function regionOf(language: string): string | undefined {
  try {
    return new Intl.Locale(language).region;
  } catch {
    return undefined;
  }
}

/** The countries of the list with their names in `locale`, in its order. */
export function countries(locale: string): { code: string; name: string }[] {
  const names = new Intl.DisplayNames([locale], { type: "region" });
  return Object.keys(VAT_RATES)
    .map((code) => ({ code, name: names.of(code) ?? code }))
    .sort((a, b) => a.name.localeCompare(b.name, locale));
}

/** `dollars` with the VAT of `country`, or as it is without a country. */
export function withVat(dollars: number, country: string): number {
  const rate = VAT_RATES[country] ?? 0;
  return Math.round(dollars * (100 + rate)) / 100;
}

/** "$20", and with cents "$23.80". */
export function formatDollars(dollars: number): string {
  return `$${Number.isInteger(dollars) ? dollars : dollars.toFixed(2)}`;
}
