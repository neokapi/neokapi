import { t } from "@neokapi/i18n-react/runtime";
import { uiLocaleTag } from "@neokapi/ui-primitives";

/**
 * An amount of Stripe in the UI language. Stripe counts in the smallest unit of
 * a currency, such as cents. A price without cents drops them with `short`.
 */
export function formatMoney(amount: number, currency: string, short = false): string {
  const code = currency.toUpperCase();
  const digits =
    new Intl.NumberFormat("en", { style: "currency", currency: code }).resolvedOptions()
      .maximumFractionDigits ?? 2;
  const value = amount / 10 ** digits;
  const whole = short && Number.isInteger(value);
  return new Intl.NumberFormat(uiLocaleTag(), {
    style: "currency",
    currency: code,
    ...(whole ? { minimumFractionDigits: 0, maximumFractionDigits: 0 } : {}),
  }).format(value);
}

/** A date in the UI language, such as "1 February 2027". */
export function formatDay(iso: string): string {
  return new Date(iso).toLocaleDateString(uiLocaleTag(), {
    day: "numeric",
    month: "long",
    year: "numeric",
  });
}

/**
 * Whether a number of credits is the allowance of a plan without a limit. The
 * server grants 2^62 - 1 credits for one, far more than any workspace can use.
 */
export function isUnlimited(credits: number): boolean {
  return Math.abs(credits) >= 2 ** 60;
}

/** A number of credits in the UI language, such as "2M". */
export function formatCredits(value: number): string {
  return new Intl.NumberFormat(uiLocaleTag(), {
    notation: "compact",
    maximumFractionDigits: 1,
  }).format(value);
}

/** A formatted price per month. The prices are without VAT, which the seller adds. */
export function monthText(amount: string): string {
  return t("{amount} a month plus VAT", { amount });
}
