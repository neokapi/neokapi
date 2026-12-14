/**
 * Validation of a translation dictionary before the runtime activates it.
 *
 * A dictionary that reaches an application outside its build (over the air,
 * from a cache, from a file a release carried) can be of a shape the code
 * reading it does not expect. Rendering from it then fails on start, every
 * time, and the person cannot get past it. `validateTranslations` answers
 * whether a payload is one the runtime can render from, so a caller keeps the
 * dictionary it had instead of loading one it cannot use.
 */

/**
 * A key is a block hash: FNV-1a 64 written in base 62, at most 11 digits
 * (62^11 exceeds 2^64). See `hash.ts`.
 */
const KEY = /^[0-9A-Za-z]{1,11}$/;

export type ValidationResult =
  | { ok: true; translations: Record<string, string> }
  | { ok: false; reason: string };

export interface ValidateOptions {
  /**
   * Keys this build looks up. A non-empty dictionary must share at least one
   * of them. One that shares none was compiled for another application, or
   * for a version of this one whose every string has since changed, and would
   * render nothing but source text while claiming a language.
   */
  knownKeys?: Iterable<string>;
}

/**
 * Checks that `payload` is a dictionary the runtime can render from:
 *
 * - a plain object, not an array or null;
 * - every key a block hash;
 * - every value a string whose braces balance, so neither the ICU resolver
 *   nor the element-marker walk reads past a token that never closes;
 * - when `knownKeys` is given, at least one key in common with it.
 *
 * Never throws. A failure names the first problem it found.
 */
export function validateTranslations(
  payload: unknown,
  options: ValidateOptions = {},
): ValidationResult {
  if (payload === null || typeof payload !== "object" || Array.isArray(payload)) {
    return { ok: false, reason: `expected an object of key to text, got ${describe(payload)}` };
  }
  const entries = Object.entries(payload as Record<string, unknown>);
  for (const [key, value] of entries) {
    if (!KEY.test(key)) return { ok: false, reason: `key ${JSON.stringify(key)} is not a hash` };
    if (typeof value !== "string") {
      return { ok: false, reason: `value of ${key} is ${describe(value)}, not text` };
    }
    if (!bracesBalance(value)) {
      return { ok: false, reason: `value of ${key} has a brace that does not close` };
    }
  }
  if (options.knownKeys && entries.length > 0) {
    const known = new Set(options.knownKeys);
    if (known.size > 0 && !entries.some(([key]) => known.has(key))) {
      return { ok: false, reason: "no key matches a string this build shows" };
    }
  }
  return { ok: true, translations: payload as Record<string, string> };
}

function bracesBalance(text: string): boolean {
  let depth = 0;
  for (const ch of text) {
    if (ch === "{") depth++;
    else if (ch === "}" && --depth < 0) return false;
  }
  return depth === 0;
}

function describe(value: unknown): string {
  if (value === null) return "null";
  if (Array.isArray(value)) return "an array";
  return typeof value;
}

/**
 * Where the last dictionary that passed validation is kept, one per locale, as
 * the JSON text that passed. Synchronous, so an application can activate a
 * dictionary before its first render. `expo-sqlite/kv-store`'s `getItemSync`
 * and `setItemSync` fit it, as does `localStorage`.
 */
export interface LastGoodStore {
  read(locale: string): string | null;
  write(locale: string, json: string): void;
}

export interface AcceptOptions extends ValidateOptions {
  /** Keeps the last dictionary that passed, to fall back on. */
  store?: LastGoodStore;
  /** Forwarded to `setTranslations`. */
  syncDocumentLocale?: boolean;
}

/**
 * What `acceptTranslations` activated: the payload it was given, the last
 * good dictionary for the locale, or nothing (the dictionary that was active
 * before stays active, and with none, the source text shows). `reason` says
 * why the payload was refused.
 */
export type AcceptResult =
  | { source: "loaded" }
  | { source: "last-good"; reason: string }
  | { source: "none"; reason: string };
