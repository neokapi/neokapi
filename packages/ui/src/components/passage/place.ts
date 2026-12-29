// place: what a passage's units, spans and marks mean for a drawing.
//
// Everything here is a reading of the answer and nothing is worked out twice:
// a role comes from the unit, a position from the span the engine recorded, and
// a table from the places its cells name. The text of a unit is never searched,
// so a word that stands twice in a sentence is marked where the engine marked
// it.

import type {
  Anchor,
  Passage,
  PassageCell,
  PassageMark,
  PassageRole,
  PassageText,
  PassageUnit,
  PicturePlace,
} from "@neokapi/contract-types";
import {
  cutByLook,
  groundOf,
  otherBranch,
  parseEditionKey,
  placeLooks,
  projectRuns,
  type DocumentLook,
  type DrawnLook,
  type PlacedLook,
  type RunSpec,
  type ThemedColor,
} from "@neokapi/kapi-format";
import { charSpanForAnchor, type CharSpan } from "../preview/anchor";
import { runsCodes, runsText, type InlineCode } from "../preview/documentRuns";
import type { RenderDoc, RenderLine } from "../preview/renderDoc";
import type { Run } from "../preview/types";
import type { PassageSide } from "./grow";
import { headRows, linesOf } from "./tables";

/** Which edition of a unit a text is: the document's own, or the one asked for. */
export type TextSide = "source" | "edition";

/** A mark located over the text it is about. */
export interface PlacedMark {
  mark: PassageMark;
  /** A half-open span of the text. Zero width stands for an inline code. */
  start: number;
  end: number;
  /** The inline code a mark names, which has no text of its own to cover. */
  code?: string;
  /** Which line under the words is this mark's, counting outwards from 0. */
  lane: number;
}

/** One edition of a unit, with everything recorded about it in its place. */
export interface PlacedText {
  side: TextSide;
  /** The edition's key: a language, and a tone or a channel where it has one. */
  edition?: string;
  /** The language it is written in, which gives its direction. */
  locale?: string;
  runs: Run[];
  text: string;
  codes: InlineCode[];
  /** The marks that sit on words of the text, or on a code in it. */
  marks: PlacedMark[];
  /** The marks about the whole edition. */
  whole: PassageMark[];
  /**
   * The words that look different in the document. Only its own edition has any:
   * nothing says which words of a translation they are.
   */
  looks: PlacedLook[];
  /** Where the words asked for are, when the place names some in this edition. */
  words?: CharSpan;
  status?: string;
  waiting: boolean;
  /** A reviewer turned the wording down. */
  rejected: boolean;
  stale: boolean;
}

/** A unit ready to draw. */
export interface PlacedUnit {
  /** Tells the unit from every other one drawn, and stays the same as the view grows. */
  id: string;
  unit: PassageUnit;
  /** The unit is the place asked for. */
  focus: boolean;
  source: PlacedText;
  /** The edition asked for. Absent while nobody has written it. */
  edition?: PlacedText;
  /** An edition was asked for, and this unit has none although it should. */
  missing: boolean;
}

/** Whether two addresses name the same block. */
function sameBlock(a: { doc: string; block?: string }, b: { doc: string; block?: string }) {
  return a.doc === b.doc && a.block !== undefined && a.block === b.block;
}

const blockKey = (ref: { doc: string; block?: string }) => `${ref.doc}\u0000${ref.block ?? ""}`;

/** The language of an edition key, without its tone or channel. */
export function editionLocale(edition: string | undefined): string | undefined {
  return edition ? parseEditionKey(edition).locale || undefined : undefined;
}

