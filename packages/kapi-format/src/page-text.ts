import { decodeXML } from "entities/decode";
import { referenceWord } from "./character-reference.ts";
import { projectRuns, type RunLike, type RunSpec } from "./run-projection.ts";
import { shown } from "./shown.ts";

/**
 * What a page shows where a placeholder stands, when that is text.
 *
 * Word writes a field ("Figure 1", a page number) as several codes: where it
 * begins, its instruction, where its result starts, the result Word last showed
 * and where it ends. Only the result is on the page. A bookmark and the two ends
 * of a commented range are on no page at all, and a line break that ends a text
 * ends no line. A reading surface draws the text given here in place of a chip.
 *
 * It is read from a code's native data each time and is stored nowhere, so the
 * text a check, a translation or a hash reads stays what the file holds.
 * `PageTexts` in core/model/pagetext.go does the same, and both read their cases
 * from core/model/testdata/page-text.json.
 */
export type PageTexts = (ph: PagePlaceholder) => string | undefined;

/** The parts of a placeholder its page text is read from. */
export interface PagePlaceholder {
  type?: string;
  subType?: string;
  data?: string;
}

const FIELD = /(^|:)(field|fld|fldChar|fldSimple)$/;
const MARK = /(^|:)(bookmark|commentRange)$/;
const BREAK = /(^|:)(br|break|lb|linebreak|cr)$/;
const TAB = /(^|:)tab$/;

/** Whether a placeholder is a part of a field. */
export function isFieldCode({ type = "", subType = "" }: PagePlaceholder): boolean {
  return FIELD.test(type) || FIELD.test(subType);
}

/** The parts of a field's markup that say what it shows. */
const FIELD_MARKUP =
  /<(?:\w+:)?fldChar\s[^>]*?fldCharType="(begin|separate|end)"|<(?:\w+:)?instrText(?:\s[^>]*)?>([^<]*)<|<(?:\w+:)?t(?:\s[^>]*)?>([^<]*)<|<(?:\w+:)?(tab|br|cr|noBreakHyphen)(?:\s[^>]*)?\/?>/g;

/** What a run that is a character of its own shows. */
const CHARACTERS: Record<string, string> = {
  tab: "\t",
  br: "\n",
  cr: "\n",
  noBreakHyphen: "\u2011",
};

/** Codes with a text that never changes, by their subtype. */
const FIXED = new Map([
  ["openxml:noBreakHyphen", "\u2011"],
  // Word draws it only where it breaks a line.
  ["openxml:softHyphen", ""],
  ["openxml:bidi", ""],
]);

/** Fields that mark a place for an index or a table, and show nothing where they stand. */
const SILENT = new Set(["XE", "TC", "TA", "RD", "SET", "ASK", "PRIVATE"]);

/** A field that has begun and not ended. */
interface OpenField {
  /** The words of its instruction so far. */
  code: string;
  /** Past the instruction, where the text on the page starts. */
  result: boolean;
  /** Whether the page has shown something of it. */
  shows: boolean;
}

type Step = PagePlaceholder | "content" | "blank" | "nothing";

/** What a run is to a page: a placeholder, something else that shows, or nothing. */
const STEPS: RunSpec<RunLike & { ph?: PagePlaceholder }, Step> = {
  text: (r) => (r.text?.trim() ? "content" : "blank"),
  ph: (r) => r.ph ?? "nothing",
  pcOpen: () => "nothing",
  pcClose: () => "nothing",
  sub: () => "content",
  plural: () => "content",
  select: () => "content",
  fallback: () => "content",
};

/**
 * What a page shows for each placeholder of one run sequence: its text, no text
 * for one that shows nothing there, or undefined for one a page has no text for,
 * which is drawn by its name or its kind. A line break is undefined too, unless
 * it is the last thing in the text.
 */
export function pageTexts(runs: readonly RunLike[] | undefined): PageTexts {
  const steps = projectRuns(runs as readonly (RunLike & { ph?: PagePlaceholder })[], STEPS);
  const texts = new Map<PagePlaceholder, string | undefined>();
  const open: OpenField[] = [];
  const onPage = () => open.every((f) => f.result);
  const seen = () => {
    if (onPage()) for (const f of open) f.shows = true;
  };
  for (const step of steps) {
    if (typeof step === "string") {
      if (step === "content") seen();
      continue;
    }
    if (isFieldCode(step)) {
      texts.set(step, fieldText(step.data ?? "", open, onPage));
      continue;
    }
    const text = ownText(step);
    texts.set(step, text);
    if (text !== "") seen();
  }
  for (const step of [...steps].reverse()) {
    if (step === "nothing" || step === "blank") continue;
    if (step === "content") break;
    if (isBreak(step)) texts.set(step, "");
    else if (texts.get(step) !== "") break;
  }
  return (ph) => (texts.has(ph) ? texts.get(ph) : ownText(ph));
}

const isBreak = ({ type = "", subType }: PagePlaceholder) =>
  BREAK.test(subType ?? "") || BREAK.test(type);

/** The text of a placeholder no other code of the sequence bears on. */
function ownText(ph: PagePlaceholder): string | undefined {
  const { type = "", subType = "", data } = ph;
  if (isFieldCode(ph)) {
    const open: OpenField[] = [];
    return fieldText(data ?? "", open, () => open.every((f) => f.result));
  }
  const fixed = FIXED.get(subType);
  if (fixed !== undefined) return fixed;
  if (MARK.test(type)) return "";
  if (TAB.test(type)) return "\t";
  return referenceWord(data);
}

/**
 * The text on the page in one part of a field, or undefined where the field ends
 * and the page has shown nothing of it: Word has not worked it out yet.
 */
function fieldText(data: string, open: OpenField[], onPage: () => boolean): string | undefined {
  let text = "";
  let empty = false;
  // A simple field is one element, with its result inside it.
  const simple = /^<(?:\w+:)?(?:fldSimple|fld)\b/.test(data);
  for (const [, mark, code, words, character] of data.matchAll(FIELD_MARKUP)) {
    const field = open[open.length - 1];
    if (mark === "begin") open.push({ code: "", result: false, shows: false });
    else if (mark === "separate") {
      if (field) field.result = true;
    } else if (mark === "end") {
      open.pop();
      if (field && !field.shows && onPage() && !silent(field.code)) empty = true;
    } else if (code !== undefined) {
      if (field && !field.result) field.code += code;
    } else if (onPage()) {
      const shows = character ? CHARACTERS[character] : shown(decodeXML(words ?? ""));
      text += shows;
      if (shows) for (const f of open) f.shows = true;
    }
  }
  if (text) return text;
  return empty || simple ? undefined : "";
}

const silent = (code: string) => SILENT.has(code.trim().split(/\s+/)[0].toUpperCase());
