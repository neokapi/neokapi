// Numbers as the reader's language writes them.

/** A count with the language's grouping: 34,229 in English, 34 229 in Norwegian. */
export function formatCount(n: number, uiLanguage: string): string {
  try {
    return new Intl.NumberFormat(uiLanguage).format(n);
  } catch {
    return String(n);
  }
}

/** A time of today as the clock gives it, "14:05", and any other day as its date, "25 Dec". */
export function shortTime(at: number, uiLanguage: string, now = Date.now()): string {
  const date = new Date(at);
  const today = new Date(now).toDateString() === date.toDateString();
  const options: Intl.DateTimeFormatOptions = today
    ? { hour: "2-digit", minute: "2-digit" }
    : { day: "numeric", month: "short" };
  try {
    return new Intl.DateTimeFormat(uiLanguage, options).format(date);
  } catch {
    return today ? date.toTimeString().slice(0, 5) : date.toDateString();
  }
}