/** Places a passage's marks and words over the text of its units. */
export function placePassage(passage: Passage): PlacedUnit[] {
  const asked = passage.ref.edition || undefined;
  const byBlock = new Map<string, PassageMark[]>();
  for (const mark of passage.marks) {
    const key = blockKey(mark.ref);
    byBlock.set(key, [...(byBlock.get(key) ?? []), mark]);
  }

  const seen = new Map<string, number>();
  let focused = false;
  return passage.units.map((unit) => {
    const key = blockKey(unit.ref);
    // A block can be drawn twice in one component. The place is the first.
    const nth = seen.get(key) ?? 0;
    seen.set(key, nth + 1);
    const focus = !focused && sameBlock(unit.ref, passage.ref);
    if (focus) focused = true;

    const marks = byBlock.get(key) ?? [];
    const own = marks.filter((m) => !m.ref.edition || m.ref.edition !== asked);
    const words = focus ? passage.words?.span : undefined;
    const source = placeText({
      side: "source",
      text: unit.source,
      marks: own,
      looks: placeLooks(
        unit.source.runs as Run[],
        unit.looks,
        unit.role === "heading",
        behindText(unit),
      ),
      ...(passage.document.language
        ? { edition: passage.document.language, locale: passage.document.language }
        : {}),
      ...(words && !asked ? { words } : {}),
    });

    const written = unit.edition && unit.edition.rev !== "absent" ? unit.edition : undefined;
    const edition =
      asked && written
        ? placeText({
            side: "edition",
            text: written,
            marks: marks.filter((m) => m.ref.edition === asked),
            edition: asked,
            ...(editionLocale(asked) ? { locale: editionLocale(asked) } : {}),
            ...(words ? { words } : {}),
          })
        : undefined;
    // What is recorded about an edition nobody has written, such as a wording
    // proposed for it, has no text of its own to sit on.
    if (asked && !written) {
      source.whole.push(...marks.filter((m) => m.ref.edition === asked));
    }

    return {
      id: nth === 0 ? (unit.ref.block ?? key) : `${unit.ref.block ?? key}~${nth + 1}`,
      unit,
      focus,
      source,
      ...(edition ? { edition } : {}),
      missing: asked !== undefined && !written && !unit.fixed && hasContent(source),
    };
  });
}

/** Whether a text holds words or a code. An empty original asks for no translation. */
function hasContent({ text, codes }: PlacedText): boolean {
  return text.trim() !== "" || codes.length > 0;
}

/** The colour of the document's own that stands behind a unit's text. */
function behindText({ appearance, cell }: PassageUnit): ThemedColor | undefined {
  return groundOf(appearance?.background) ?? groundOf(cell?.background);
}

function placeText(of: {
  side: TextSide;
  text: PassageText;
  marks: PassageMark[];
  looks?: PlacedLook[];
  edition?: string;
  locale?: string;
  words?: Anchor;
}): PlacedText {
  const runs = of.text.runs as Run[];
  const words = of.words ? charSpanForAnchor(runs, of.words) : null;
  const inText: Omit<PlacedMark, "lane">[] = [];
  const whole: PassageMark[] = [];
  for (const mark of of.marks) {
    const at = mark.span ? charSpanForAnchor(runs, mark.span) : null;
    const code = mark.span?.kind === "run" ? mark.span.runId : undefined;
    if (at && (at.end > at.start || code)) {
      inText.push({ mark, start: at.start, end: at.end, ...(code ? { code } : {}) });
    } else {
      // A mark with no span, or one whose span this text does not hold, is
      // still recorded about the edition, so it is drawn beneath it.
      whole.push(mark);
    }
  }
  return {
    side: of.side,
    ...(of.edition ? { edition: of.edition } : {}),
    ...(of.locale ? { locale: of.locale } : {}),
    runs,
    text: runsText(runs),
    codes: runsCodes(runs),
    marks: assignLanes(inText),
    whole,
    looks: of.looks ?? [],
    ...(words && words.end > words.start ? { words } : {}),
    ...(of.text.status ? { status: of.text.status } : {}),
    waiting: of.text.waiting ?? false,
    rejected: of.text.rejected ?? false,
    stale: of.text.stale ?? false,
  };
}

/**
 * Gives each mark a line of its own under the words. Two marks on the same
 * words then draw two lines, and a mark keeps its line from its first word to
 * its last, so a reader can follow it past the end of a shorter one.
 */
function assignLanes(marks: Omit<PlacedMark, "lane">[]): PlacedMark[] {
  const ordered = [...marks].sort((a, b) => a.start - b.start || b.end - a.end);
  const freeAt: number[] = [];
  return ordered.map((m) => {
    let lane = freeAt.findIndex((end) => end <= m.start);
    if (lane < 0) lane = freeAt.length;
    freeAt[lane] = Math.max(m.end, m.start);
    return { ...m, lane };
  });
}

