/**
 * Lightweight ICU MessageFormat resolver.
 *
 * Handles:
 *   {count, plural, one {# message} other {# messages}}
 *   {gender, select, male {his} female {her} other {their}}
 *   {n, selectordinal, one {#st} two {#nd} few {#rd} other {#th}}
 *   {price, number}  {pct, number, percent}  {n, number, integer}
 *   {total, number, currency/EUR}
 *   {when, date}  {when, date, short|medium|long|full}
 *   {when, time}  {when, time, short|medium|long|full}
 *   Nested token substitution within branches
 *
 * Plural forms are chosen with the compiled CLDR rules in plural-rules.ts;
 * numbers, dates and times are formatted with Intl.NumberFormat and
 * Intl.DateTimeFormat. `#` inside plural branches is locale-number-formatted.
 */

import { cldrPluralCategory } from "./plural-rules.ts";

/**
 * What a call site may hand a placeholder.
 *
 * The nullish and boolean members are not authored deliberately — they are what
 * a JSX expression evaluates to. The plugin lifts every expression inside a
 * translated text run into a param, so `Words{sortIndicator(field)}` becomes a
 * placeholder whose value is `null` on the columns that carry no indicator.
 * React renders `null`, `undefined`, `false` and `true` as nothing; the type
 * admits them so the substitution below can preserve that.
 */
export type ICUParamValue = string | number | Date | boolean | null | undefined;

// A value's braces, held as private-use stand-ins while the message is
// assembled. A parameter's value is text from somewhere else (a file name, a
// name from the server), and every pass after substitution reads braces as
// tokens: the {name} of a node parameter, an element marker, a later
// parameter. Held this way, a value can never become a token, and the
// stand-ins turn back into braces when the output is drawn.
const LITERAL_OPEN = "\uE000";
const LITERAL_CLOSE = "\uE001";

/** A substituted value with its braces held, so no later pass reads them. */
export function literal(text: string): string {
  return text.replace(/[{}]/g, (c) => (c === "{" ? LITERAL_OPEN : LITERAL_CLOSE));
}

/** Text with every held brace given back. */
export function unliteral(text: string): string {
  return text.replace(/[\uE000\uE001]/g, (c) => (c === LITERAL_OPEN ? "{" : "}"));
}

/**
 * A placeholder's text, with React's own rendering semantics: the values React
 * drops from a tree contribute nothing here either.
 *
 * `String(value)` is the obvious thing to write and the wrong one — it put the
 * literal "null" in a column header ("Wordsnull"), because a sort indicator
 * that returns `null` for an inactive column is idiomatic JSX and only stops
 * being invisible once the transform has turned it into a string parameter.
 */
export function paramText(value: ICUParamValue, locale?: string): string {
  if (value === null || value === undefined || typeof value === "boolean") return "";
  if (typeof value === "number" && locale) return plainNumber(value, locale);
  return String(value);
}

/**
 * A number written as the language writes it: its decimal separator and its
 * digits, every fraction digit kept and no grouping, so 1.5 reads `1,5` in
 * Norwegian and a year or an id reads as its digits. A locale Intl does not
 * know writes the number as JavaScript does.
 */
function plainNumber(n: number, locale: string): string {
  try {
    return new Intl.NumberFormat(locale, { useGrouping: false, maximumFractionDigits: 20 }).format(
      n,
    );
  } catch {
    return String(n);
  }
}

/**
 * True when `text` contains an ICU argument this resolver handles.
 * The runtime uses this to decide whether a lookup result needs the
 * resolver at all — keep it cheap.
 */
export function hasICUSyntax(text: string): boolean {
  return /\{[^{},]+,\s*(plural|select|selectordinal|number|date|time)\s*[,}]/.test(text);
}

/**
 * Resolve an ICU MessageFormat string with the given parameters.
 * Returns the resolved string with all plural/select branches
 * evaluated and number/date/time arguments formatted for `locale`.
 * Each value comes back with its braces held (`literal`); the caller
 * gives them back with `unliteral` once the message is assembled.
 */
