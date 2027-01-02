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

/** A date like `formatDay`, with its time, such as "1 February 2027 at 11:30". */
export function formatDayAndTime(iso: string): string {
  return new Date(iso).toLocaleString(uiLocaleTag(), {
    day: "numeric",
    month: "long",
    year: "numeric",
    hour: "numeric",
    minute: "2-digit",
  });
}

/** The days until a moment, such as "9 days left". A day that has begun counts. */
export function timeLeft(iso: string): string {
  const days = Math.ceil((Date.parse(iso) - Date.now()) / 86_400_000);
  return days > 0
    ? t("{count, plural, one {# day left} other {# days left}}", { count: days })
    : t("Ends today");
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

/** The credits that a transaction adds or uses, with its sign, such as "+2M". */
export function formatCreditChange(value: number): string {
  if (isUnlimited(value)) return t("Unlimited");
  return new Intl.NumberFormat(uiLocaleTag(), {
    notation: "compact",
    maximumFractionDigits: 1,
    signDisplay: "exceptZero",
  }).format(value);
}

/** A count in the UI language, such as "8,500". */
export function formatCount(value: number): string {
  return new Intl.NumberFormat(uiLocaleTag()).format(value);
}

/** A part of 1 as a percentage, such as "24%". */
export function formatShare(part: number): string {
  return new Intl.NumberFormat(uiLocaleTag(), { style: "percent" }).format(part);
}

/** A date with its time in the UI language, such as "Mar 20, 11:30 AM". */
export function formatMoment(iso: string): string {
  return new Date(iso).toLocaleString(uiLocaleTag(), {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

/** A length of time in one unit and the UI language, such as "2.5h". */
export function formatTime(value: number, unit: "hour" | "minute" | "second"): string {
  return new Intl.NumberFormat(uiLocaleTag(), {
    style: "unit",
    unit,
    unitDisplay: "narrow",
    maximumFractionDigits: 1,
  }).format(value);
}

/** A formatted price per month. The prices are without VAT, which the seller adds. */
export function monthText(amount: string): string {
  return t("{amount} a month plus VAT", { amount });
}