/** A stretch of text under the same marks from its first character to its last. */
export interface TextPiece {
  text: string;
  /** Every mark on the stretch, the outermost line last. */
  marks: PlacedMark[];
  /** The marks whose words end with the stretch. */
  ends: PlacedMark[];
  /** The stretch is among the words asked for. */
  words: boolean;
  /** How the stretch looks in the document, where it is not as the rest. */
  look?: DrawnLook;
}

/**
 * Cuts a text where a mark, a look or the words asked for begin or end. A
 * stretch keeps every mark on it, so two marks on the same words are both there.
 */
export function textPieces(
  placed: Pick<PlacedText, "text" | "marks" | "words"> & { looks?: readonly PlacedLook[] },
): TextPiece[] {
  const { text, marks, words, looks = [] } = placed;
  if (text === "") return [];
  const cuts = new Set([0, text.length]);
  for (const m of marks) if (m.end > m.start) cuts.add(m.start).add(m.end);
  if (words) cuts.add(words.start).add(words.end);
  const at = [...cuts].filter((c) => c >= 0 && c <= text.length).sort((a, b) => a - b);
  const next = { index: 0 };
  return at.slice(0, -1).flatMap((start, i) => {
    const end = at[i + 1];
    const on = marks
      .filter((m) => m.start <= start && m.end >= end && m.end > m.start)
      .sort((a, b) => a.lane - b.lane);
    const among = words !== undefined && words.start <= start && words.end >= end;
    const pieces = cutByLook(text.slice(start, end), start, looks, next);
    return pieces.map(({ text: part, look }, n) => ({
      text: part,
      marks: on,
      ends: n === pieces.length - 1 ? on.filter((m) => m.end === end) : [],
      words: among,
      ...(look ? { look } : {}),
    }));
  });
}

// ── The forms of a plural or a select ────────────────────────────────────────

/** A plural or a select in a text, with every form it can take. */
export interface RunForms {
  pivot: string;
  /** The form the text above shows. */
  shown: string;
  forms: { form: string; runs: Run[] }[];
}

const IN_THE_TEXT = { dropped: "the text above the forms draws it" };

const formsOf = (pivot: string | undefined, branches: Record<string, Run[]>): RunForms => {
  const read = otherBranch(branches);
  const forms = Object.entries(branches).map(([form, runs]) => ({ form, runs }));
  return {
    pivot: pivot ?? "",
    shown: forms.find((f) => f.runs === read)?.form ?? "",
    forms,
  };
};

/**
 * A text shows one form of a plural or a select, with a chip that says so.
 * This gathers the forms themselves, which a reader of the place in focus
 * needs to see: a mistake can sit in one form only.
 */
const FORMS: RunSpec<Run, RunForms | null> = {
  text: IN_THE_TEXT,
  ph: IN_THE_TEXT,
  pcOpen: IN_THE_TEXT,
  pcClose: IN_THE_TEXT,
  sub: IN_THE_TEXT,
  plural: (r) => formsOf(r.plural?.pivot, (r.plural?.forms ?? {}) as Record<string, Run[]>),
  select: (r) => formsOf(r.select?.pivot, (r.select?.cases ?? {}) as Record<string, Run[]>),
  // A run this build does not know has a chip of its own in the text.
  fallback: () => null,
};

/** The plurals and selects of a text, each with all its forms. */
export function runForms(runs: Run[]): RunForms[] {
  return projectRuns(runs, FORMS).filter((f): f is RunForms => f !== null && f.forms.length > 1);
}

// ── A long container ─────────────────────────────────────────────────────────

/**
 * How many lines a container shows on either side of the place at first. Few
 * enough before it that a phone opens with the place on its screen.
 */
const NEAR = { before: 3, after: 8 };
/** Fewer hidden lines than this are not worth a button, so they are shown. */
const WORTH_HIDING = 4;

/** Lines of a container the view holds and leaves out until they are asked for. */
export interface Gap {
  /** Names the gap, and stays the same as the passage grows. */
  id: string;
  side: PassageSide;
  /** The unit the lines come after. Absent when they open the container. */
  after?: string;
  count: number;
}