export function resolveICU(
  text: string,
  params: Record<string, ICUParamValue> | undefined,
  locale?: string,
): string {
  if (!params) return text;
  return parseAndResolve(text, params, locale || "en");
}

/**
 * An ICU message resolved to finished text, for a surface with no catalog: the
 * CLI's console output and the hosted review panel. Each plural takes the form
 * the language's CLDR rules choose, rather than an English "s" appended by hand.
 */
export function formatICU(
  text: string,
  params: Record<string, ICUParamValue>,
  locale = "en",
): string {
  return unliteral(resolveICU(text, params, locale));
}

function parseAndResolve(
  text: string,
  params: Record<string, ICUParamValue>,
  locale: string,
): string {
  let result = "";
  let i = 0;

  while (i < text.length) {
    if (text[i] === "{") {
      const parsed = parseExpression(text, i, params, locale);
      result += parsed.value;
      i = parsed.end;
    } else {
      result += text[i];
      i++;
    }
  }

  return result;
}

function parseExpression(
  text: string,
  start: number,
  params: Record<string, ICUParamValue>,
  locale: string,
): { value: string; end: number } {
  // Skip opening {
  let i = start + 1;

  // Read the variable name
  const varStart = i;
  while (i < text.length && text[i] !== "," && text[i] !== "}") i++;
  const varName = text.slice(varStart, i).trim();

  if (text[i] === "}") {
    // Simple substitution: {varName}. An unbound name keeps its token — a
    // catalog naming a placeholder this call site does not supply is a bug worth
    // seeing. A name bound to null is a different thing: the call site did
    // supply it, and JSX renders it as nothing, so key presence is what decides.
    const value =
      varName === "#"
        ? paramText(params._count, locale)
        : Object.prototype.hasOwnProperty.call(params, varName)
          ? literal(paramText(params[varName], locale))
          : `{${varName}}`;
    return { value, end: i + 1 };
  }

  // Skip comma
  i++;
  // Read the type (plural, select, selectordinal, number, date, time)
  while (i < text.length && text[i] === " ") i++;
  const typeStart = i;
  while (i < text.length && text[i] !== "," && text[i] !== "}") i++;
  const type = text.slice(typeStart, i).trim();

  // ── Formatting arguments: no branches, an optional style ──
  if (type === "number" || type === "date" || type === "time") {
    let style = "";
    if (text[i] === ",") {
      i++;
      const styleStart = i;
      while (i < text.length && text[i] !== "}") i++;
      style = text.slice(styleStart, i).trim();
    }
    if (text[i] === "}") i++;
    const raw = params[varName];
    if (raw === undefined) return { value: `{${varName}}`, end: i };
    return { value: literal(formatValue(type, raw, style, locale)), end: i };
  }

  if (text[i] === ",") i++; // skip comma before branches

  // Parse the branches
  const branches: Record<string, string> = {};
  while (i < text.length && text[i] !== "}") {
    // Skip whitespace
    while (i < text.length && (text[i] === " " || text[i] === "\n")) i++;
    if (text[i] === "}") break;

    // Read branch key (one, other, male, female, =0, etc.)
    const keyStart = i;
    while (i < text.length && text[i] !== " " && text[i] !== "{") i++;
    const key = text.slice(keyStart, i).trim();

    // Skip whitespace
    while (i < text.length && text[i] === " ") i++;

    // Read branch value (balanced braces)
    if (text[i] === "{") {
      const branchContent = readBalancedBraces(text, i);
      branches[key] = branchContent.content;
      i = branchContent.end;
    }
  }

  // Skip closing }
  if (i < text.length && text[i] === "}") i++;

  // Resolve the correct branch
  const paramValue = params[varName];
  let selectedBranch: string;

  if (type === "plural" || type === "selectordinal") {
    const count = typeof paramValue === "number" ? paramValue : Number(paramValue);
    // Check for exact match first (=0, =1, =2, etc.)
    if (branches[`=${count}`] !== undefined) {
      selectedBranch = branches[`=${count}`];
    } else {
      const category = pluralCategory(count, locale, type === "selectordinal");
      selectedBranch = branches[category] ?? branches["other"] ?? "";
    }
    selectedBranch = fillCount(selectedBranch, formatNumber(count, "", locale));
  } else {
    // select: exact string match
    selectedBranch = branches[paramText(paramValue)] ?? branches["other"] ?? "";
  }

  // Recursively resolve any nested expressions
  const resolved = parseAndResolve(selectedBranch, params, locale);

  return { value: resolved, end: i };
}