/** A long container cut to the text near its place. */
export interface NearPlace {
  units: PlacedUnit[];
  gaps: Gap[];
}

/**
 * The part of a container near its place. A section can hold a hundred units,
 * and a reader who asked about one would open the view on another. A row of a
 * table counts as one line. What names the rest stays: the heading the
 * container opens with, and the headings of a table that is cut. A gap stands
 * where its lines are missing, so a table cut below its headings has its gap
 * there.
 */
export function nearPlace(
  units: readonly PlacedUnit[],
  unfolded: ReadonlySet<string> = new Set(),
): NearPlace {
  const lines = linesOf(units, (u) => u.unit);
  const at = lines.findIndex((line) => line.some((u) => u.focus));
  if (at < 0) return { units: [...units], gaps: [] };

  const from = Math.max(0, at - NEAR.before);
  const table = lines[from][0].unit.cell?.table;
  const heads = headRows(
    lines.flat().map((u) => u.unit),
    table,
  );
  const near = (line: PlacedUnit[], i: number) =>
    (i >= from && i <= at + NEAR.after) ||
    (i === 0 && line[0].unit.role === "heading") ||
    (line[0].unit.cell?.table === table && heads.has(line[0].unit.cell?.row ?? 0));

  const kept: PlacedUnit[] = [];
  const gaps: Gap[] = [];
  for (let i = 0; i < lines.length;) {
    let end = i;
    while (end < lines.length && !near(lines[end], end)) end++;
    if (end > i) {
      const above = lines[i - 1];
      const after = above?.[above.length - 1].id;
      const side = i < at ? "before" : "after";
      const id = `${side}:${after ?? ""}`;
      if (end - i < WORTH_HIDING || unfolded.has(id)) kept.push(...lines.slice(i, end).flat());
      else gaps.push({ id, side, ...(after ? { after } : {}), count: end - i });
      i = end;
      continue;
    }
    kept.push(...lines[i]);
    i++;
  }
  return { units: kept, gaps };
}

// ── What the document does not show ─────────────────────────────────────────

/** What a view says between its texts about where they stand in the document. */
export interface Signs {
  /**
   * The first of the texts that are on no page, which stand together at the end
   * of a document. The heading of a web page or of a chapter has such texts too,
   * and what comes after them is the page.
   */
  others?: string;
  /** The first of each hidden row, and the name of each hidden sheet. */
  hidden: ReadonlySet<string>;
}

/** Where a view says that texts are on no page of the document, or hidden in it. */
export function signs(units: readonly PlacedUnit[], passage: Passage): Signs {
  const hidden = new Set<string>();
  let sheet = false;
  units.forEach(({ id, unit }, i) => {
    const above = units[i - 1]?.unit;
    const heading = unit.role === "heading";
    // The name of a hidden sheet says it for all of the sheet.
    sheet = unit.hidden === true && (heading || sheet);
    const along = sheet || (above?.hidden && above.cell?.row === unit.cell?.row);
    if (unit.hidden && (heading || !along)) hidden.add(id);
  });
  let from = units.length;
  while (units[from - 1]?.unit.outside) from--;
  const follows = from > 0 || passage.container.more_before || passage.before !== undefined;
  return { hidden, ...(follows && units[from] ? { others: units[from].id } : {}) };
}

// ── The document model ───────────────────────────────────────────────────────

/** How the preview kit draws each role. A new role does not compile without one. */
const LINE_ROLES: Record<PassageRole, NonNullable<RenderLine["role"]>> = {
  heading: "heading",
  paragraph: "body",
  list_item: "bullet",
  cell: "cell",
  caption: "caption",
  code: "code",
  button: "button",
  label: "label",
  link: "link",
  text: "body",
};

/** A blank line in a unit's text is a break its author made. */
const BLANK_LINE = /\n[^\S\n]*\n/;

/** Which text of a unit reads as its line: the one asked for where it exists. */
export function mainText(u: PlacedUnit, first: TextSide): PlacedText {
  return first === "source" ? u.source : (u.edition ?? u.source);
}

/** The other text of a unit, where it has two. */
export function otherText(u: PlacedUnit, first: TextSide): PlacedText | undefined {
  if (!u.edition) return undefined;
  return first === "source" ? u.edition : u.source;
}