/** The start of an argument that has a count of its own. */
const COUNTED = /^\{[^{},]+,\s*(plural|selectordinal)\s*,/;

/** `branch` with its count in place of each `#`. One inside a nested plural is that plural's. */
function fillCount(branch: string, count: string): string {
  let out = "";
  for (let i = 0; i < branch.length; i++) {
    if (branch[i] === "{" && COUNTED.test(branch.slice(i))) {
      const { end } = readBalancedBraces(branch, i);
      out += branch.slice(i, end);
      i = end - 1;
    } else {
      out += branch[i] === "#" ? count : branch[i];
    }
  }
  return out;
}

// ─── Intl formatting ─────────────────────────────────────────

function formatValue(
  type: "number" | "date" | "time",
  raw: ICUParamValue,
  style: string,
  locale: string,
): string {
  // Nothing in, nothing out — decided before any coercion, because the
  // coercions disagree about what a nullish value means. `Number(null)` is 0
  // and `Number(undefined)` is NaN, so a null count would have formatted as a
  // confident "0" while an absent one fell through to the text fallback.
  if (raw === null || raw === undefined || typeof raw === "boolean") return "";

  // Every unformattable value falls back to its plain text, so a value React
  // would have rendered as nothing stays nothing rather than becoming "null".
  if (type === "number") {
    const n = typeof raw === "number" ? raw : Number(raw);
    if (Number.isNaN(n)) return paramText(raw);
    return formatNumber(n, style, locale);
  }
  const date = raw instanceof Date ? raw : new Date(typeof raw === "number" ? raw : paramText(raw));
  if (Number.isNaN(date.getTime())) return paramText(raw);
  const styleValue = isDateTimeStyle(style) ? style : "medium";
  try {
    return new Intl.DateTimeFormat(
      locale,
      type === "date" ? { dateStyle: styleValue } : { timeStyle: styleValue },
    ).format(date);
  } catch {
    return String(raw);
  }
}

function isDateTimeStyle(style: string): style is "short" | "medium" | "long" | "full" {
  return style === "short" || style === "medium" || style === "long" || style === "full";
}

/**
 * The CLDR plural category of `n` in `locale`, from the compiled CLDR rules
 * (`plural-rules.ts`) rather than `Intl.PluralRules`, which Hermes, the engine
 * React Native runs, does not have.
 */
export function pluralCategory(n: number, locale: string, ordinal = false): string {
  return cldrPluralCategory(n, locale, ordinal);
}

function formatNumber(n: number, style: string, locale: string): string {
  try {
    if (style === "") return new Intl.NumberFormat(locale).format(n);
    if (style === "integer") {
      return new Intl.NumberFormat(locale, { maximumFractionDigits: 0 }).format(n);
    }
    if (style === "percent") {
      return new Intl.NumberFormat(locale, { style: "percent" }).format(n);
    }
    // `currency/EUR` (also tolerated with the `::` skeleton prefix).
    const currency = /^(?:::)?currency\/([A-Za-z]{3})$/.exec(style);
    if (currency) {
      return new Intl.NumberFormat(locale, {
        style: "currency",
        currency: currency[1].toUpperCase(),
      }).format(n);
    }
    return new Intl.NumberFormat(locale).format(n);
  } catch {
    return String(n);
  }
}

/**
 * Read content inside balanced braces: {content}
 * Handles nested braces.
 */
function readBalancedBraces(text: string, start: number): { content: string; end: number } {
  let depth = 0;
  let i = start;

  while (i < text.length) {
    if (text[i] === "{") depth++;
    else if (text[i] === "}") {
      depth--;
      if (depth === 0) {
        return {
          content: text.slice(start + 1, i),
          end: i + 1,
        };
      }
    }
    i++;
  }

  // Unclosed brace — return what we have
  return { content: text.slice(start + 1), end: text.length };
}