/**
 * Whether the units read as keys and their texts: a catalog of strings that
 * say nothing more about themselves than their name.
 */
function readsAsKeys(units: readonly PlacedUnit[]): boolean {
  return units.length > 0 && units.every((u) => u.unit.role === "text" && !!u.unit.name);
}

/** Whether two units stand in the same cell of the same table. */
function sameCell(a: PassageCell, b: PassageCell | undefined): boolean {
  return a.table === b?.table && a.row === b.row && a.column === b.column;
}

/**
 * How a unit looks in the document. The cell of the place in focus holds more
 * than its text: what is recorded about it, and what a reader can do. Those need
 * the app's own colours, so there the colour of the cell goes behind its text.
 */
export function unitLook(
  { appearance, cell }: PassageUnit,
  place: PassageCell | undefined,
): DocumentLook | undefined {
  if (!cell?.background || !sameCell(cell, place)) return appearance;
  return { background: cell.background, ...appearance };
}

/** The units as the document the preview kit draws, each one by its role. */
export function passageDoc(
  passage: Passage,
  units: readonly PlacedUnit[],
  first: TextSide,
): RenderDoc {
  const keyed = readsAsKeys(units);
  // A gettext catalog names each message by its source text, and a column of
  // the same words beside it says nothing.
  const named = keyed && units.some((u) => u.unit.name !== u.source.text);
  const place = units.find((u) => u.focus)?.unit.cell;
  const lines = units.flatMap((u): RenderLine[] => {
    const { unit } = u;
    const main = mainText(u, first);
    const cell = unit.cell;
    const look = unitLook(unit, place);
    const line: RenderLine = {
      id: u.id,
      text: main.text,
      role: LINE_ROLES[unit.role] ?? "body",
      ...(main.locale ? { sourceLocale: main.locale } : {}),
      // A heading whose level nobody recorded is a heading all the same, and 2 is
      // the level a heading with none is read out at.
      ...(unit.role === "heading" ? { level: unit.level || 2 } : {}),
      ...(unit.marker ? { marker: unit.marker } : {}),
      ...(unit.role === "code" || BLANK_LINE.test(main.text) ? { preserveWhitespace: true } : {}),
      ...(named ? { key: unit.name } : {}),
      ...(look ? { look } : {}),
      ...(cell
        ? {
            cell: {
              table: cell.table,
              row: cell.row,
              column: cell.column,
              ...(cell.header ? { header: true } : {}),
              ...(cell.row_span ? { rowSpan: cell.row_span } : {}),
              ...(cell.column_span ? { columnSpan: cell.column_span } : {}),
              // A row that a narrowed answer leaves out is not an empty one.
              ...(cell.columns && !passage.only ? { columns: cell.columns } : {}),
              ...(cell.rows ? { rows: cell.rows } : {}),
              ...(cell.first ? { first: true } : {}),
              ...(cell.background && !sameCell(cell, place) ? { background: cell.background } : {}),
              ...(cell.blanks && !passage.only ? { blanks: cell.blanks } : {}),
            },
          }
        : {}),
      ...(unit.tables_before && !passage.only ? { tablesBefore: unit.tables_before } : {}),
      ...(unit.tables_after && !passage.only ? { tablesAfter: unit.tables_after } : {}),
    };
    const pictures = (at: PicturePlace): RenderLine[] =>
      (unit.pictures ?? []).flatMap((given, i, all): RenderLine[] => {
        if (given.at !== at) return [];
        const { slide, row, column, ...rest } = given;
        // The first picture of a slide names it for the others.
        const named = slide === undefined || all[i - 1]?.slide === slide;
        const picture = named ? rest : { ...rest, slide };
        return [
          {
            id: `${u.id}.picture.${i}`,
            text: "",
            role: "picture",
            picture,
            // It has a cell of its own in the table its text is in.
            ...(cell && row && column ? { cell: { table: cell.table, row, column } } : {}),
          },
        ];
      });
    // What stands after a text in the document is not after it in a narrowed one.
    return [...pictures("above"), line, ...(passage.only ? [] : pictures("below"))];
  });
  const format = passage.document.format ?? "";
  return keyed ? { kind: "list", format, lines } : { kind: "doc", format, paragraphs: lines };
}
