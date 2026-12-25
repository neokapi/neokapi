import React, { useMemo } from "react";
import type { BlankFill } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { drawLook, groundOf, textLook } from "@neokapi/kapi-format";
import { cn } from "../../lib/utils";
import { DirectionalText, type TextDirection } from "../../lib/text-direction";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "../ui/tooltip";
import { InlineCodeChip, codeMarkFor, weaveInline } from "./inlineContent";
import { highlightSpansByBlock, type PreviewHighlights } from "./highlights";
import { useBlockElementProps, type BlockAttrs, type BlockElementProps } from "./blockElement";
import DataPreview, { type DataCodeSource } from "./DataPreview";
import { isKeyedFormat } from "./formatFamily";
import { lookProps, type LookProps } from "./look";
import type {
  InlineCode,
  RenderCell,
  RenderDoc,
  RenderLine,
  RenderPage,
  RenderSection,
  RenderSheet,
  RenderSlide,
  RenderTableSize,
} from "./renderDoc";
import { colLabel, lineSideText, treeToRenderDoc } from "./renderDoc";
import RenderedDocument, { type RenderedBlocks } from "./RenderedDocument";
import type { ResolveImage } from "./ownBytes";
import { sheetGrid } from "./sheetGrid";
import type { ContentNode, ContentTree, OverlayView } from "./types";
import {
  resolveOverlaySpans,
  segmentText,
  type ResolvedSpan,
  type TextSegment,
} from "./overlayHighlight";
import {
  useTextTransition,
  type TransitionEffect,
  type TypewriterGranularity,
} from "./useTextTransition";
import { SlotText } from "slot-text/react";
import type { SlotOptions } from "slot-text";
import "slot-text/style.css";
import styles from "./FormatPreview.module.css";

// FormatPreview — a structure-aware, annotation-aware preview that renders ANY
// neokapi format from a ContentTree (or a normalized RenderDoc). The structural
// shape (slides / sheet / pages / doc / list / sections) is decided by
// treeToRenderDoc's data-driven dispatch, so a new format degrades gracefully.
//
// It renders either the source runs or a chosen target locale's runs, highlights
// each block's stand-off overlays (color-coded by type, with a tooltip), and
// animates the source→target swap with a crossfade, typewriter, or slot-text
// roll effect (honoring prefers-reduced-motion).

/** Which side of each block to render. */
export type PreviewSide = "source" | (string & {});

export type { BlockAttrs };

export interface FormatPreviewProps {
  /** The engine output to render. Provide one of `tree` or `doc`. */
  tree?: ContentTree;
  /** A pre-normalized render model (overrides `tree` when both are given). */
  doc?: RenderDoc;
  /** The "before" model; when present, changed words are highlighted vs it. */
  before?: RenderDoc;
  /** Which side to render — "source" or a target locale key (default "source"). */
  side?: PreviewSide;
  /** Show overlay highlights (default true). */
  annotations?: boolean;
  /**
   * Render the document flush to its container — drop the inner slide/page frame
   * (border, radius, inter-slide gap) so the content bleeds edge to edge. Used
   * for thumbnails where the host (e.g. a grid card) supplies the only frame.
   */
  flush?: boolean;
  /** Restrict overlay highlights to these types (undefined = all). */
  overlayTypes?: string[];
  /** Source→target transition effect (default "none"). */
  transition?: TransitionEffect;
  /** Typewriter granularity when transition === "typewriter" (default "word"). */
  typewriter?: TypewriterGranularity;
  /**
   * Stagger each line's typewriter/slot start by `line index * this` ms, so lines
   * reveal one after another instead of all at once (default 0 = simultaneous).
   */
  typewriterStagger?: number;
  /** Force reduced-motion (instant) — for tests. */
  reducedMotion?: boolean;
  /** Show spreadsheet column letters / row numbers (default true). */
  gridHeaders?: boolean;
  /**
   * Called with a block's id when its element is activated (click, Enter or
   * Space). Present, every block becomes a button-roled, focusable target — the
   * document itself is the way to select a block, so a host needs no list
   * beside it.
   */
  onSelectBlock?: (id: string) => void;
  /** The currently selected block, marked `aria-current` and styled as such. */
  selectedBlockId?: string;
  /** Per-block class name and `data-*` markers (see BlockAttrs). */
  blockAttrs?: (id: string) => BlockAttrs | undefined;
  /**
   * The written-back file, for the keyed reading's code view. Supplied by a
   * host that can produce one; absent, the keyed reading shows the table alone.
   */
  code?: DataCodeSource;
  /**
   * Force the keyed reading on or off. Absent, the format's family decides: a
   * catalog-keyvalue document reads as a key table, everything else as a
   * document.
   */
  keyed?: boolean;
  /**
   * Spans a host asks to have marked, by block id: a check finding's run anchor
   * on the side it addresses. Drawn as marks beside the tree's own overlays,
   * with the finding's tone; the one in focus underlined, the others dimmed.
   */
  highlights?: PreviewHighlights;
  /**
   * What the document is drawn on. `paper` (the default) is a light page in
   * any theme. `app` takes the ink, the card and the borders of the app
   * around it, for a reading that is part of a screen.
   */
  surface?: "paper" | "app";
  /**
   * Draws a line's text in place of the preview's own reading. The preview
   * still draws the block around it: a heading, a list item, a table cell.
   * Return inline content only.
   */
  renderContent?: (line: RenderLine) => React.ReactNode;
  /**
   * Draws around a block's finished element, or beneath it: a source under its
   * translation, a frame around the block in focus. In a cell or an entry it
   * receives the content, and what it returns stays inside.
   */
  renderBlock?: (line: RenderLine, block: React.ReactElement) => React.ReactElement;
  /**
   * What to draw between two rows of a table whose numbers do not follow on.
   * Only the host knows whether the rows between are blank, left out or still
   * to be read. Return nothing, and the two rows stand together.
   */
  renderRowGap?: (
    above: readonly RenderLine[],
    below: readonly RenderLine[],
  ) => React.ReactNode | undefined;
  /**
   * Gives the address to load a picture from. A document chooses the addresses
   * in it, and loading one tells its author that somebody opened it. So only a
   * picture that holds its own bytes is drawn by default, any other shows its
   * text, and a host that knows an address is safe answers here.
   */
  resolveImage?: ResolveImage;
  className?: string;
}

// ── Context for the leaf <LineText> renderer ─────────────────────────────────

interface PreviewCtx {
  side: PreviewSide;
  annotations: boolean;
  overlayFilter?: Set<string>;
  transition: TransitionEffect;
  typewriter: TypewriterGranularity;
  stagger: number;
  reducedMotion?: boolean;
  beforeIndex: Map<string, string> | null;
  /** The document's source locale, used for `dir`/`lang` on the source side. */
  sourceLocale?: string;
  onSelectBlock?: (id: string) => void;
  selectedBlockId?: string;
  blockAttrs?: (id: string) => BlockAttrs | undefined;
  /** The host's highlights for one block on one side, located over its text. */
  highlightsFor?: (id: string, side: string) => ResolvedSpan[] | undefined;
  renderContent?: (line: RenderLine) => React.ReactNode;
  renderBlock?: (line: RenderLine, block: React.ReactElement) => React.ReactElement;
  renderRowGap?: FormatPreviewProps["renderRowGap"];
}

const Ctx = React.createContext<PreviewCtx | null>(null);

function useCtx(): PreviewCtx {
  const c = React.useContext(Ctx);
  if (!c) throw new Error("FormatPreview line rendered outside provider");
  return c;
}

// ── Writing direction ────────────────────────────────────────────────────────

/**
 * The locale of the text currently rendered for a line: the chosen target
 * locale when the line has that target, else the block's (or the document's)
 * source locale, which is also what the line falls back to showing.
 */
function activeLocale(line: RenderLine | undefined, ctx: PreviewCtx): string | undefined {
  if (!line) return ctx.side !== "source" ? ctx.side : ctx.sourceLocale;
  return lineSideText(line, ctx.side, ctx.sourceLocale).locale;
}

/**
 * {@link DirectionalText}'s `locale`/`dir` props for a line's block element.
 * Code is always laid out left-to-right — source code has no RTL reading
 * order even inside an RTL document, and mirroring it would scramble
 * brackets and indentation.
 */
function lineDirProps(line: RenderLine, ctx: PreviewCtx): { locale?: string; dir?: TextDirection } {
  if (line.role === "code") return { dir: "ltr" };
  return { locale: activeLocale(line, ctx) };
}

// ── Block element: identity, host decoration, selection ─────────────────────

/**
 * `useBlockProps` gives one block's element its identity (`data-block-id`), the
 * host's decoration, and button semantics when the host listens for selection.
 * The contract itself lives in ./blockElement, shared with the keyed table.
 */
function useBlockProps(id: string, ownClass?: string): BlockElementProps {
  const ctx = useCtx();
  return useBlockElementProps({
    id,
    attrs: ctx.blockAttrs?.(id),
    selected: ctx.selectedBlockId === id,
    ...(ctx.onSelectBlock ? { onSelect: ctx.onSelectBlock } : {}),
    ...(ownClass ? { className: ownClass } : {}),
    selectableClass: styles.selectable,
    selectedClass: styles.selected,
  });
}

// ── before-model lookup (word diff) ──────────────────────────────────────────

function indexById(doc: RenderDoc | undefined): Map<string, string> | null {
  if (!doc) return null;
  const map = new Map<string, string>();
  const add = (l: RenderLine | undefined) => {
    if (l) map.set(l.id, l.text);
  };
  doc.slides?.forEach((s) => {
    add(s.title);
    s.bullets.forEach(add);
  });
  (doc.sheets ?? (doc.sheet ? [doc.sheet] : [])).forEach((sh) => {
    add(sh.title);
    sh.cells.forEach(add);
  });
  doc.paragraphs?.forEach(add);
  doc.pages?.forEach((p) => p.lines.forEach(add));
  doc.sections?.forEach((s) => s.lines.forEach(add));
  doc.lines?.forEach(add);
  return map;
}

/** The overlays of each block that has some, by block id. */
function overlaysByBlock(tree: ContentTree): ReadonlyMap<string, OverlayView[]> {
  const out = new Map<string, OverlayView[]>();
  const visit = (node: ContentNode) => {
    if (node.kind === "block" && node.id && node.overlays?.length) out.set(node.id, node.overlays);
    node.children?.forEach(visit);
  };
  tree.root.forEach(visit);
  return out;
}

const TOKEN_RE = /(\s+|[^\s]+)/g;
function tokenize(text: string): string[] {
  return text.match(TOKEN_RE) ?? [];
}

type DiffSpan = { text: string; changed: boolean };

function diffSpans(next: string, prev: string | undefined): DiffSpan[] {
  if (prev === undefined || prev === next) return [{ text: next, changed: false }];
  const a = tokenize(prev);
  const b = tokenize(next);
  const spans: DiffSpan[] = [];
  for (let i = 0; i < b.length; i++) {
    const tok = b[i];
    const isSpace = /^\s+$/.test(tok);
    const changed = !isSpace && a[i] !== tok;
    const last = spans[spans.length - 1];
    if (last && last.changed === changed) last.text += tok;
    else spans.push({ text: tok, changed });
  }
  return spans;
}

// ── Slot-text roll (transition="slot") ───────────────────────────────────────

// The hero "writing" effect: each line visibly rolls from its previous value to
// the new one (source → pseudo → Japanese) via slot-text. slot-text only rolls
// on text changes *after* mount, so SlotLine mounts showing `from` and, after an
// optional stagger `delay`, sets `target` to trigger the roll. It renders plain
// text (no overlay segmentation) — the stages that opt into slot carry no
// annotations.
const SLOT_OPTIONS: SlotOptions = { stagger: 24, duration: 280 };

// A deterministic, same-length letter scramble of `s` (spaces preserved) — the
// "from" value that lets a term decode/roll into place when it's annotated.
const SCRAMBLE_CHARS = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz";
function scramble(s: string): string {
  let out = "";
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (/\s/.test(c)) {
      out += c;
      continue;
    }
    out += SCRAMBLE_CHARS[(s.charCodeAt(i) * 7 + i * 31) % SCRAMBLE_CHARS.length];
  }
  return out;
}

function SlotLine({
  from,
  target,
  delay = 0,
}: {
  from: string;
  target: string;
  delay?: number;
}): React.ReactElement {
  const [text, setText] = React.useState(from);
  const started = React.useRef(false);
  React.useEffect(() => {
    if (!started.current) {
      started.current = true;
      if (from === target) return; // nothing to roll
      const t = setTimeout(() => setText(target), Math.max(0, delay));
      return () => clearTimeout(t);
    }
    setText(target);
  }, [from, target, delay]);
  return <SlotText text={text} options={SLOT_OPTIONS} />;
}

// ── Leaf text renderer: side + transition + overlays + diff ──────────────────

/**
 * LineText renders one RenderLine's active-side text, applying (in order): the
 * source→target transition (typewriter reveals a growing prefix; slot rolls the
 * whole line), overlay highlights for the visible text, and a before/after word
 * diff when no overlays apply to a token.
 */
function LineText({ line, seq = 0 }: { line: RenderLine; seq?: number }): React.ReactElement {
  const ctx = useCtx();
  // A block with no translation yet reads as its source rather than as a hole
  // in the document: a partially translated document is still a document, and
  // the block's status says the target is outstanding. The codes and the
  // writing direction follow the text that is read, so a fallback shows the
  // source's codes in the source's direction.
  const { text: fullText, codes } = lineSideText(line, ctx.side, ctx.sourceLocale);

  // Remember the previously-rendered text so a slot roll can start from it.
  const prevFullText = React.useRef(fullText);
  React.useEffect(() => {
    prevFullText.current = fullText;
  }, [fullText]);

  const { visible, done, cycle } = useTextTransition(fullText, {
    effect: ctx.transition,
    granularity: ctx.typewriter,
    delay: ctx.stagger > 0 ? ctx.stagger * seq : 0,
    reducedMotion: ctx.reducedMotion,
  });

  // The host's marks on this line, clipped to the revealed prefix like the
  // overlays below, so a mark appears as the typewriter reaches it.
  const marks = useMemo<ResolvedSpan[]>(() => {
    const all = ctx.highlightsFor?.(line.id, ctx.side);
    if (!all || all.length === 0) return [];
    const limit = visible.length;
    return all
      .filter((m) => m.start <= limit)
      .map((m) => (m.end > limit ? { ...m, end: limit } : m));
  }, [ctx.highlightsFor, line.id, ctx.side, visible.length]);

  // Resolve overlays against the *visible* prefix so highlights appear as the
  // typewriter reveals the words they cover. The host's marks join them after,
  // so on equal footing a mark wins the text it shares with an overlay.
  const spans = useMemo<ResolvedSpan[]>(() => {
    const sideRuns =
      ctx.side !== "source" && line.targets?.[ctx.side] ? line.targetRuns?.[ctx.side] : line.runs;
    const limit = visible.length;
    const own = ctx.annotations
      ? resolveOverlaySpans(line.overlays, ctx.side, sideRuns, ctx.overlayFilter)
          .filter((s) => s.start < limit || (s.start === limit && s.end === limit))
          .map((s) => (s.end > limit ? { ...s, end: limit } : s))
      : [];
    if (marks.length === 0) return own;
    return [...own, ...marks].sort((a, b) => a.start - b.start || b.end - a.end);
  }, [
    ctx.annotations,
    ctx.side,
    ctx.overlayFilter,
    line.overlays,
    line.runs,
    line.targetRuns,
    line.targets,
    visible,
    marks,
  ]);

  const segments = useMemo<TextSegment[]>(() => segmentText(visible, spans), [visible, spans]);

  // before/after diff only when there are no overlays (overlays own the styling)
  // and no codes (which split the text into pieces the word diff can't align).
  const prev = spans.length === 0 && codes.length === 0 ? ctx.beforeIndex?.get(line.id) : undefined;

  // A content memory-leveraged line: rolls into its memory match wrapped in a "from memory"
  // highlight. The "tm" overlay is a line-level marker (not a rendered span).
  const memoryLine =
    !!ctx.annotations &&
    (line.overlays?.some((o) => o.type === "tm" && o.side === ctx.side) ?? false);

  // The rendered text's own direction. Stated on this inline span too (not
  // only on the block element the host renders it into) because a `dir`
  // attribute also makes the element a bidi *isolate* per HTML's suggested
  // rendering, so an RTL cell can sit in an LTR table (or an LTR key beside
  // an RTL value) without either reordering the other.
  const dirProps = lineDirProps(line, ctx);

  // Slot roll: render the line via slot-text, starting from the previous value.
  // It rolls one string, so a line's inline codes are not shown while it rolls —
  // the stages that opt into slot carry no annotations either.
  // (Reduced motion falls through to the instant text path.)
  if (ctx.transition === "slot" && !ctx.reducedMotion) {
    const roll = (
      <SlotLine
        from={prevFullText.current}
        target={fullText}
        delay={ctx.stagger > 0 ? ctx.stagger * seq : 0}
      />
    );
    return (
      <DirectionalText {...dirProps} className={cn(memoryLine && styles.memoryHit)}>
        {roll}
      </DirectionalText>
    );
  }

  const showCaret = ctx.transition === "typewriter" && !done && !ctx.reducedMotion;
  const fadeKey = ctx.transition === "crossfade" ? cycle : undefined;

  return (
    <DirectionalText
      key={fadeKey}
      {...dirProps}
      className={cn(
        ctx.transition === "crossfade" && styles.fade,
        showCaret && styles.caret,
        memoryLine && styles.memoryHit,
      )}
    >
      {inlineNodes(segments, codes, visible.length, prev, marks)}
    </DirectionalText>
  );
}

/**
 * Weave a line's inline codes back into its overlay segments, in reading order.
 *
 * The two segmentations are independent — overlays cover ranges of text, codes
 * sit *between* characters — so a code inside an overlay splits that segment
 * into two marks around the chip rather than dropping either. `limit` is how far
 * the text has been revealed (the typewriter's visible prefix), so a code
 * appears only once its position has been reached.
 */
function inlineNodes(
  segments: TextSegment[],
  codes: InlineCode[],
  limit: number,
  prev: string | undefined,
  marks: readonly ResolvedSpan[],
): React.ReactNode[] {
  return weaveInline(
    segments,
    codes,
    limit,
    (seg, text, key) =>
      seg.overlay ? (
        <OverlayMark key={key} overlay={seg.overlay}>
          {text}
        </OverlayMark>
      ) : (
        <DiffText key={key} text={text} prev={prev} />
      ),
    // A run anchor names an inline code, which has no text for a mark to cover,
    // so the mark goes around the chip drawn for it.
    (code, key) => {
      const mark = codeMarkFor(marks, code);
      const chip = <InlineCodeChip code={code} />;
      return mark ? (
        <OverlayMark key={key} overlay={mark}>
          {chip}
        </OverlayMark>
      ) : (
        <React.Fragment key={key}>{chip}</React.Fragment>
      );
    },
  );
}

function OverlayMark({
  overlay: ov,
  children,
}: {
  overlay: ResolvedSpan;
  children: React.ReactNode;
}): React.ReactElement {
  const ctx = useCtx();
  // A term decodes/rolls into place as its highlight sweeps in (the annotation
  // "effect"). slot-text rolls from a same-length scramble to the term.
  const content =
    ov.type === "term" && !ctx.reducedMotion && typeof children === "string" ? (
      <SlotLine from={scramble(children)} target={children} />
    ) : (
      children
    );
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <mark
          className={cn(styles.overlay, ov.style.className)}
          data-overlay-type={ov.type}
          data-emphasis={ov.emphasis}
        >
          {content}
        </mark>
      </TooltipTrigger>
      <TooltipContent>{ov.tooltip}</TooltipContent>
    </Tooltip>
  );
}

function DiffText({ text, prev }: { text: string; prev: string | undefined }): React.ReactElement {
  // Note: word diff against the whole previous line is approximate when text is a
  // segment, but segments only split on overlays — when prev is set there are no
  // overlays, so `text` is the whole line and the diff is exact.
  const spans = useMemo(() => diffSpans(text, prev), [text, prev]);
  return (
    <>
      {spans.map((s, i) =>
        s.changed ? (
          <mark key={i} className={styles.changed}>
            {s.text}
          </mark>
        ) : (
          <React.Fragment key={i}>{s.text}</React.Fragment>
        ),
      )}
    </>
  );
}

/** A line's content: the host's own drawing of it, else the preview's. */
function LineContent({ line, seq = 0 }: { line: RenderLine; seq?: number }): React.ReactElement {
  const { renderContent } = useCtx();
  return renderContent ? <>{renderContent(line)}</> : <LineText line={line} seq={seq} />;
}

// ── Structure renderers ──────────────────────────────────────────────────────

function SlideTitle({ line }: { line: RenderLine }): React.ReactElement {
  const ctx = useCtx();
  return (
    <DirectionalText
      as="div"
      {...lineDirProps(line, ctx)}
      {...useBlockProps(line.id, styles.slideTitle)}
    >
      <LineContent line={line} seq={0} />
    </DirectionalText>
  );
}

function SlideBullet({ line, seq }: { line: RenderLine; seq: number }): React.ReactElement {
  const ctx = useCtx();
  return (
    <DirectionalText as="li" {...lineDirProps(line, ctx)} {...useBlockProps(line.id)}>
      <LineContent line={line} seq={seq} />
    </DirectionalText>
  );
}

function Slides({ slides }: { slides: RenderSlide[] }): React.ReactElement {
  return (
    <div className={styles.slideDeck}>
      {slides.map((slide) => (
        <div key={slide.name} className={styles.slide}>
          {slide.title && <SlideTitle line={slide.title} />}
          {slide.bullets.length > 0 && (
            <ul className={styles.slideBullets}>
              {slide.bullets.map((b, i) => (
                <SlideBullet key={b.id} line={b} seq={i + 1} />
              ))}
            </ul>
          )}
        </div>
      ))}
    </div>
  );
}

function Cell({ cell }: { cell: RenderCell }): React.ReactElement {
  const ctx = useCtx();
  return (
    <DirectionalText as="td" {...lineDirProps(cell, ctx)} {...useBlockProps(cell.id, styles.cell)}>
      <LineContent line={cell} />
    </DirectionalText>
  );
}

function Sheet({
  sheet,
  gridHeaders,
}: {
  sheet: RenderSheet;
  gridHeaders: boolean;
}): React.ReactElement {
  const { columns, rows } = useMemo(() => sheetGrid(sheet), [sheet]);
  // The columns share the width of the table, so this one says what it needs.
  const rowHead = { width: `calc(${String(sheet.rows).length}ch + 0.9rem)` };
  return (
    <div className={styles.sheetWrap}>
      {sheet.title && <Line line={sheet.title} />}
      <table className={styles.sheet}>
        <tbody>
          {gridHeaders && (
            <tr className={styles.colHead}>
              <td className={styles.corner} style={rowHead} aria-hidden="true" />
              {columns.map(({ from, count }) =>
                count === 1 ? (
                  <td key={from}>{colLabel(from)}</td>
                ) : (
                  <td
                    key={from}
                    className={styles.sheetFold}
                    title={emptyColumns(count)}
                    aria-label={emptyColumns(count)}
                  >
                    ⋯
                  </td>
                ),
              )}
            </tr>
          )}
          {rows.map(({ band, places }) => (
            <tr key={band.from}>
              {gridHeaders && (
                <td className={styles.rowHead}>{band.count === 1 ? band.from + 1 : "⋯"}</td>
              )}
              {places.map(({ cell, span }, i) =>
                cell ? (
                  <Cell key={cell.id} cell={cell} />
                ) : (
                  <td
                    key={`blank-${i}`}
                    className={cn(styles.cell, band.count > 1 && styles.sheetFoldNote)}
                    {...(span > 1 ? { colSpan: span } : {})}
                  >
                    {band.count > 1 && i === 0 && emptyRows(band.count)}
                  </td>
                ),
              )}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

const emptyColumns = (count: number) =>
  t("{count, plural, one {# empty column} other {# empty columns}}", { count });

const emptyRows = (count: number) =>
  t("{count, plural, one {# empty row} other {# empty rows}}", { count });

/**
 * Render one line's block element. Split from `lineEl` so it can read the
 * preview context (writing direction) — `lineEl` stays a plain mapper usable
 * directly in `.map(lineEl)`.
 */
function Line({ line, index = 0 }: { line: RenderLine; index?: number }): React.ReactElement {
  const ctx = useCtx();
  const dirProps = lineDirProps(line, ctx);
  const { className, ...look } = lineLook(line);
  const own = useBlockProps(line.id, cn(lineClass(line), className) || undefined);
  const blockProps = { ...own, ...look };
  const block = lineBlock(
    line,
    dirProps,
    blockProps,
    <LineContent line={line} seq={index} />,
    !ctx.onSelectBlock,
  );
  return ctx.renderBlock ? ctx.renderBlock(line, block) : block;
}

/** Roles with a look of their own, which a document's colours do not change. */
const DRAWN_AS = new Set<RenderLine["role"]>(["code", "button", "label", "link"]);

/** How the document shows a line, on the colour of its cell where it is in one. */
export function lineLook(line: Pick<RenderLine, "role" | "look" | "cell">): LookProps {
  if (!line.look || DRAWN_AS.has(line.role)) return {};
  const look = textLook(line.look, line.role === "heading", groundOf(line.cell?.background));
  const { className, ...drawn } = lookProps(look);
  if (!look.background) return { className, ...drawn };
  return { className: cn(className, styles.groundText), ...drawn };
}

/** The class of a line's own element, by its role. */
function lineClass(line: RenderLine): string | undefined {
  switch (line.role) {
    case "code":
      return styles.code;
    case "heading":
      return styles.heading;
    case "bullet":
      return undefined;
    case "caption":
      return styles.caption;
    case "button":
      return styles.uiButton;
    case "label":
      return styles.uiLabel;
    case "link":
      return styles.uiLink;
    default:
      return cn(styles.para, line.preserveWhitespace && styles.preserve);
  }
}

/** A line's element, by its role, with the block's props on it. */
function lineBlock(
  line: RenderLine,
  dirProps: { locale?: string; dir?: TextDirection },
  blockProps: BlockElementProps,
  content: React.ReactElement,
  plain: boolean,
): React.ReactElement {
  switch (line.role) {
    // Code is preformatted, monospaced, and never typeset as prose: markdown
    // markers inside it are literal characters, and its whitespace is
    // meaningful.
    case "code":
      return (
        <DirectionalText
          as="pre"
          {...dirProps}
          {...blockProps}
          data-code-language={line.codeLanguage}
        >
          <code>{content}</code>
        </DirectionalText>
      );
    case "heading":
      return (
        <DirectionalText
          as="div"
          {...dirProps}
          {...(plain && line.level ? { role: "heading", "aria-level": line.level } : {})}
          {...blockProps}
          data-level={line.level}
        >
          {content}
        </DirectionalText>
      );
    // The list is the typographic frame; the item is the block, so the
    // selection affordance sits on the <li> rather than the <ul> around it.
    case "bullet":
      return (
        <DirectionalText as="ul" {...dirProps} className={styles.bulletList}>
          <li {...blockProps}>{content}</li>
        </DirectionalText>
      );
    // A string of an interface is drawn as what it is on the screen it comes
    // from, and does nothing: it is a picture of the control, so it takes no
    // role and no tab stop.
    case "button":
    case "label":
    case "link":
      return (
        <DirectionalText as="div" {...dirProps} className={styles.uiRow}>
          <span {...blockProps}>{content}</span>
        </DirectionalText>
      );
    default:
      return (
        <DirectionalText as="p" {...dirProps} {...blockProps}>
          {content}
        </DirectionalText>
      );
  }
}

function lineEl(p: RenderLine, index = 0): React.ReactElement {
  return <Line key={p.id} line={p} index={index} />;
}

function Doc({ paragraphs }: { paragraphs: RenderLine[] }): React.ReactElement {
  return (
    <div className={styles.page}>
      {groupCells(paragraphs).map((g) => {
        if (g.kind === "line") return lineEl(g.line, g.index);
        if (g.kind === "blank") return <BlankTable key={g.id} size={g.size} />;
        return g.kind === "table" ? (
          <DocTable key={g.cells[0].id} cells={g.cells} />
        ) : (
          <CellList key={g.cells[0].id} cells={g.cells} />
        );
      })}
    </div>
  );
}

// ── Tables in a document ─────────────────────────────────────────────────────

/** What a document draws in one piece: a line, a table, or cells with no place. */
type DocPiece =
  | { kind: "line"; line: RenderLine; index: number }
  | { kind: "blank"; id: string; size: RenderTableSize }
  | { kind: "table" | "cells"; cells: RenderLine[] };

/**
 * Gathers the lines that follow one another in one table. A line belongs to a
 * table by its place in it, whatever its role: a list item inside a cell is
 * still a list item. Cells whose place is not known stay together as a list.
 */
export function groupCells(lines: readonly RenderLine[]): DocPiece[] {
  const out: DocPiece[] = [];
  const blanks = (line: RenderLine, side: "before" | "after") => {
    const sizes = side === "before" ? line.tablesBefore : line.tablesAfter;
    sizes?.forEach((size, i) => out.push({ kind: "blank", id: `${line.id}.${side}.${i}`, size }));
  };
  lines.forEach((line, index) => {
    blanks(line, "before");
    if (!line.cell && line.role !== "cell") {
      out.push({ kind: "line", line, index });
    } else {
      const kind = line.cell ? "table" : "cells";
      const last = out[out.length - 1];
      if (last && last.kind === kind && last.cells[0].cell?.table === line.cell?.table) {
        last.cells.push(line);
      } else {
        out.push({ kind, cells: [line] });
      }
    }
    blanks(line, "after");
  });
  return out;
}

/**
 * A table of a document, each cell where its place says, and an empty cell where
 * the document has no text. A table read in part shows that part, and a heading
 * row that is not among its cells is not made up. The table scrolls in a
 * box of its own, so a wide one never moves the page around it, and its first
 * column stays in view, because that is where a row says what it is about.
 */
function DocTable({ cells }: { cells: RenderLine[] }): React.ReactElement {
  const ctx = useCtx();
  const { renderRowGap } = ctx;
  const rows = useMemo(
    () => tableGrid(cells, (above, below) => !!renderRowGap?.(above, below)),
    [cells, renderRowGap],
  );
  const first = rows[0]?.places[0]?.column;
  // Nothing reaches into the first row, so its cells are as wide as the table.
  const width = rows[0]?.places.reduce((n, p) => n + p.columnSpan, 0);
  return (
    <DirectionalText
      as="div"
      {...lineDirProps(cells[0], ctx)}
      className={styles.docTableBox}
      data-scroll-box="true"
      role="region"
      aria-label={t("Table")}
      tabIndex={0}
    >
      <table className={styles.docTable}>
        <tbody>
          {rows.map(({ row, places }, i) => {
            const above = rows[i - 1];
            const gap =
              above && row - above.row > 1
                ? ctx.renderRowGap?.(linesIn(above.places), linesIn(places))
                : undefined;
            const heads =
              places.some((p) => p.header) && places.every((p) => p.header || isBlank(p));
            return (
              <React.Fragment key={row}>
                {gap && (
                  <tr className={styles.docTableGap}>
                    <td colSpan={width}>
                      <div>{gap}</div>
                    </td>
                  </tr>
                )}
                <tr>
                  {places.map((p) => {
                    const Cell = p.header ? "th" : "td";
                    const stays = p.column === first && p.columnSpan === 1;
                    const ground = lookProps(drawLook({ background: p.background }));
                    const look = [
                      styles.docCell,
                      stays && styles.docCellStays,
                      heads && isBlank(p) && styles.docCellAmongHeads,
                      ground.className,
                    ];
                    return (
                      <Cell
                        key={p.column}
                        {...ground}
                        className={cn(look)}
                        {...(p.header ? { scope: heads ? "col" : "row" } : {})}
                        {...(p.rowSpan > 1 ? { rowSpan: p.rowSpan } : {})}
                        {...(p.columnSpan > 1 ? { colSpan: p.columnSpan } : {})}
                        {...(stays ? { "data-stays": "true" } : {})}
                      >
                        {p.lines.map(lineEl)}
                      </Cell>
                    );
                  })}
                </tr>
              </React.Fragment>
            );
          })}
        </tbody>
      </table>
    </DirectionalText>
  );
}

/** The most cells drawn of a table with no text. A larger one has one column. */
const MOST_BLANK = 1000;

/** A table with no text in it. */
function BlankTable({ size }: { size: RenderTableSize }): React.ReactElement {
  const rows = countOf(size.rows, MOST_BLANK);
  const columns = countOf(size.columns, MOST_COLUMNS);
  const across = Array.from({ length: rows * columns > MOST_BLANK ? 1 : columns }, (_, i) => i);
  const fills = useMemo(() => fillsByRow([{ blanks: size.blanks }]), [size]);
  return (
    <div className={styles.docTableBox}>
      <table className={styles.docTable}>
        <tbody>
          {Array.from({ length: rows }, (_, row) => {
            const colors = [...(fills.get(row + 1) ?? [])];
            return (
              <tr key={row}>
                {across.map((column) => {
                  const background = fillAt(colors, column + 1)?.background;
                  const { className, style } = lookProps(drawLook({ background }));
                  return (
                    <td key={column} className={cn(styles.docCell, className)} style={style} />
                  );
                })}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

const isBlank = (place: TablePlace) => place.lines.length === 0;

const linesIn = (places: readonly TablePlace[]) => places.flatMap((p) => p.lines);

/** One place in a table row: what is in the cell, or nothing in a blank one. */
export interface TablePlace {
  column: number;
  /** The lines in the cell. A cell can hold several, one under the other. */
  lines: RenderLine[];
  header: boolean;
  /** How many of the rows drawn the cell covers. */
  rowSpan: number;
  columnSpan: number;
  /** The colour of the cell in the document. */
  background?: { value: string };
}

/** The most columns and rows a cell can cover in HTML. */
const MOST_COLUMNS = 1000;
const MOST_ROWS = 65534;

/** A position or a span as a document gives it, and 1 where it gives no such number. */
function countOf(n: number | undefined, most = Number.MAX_SAFE_INTEGER): number {
  return n !== undefined && Number.isSafeInteger(n) && n >= 1 ? Math.min(n, most) : 1;
}

/** The colour of empty cells side by side in a row. */
interface Fill {
  column: number;
  /** The column where the colour no longer reaches. */
  end: number;
  background: { value: string };
}

/** The colours of the empty cells of a table, by row and from left to right. */
function fillsByRow(places: readonly { blanks?: readonly BlankFill[] }[]): Map<number, Fill[]> {
  const byRow = new Map<number, Fill[]>();
  for (const { blanks } of places) {
    for (const { row, column, columns, background } of blanks ?? []) {
      if (countOf(row) !== row || countOf(column) !== column || !groundOf(background)) continue;
      const fill = { column, end: column + countOf(columns, MOST_COLUMNS), background };
      const at = byRow.get(row);
      if (at) at.push(fill);
      else byRow.set(row, [fill]);
    }
  }
  for (const fills of byRow.values()) fills.sort((a, b) => a.column - b.column);
  return byRow;
}

/**
 * The colour of the empty cell in a column. The caller goes through the columns
 * from left to right, and the fills it has passed are taken off the list.
 */
function fillAt(fills: Fill[], column: number): Fill | undefined {
  while (fills.length > 0 && fills[0].end <= column) fills.shift();
  return fills[0] !== undefined && fills[0].column <= column ? fills[0] : undefined;
}

/** A cell while its table is laid out. */
interface GridCell {
  column: number;
  /** The column and the row where the cell no longer reaches. */
  end: number;
  until: number;
  lines: RenderLine[];
  header: boolean;
  background?: { value: string };
  /** Where the cell is drawn, from its first row on. */
  place?: TablePlace;
}

/**
 * The rows of a table from the places its lines name, with a blank wherever a
 * row has no cell and no cell above or beside it reaches in.
 *
 * A table that states its columns gets every one of them, and the rows with no
 * text between the rows here, above the line it begins with, and below its last
 * one. `heldBack` says that the rows between two rows are not empty: the view
 * leaves them out. Any other table, such as a worksheet, has the columns where a
 * cell starts or ends, and the rows that hold a cell.
 *
 * The numbers come from a document, which can claim anything, so the work and
 * the size of the result follow the cells that exist. A cell reaches no further
 * than the next cell, so a false span never hides one, and into no more rows once
 * the table has far more covered places than cells.
 *
 * `layOut` in core/projection does the same for a document converted or opened
 * from a file. Both are tested on core/projection/testdata/table-layout.json.
 */
export function tableGrid(
  lines: readonly RenderLine[],
  heldBack?: (above: RenderLine[], below: RenderLine[]) => boolean,
): { row: number; places: TablePlace[] }[] {
  const byRow = new Map<number, Map<number, GridCell>>();
  let lastStart = 1;
  let stated = 0;
  let begins = false;
  let lastRow = 1;
  for (const line of lines) {
    if (!line.cell) continue;
    const row = countOf(line.cell.row);
    const column = countOf(line.cell.column);
    lastStart = Math.max(lastStart, column);
    lastRow = Math.max(lastRow, row, countOf(line.cell.rows));
    begins ||= line.cell.first ?? false;
    const columnCount = countOf(line.cell.columns);
    if (line.cell.columns !== undefined && columnCount <= MOST_COLUMNS) {
      stated = Math.max(stated, columnCount);
    }
    const at = byRow.get(row) ?? new Map<number, GridCell>();
    byRow.set(row, at);
    const cell = at.get(column);
    if (cell) {
      cell.lines.push(line);
      cell.background ??= line.cell.background;
    } else
      at.set(column, {
        column,
        end: column + countOf(line.cell.columnSpan, MOST_COLUMNS),
        until: row + countOf(line.cell.rowSpan, MOST_ROWS),
        lines: [line],
        header: line.cell.header ?? false,
        background: line.cell.background,
      });
  }
  const filled = [...byRow.entries()]
    .sort(([a], [b]) => a - b)
    .map(([row, at]) => ({ row, own: [...at.values()].sort((a, b) => a.column - b.column) }));

  // How many blanks a table may have beside its cells, and how many places of
  // the rows below its merged cells may cover.
  const most = 20 * lines.length + 1000;
  const rows: { row: number; own: GridCell[] }[] = [];
  let budget = most;
  const blankRows = (from: number, to: number) => {
    if (stated === 0 || to - from > budget) return;
    budget -= Math.max(to - from, 0);
    for (let row = from; row < to; row++) rows.push({ row, own: [] });
  };
  const linesOf = (own: readonly GridCell[]) => own.flatMap((cell) => cell.lines);
  for (const [i, at] of filled.entries()) {
    const above = filled[i - 1];
    if (above) {
      const apart = at.row - above.row > 1 && heldBack?.(linesOf(above.own), linesOf(at.own));
      if (!apart) blankRows(above.row + 1, at.row);
    } else if (begins) {
      blankRows(1, at.row);
    }
    rows.push(at);
  }
  blankRows((filled[filled.length - 1]?.row ?? lastRow) + 1, lastRow + 1);

  // A table that states its columns ends there, or where its last cell starts.
  const end = Math.max(stated, lastStart) + 1;
  const edges = new Set<number>(stated > 0 ? [1, end] : []);
  for (const { own } of filled) {
    for (const [i, cell] of own.entries()) {
      cell.end = Math.min(cell.end, own[i + 1]?.column ?? end);
      edges.add(cell.column).add(cell.end);
    }
  }
  // Cells scattered over a large grid leave far more blanks than there are
  // cells. The blanks beside one another are then drawn as one.
  const wide = stated > 0 && (end - 1) * rows.length > most;
  const fills = fillsByRow(lines.flatMap((line) => line.cell ?? []));
  if (stated > 0 && !wide) {
    for (let column = 1; column < end; column++) edges.add(column);
  } else {
    for (const { row } of rows) {
      for (const fill of fills.get(row) ?? []) {
        if (fill.column < end) edges.add(fill.column).add(Math.min(fill.end, end));
      }
    }
  }
  const columns = [...edges].sort((a, b) => a - b);
  const indexOf = new Map(columns.map((column, i) => [column, i]));
  const width = columns.length - 1;
  const sparse = wide || width * rows.length > most;

  let reaching: GridCell[] = [];
  let covered = 0;
  return rows.map(({ row, own }) => {
    const places: TablePlace[] = [];
    const colors = fills.get(row) ?? [];
    const blanks = (from: number, to: number) => {
      for (let i = from; i < to;) {
        const fill = fillAt(colors, columns[i]);
        // The blanks drawn as one end where the colour changes.
        const change = fill ? fill.end : (colors[0]?.column ?? end);
        const step = sparse ? Math.min(indexOf.get(Math.min(change, end)) ?? to, to) - i : 1;
        places.push({
          column: columns[i],
          lines: [],
          header: false,
          rowSpan: 1,
          columnSpan: step,
          ...(fill ? { background: fill.background } : {}),
        });
        i += step;
      }
    };

    // What reaches in from above, up to the first row with a cell in its way.
    let next = 0;
    const fromAbove = reaching.filter((cell) => {
      while (next < own.length && own[next].column < cell.column) next++;
      return cell.until > row && !(next < own.length && own[next].column < cell.end);
    });
    const across = [...fromAbove, ...own].sort((a, b) => a.column - b.column);

    let drawnTo = 0;
    for (const [i, cell] of across.entries()) {
      const start = indexOf.get(cell.column)!;
      blanks(drawnTo, start);
      if (cell.place) {
        cell.place.rowSpan++;
      } else {
        cell.end = Math.min(cell.end, across[i + 1]?.column ?? cell.end);
        cell.place = {
          column: cell.column,
          lines: cell.lines,
          header: cell.header,
          rowSpan: 1,
          columnSpan: indexOf.get(cell.end)! - start,
          ...(cell.background ? { background: cell.background } : {}),
        };
        places.push(cell.place);
      }
      drawnTo = indexOf.get(cell.end)!;
    }
    blanks(drawnTo, width);
    for (const cell of fromAbove) covered += cell.end - cell.column;
    reaching = covered > most ? [] : across;
    return { row, places };
  });
}

/** Cells whose place in their table is not known: one to a line, in order. */
function CellList({ cells }: { cells: RenderLine[] }): React.ReactElement {
  return (
    <div className={styles.cellList} role="list">
      {cells.map((c) => (
        <div key={c.id} role="listitem" className={styles.cellRow}>
          <Line line={c} />
        </div>
      ))}
    </div>
  );
}

function Pages({ pages }: { pages: RenderPage[] }): React.ReactElement {
  return (
    <div className="flex flex-col gap-2">
      {pages.map((pg) => (
        <div key={pg.name} className={styles.page}>
          <div className={styles.pageLabel}>{pg.name}</div>
          {pg.lines.map(lineEl)}
        </div>
      ))}
    </div>
  );
}

function Entry({ line, seq }: { line: RenderLine; seq: number }): React.ReactElement {
  const ctx = useCtx();
  return (
    <div {...useBlockProps(line.id, styles.entry)}>
      {line.key && (
        // A catalog key is an identifier, not prose: always LTR, and
        // isolated so it cannot be reordered by an adjacent RTL value.
        <bdi dir="ltr" className={styles.entryKey} title={line.key}>
          {line.key}
        </bdi>
      )}
      {/* dir/lang go on entryText, not the row (.entry is a flex row with the
          key pinned to a fixed-width column): dir on the row itself would
          reverse flex item order for an RTL value, swapping the always-LTR
          key to the far side instead of just right-aligning the value. */}
      <DirectionalText as="div" {...lineDirProps(line, ctx)} className={styles.entryText}>
        {ctx.renderBlock ? (
          ctx.renderBlock(
            line,
            <div>
              <LineContent line={line} seq={seq} />
            </div>,
          )
        ) : (
          <LineContent line={line} seq={seq} />
        )}
      </DirectionalText>
    </div>
  );
}

function List({ lines }: { lines: RenderLine[] }): React.ReactElement {
  return (
    <div className={styles.list}>
      {lines.map((l, i) => (
        <Entry key={l.id} line={l} seq={i} />
      ))}
    </div>
  );
}

function Sections({ sections }: { sections: RenderSection[] }): React.ReactElement {
  return (
    <div className={styles.page}>
      {sections.map((sec) => (
        <div
          key={sec.name + sec.depth}
          className={styles.section}
          style={{ marginLeft: `${sec.depth * 0.75}rem` }}
        >
          <div className={styles.sectionTitle}>{sec.name}</div>
          {sec.lines.map(lineEl)}
        </div>
      ))}
    </div>
  );
}

// ── Body dispatch ────────────────────────────────────────────────────────────

function PreviewBody({
  doc,
  gridHeaders,
}: {
  doc: RenderDoc;
  gridHeaders: boolean;
}): React.ReactElement {
  switch (doc.kind) {
    case "slides":
      return <Slides slides={doc.slides ?? []} />;
    case "sheet":
      return (
        <>
          {(doc.sheets ?? (doc.sheet ? [doc.sheet] : [])).map((sheet) => (
            <Sheet key={sheet.name} sheet={sheet} gridHeaders={gridHeaders} />
          ))}
        </>
      );
    case "doc":
      return <Doc paragraphs={doc.paragraphs ?? []} />;
    case "pages":
      return <Pages pages={doc.pages ?? []} />;
    case "sections":
      return <Sections sections={doc.sections ?? []} />;
    case "list":
    default:
      return <List lines={doc.lines ?? []} />;
  }
}

// ── Public component ─────────────────────────────────────────────────────────

export default function FormatPreview({
  tree,
  doc,
  before,
  side = "source",
  annotations = true,
  flush = false,
  overlayTypes,
  transition = "none",
  typewriter = "word",
  typewriterStagger = 0,
  reducedMotion,
  gridHeaders = true,
  onSelectBlock,
  selectedBlockId,
  blockAttrs,
  code,
  keyed,
  highlights,
  surface = "paper",
  renderContent,
  renderBlock,
  renderRowGap,
  resolveImage,
  className,
}: FormatPreviewProps): React.ReactElement {
  const model = useMemo<RenderDoc>(() => {
    if (doc) return doc;
    if (tree) return treeToRenderDoc(tree);
    return { kind: "list", format: "", locales: [], lines: [] };
  }, [doc, tree]);

  const beforeIndex = useMemo(() => indexById(before), [before]);
  const overlayFilter = useMemo(
    () => (overlayTypes ? new Set(overlayTypes) : undefined),
    [overlayTypes],
  );

  // The host's highlights, located over each block's text once per tree rather
  // than once per line drawn. A pre-normalized `doc` carries no runs to locate
  // them over, so they draw only from a tree.
  const highlightIndex = useMemo(
    () => highlightSpansByBlock(doc ? undefined : tree, highlights),
    [doc, tree, highlights],
  );
  const highlightsFor = useMemo(
    () =>
      highlightIndex.size === 0
        ? undefined
        : (id: string, side: string) => highlightIndex.get(id)?.get(side),
    [highlightIndex],
  );

  // When the engine ships a projected render AST (ContentTree.render) and the
  // call is the plain source preview — no explicit `doc`/`before` override and
  // no animation — render it faithfully (real inline formatting + reconstructed
  // tables, preview-fidelity #1/#2), with the block's overlays marked on its
  // words. Diff and typewriter previews keep the structured RenderDoc path,
  // which segments flat text, and so does a host that listens for selection,
  // decorates blocks or brings highlights of its own.
  const useProjection =
    !doc &&
    !before &&
    transition === "none" &&
    side === "source" &&
    !!tree?.render &&
    !onSelectBlock &&
    !blockAttrs &&
    !highlightsFor &&
    !renderContent &&
    !renderBlock;

  const ctx = useMemo<PreviewCtx>(
    () => ({
      side,
      annotations,
      overlayFilter,
      transition,
      typewriter,
      stagger: typewriterStagger,
      reducedMotion,
      beforeIndex,
      sourceLocale: model.sourceLocale,
      onSelectBlock,
      selectedBlockId,
      blockAttrs,
      highlightsFor,
      renderContent,
      renderBlock,
      renderRowGap,
    }),
    [
      side,
      annotations,
      overlayFilter,
      transition,
      typewriter,
      typewriterStagger,
      reducedMotion,
      beforeIndex,
      model.sourceLocale,
      onSelectBlock,
      selectedBlockId,
      blockAttrs,
      highlightsFor,
      renderContent,
      renderBlock,
      renderRowGap,
    ],
  );

  const blocks = useMemo<RenderedBlocks | undefined>(() => {
    if (!useProjection || !tree) return undefined;
    const overlays = annotations ? overlaysByBlock(tree) : undefined;
    return {
      propsFor: (id) => ({
        "data-block-id": id,
        ...(id === selectedBlockId ? { className: styles.selected } : {}),
      }),
      marksFor: (node) =>
        resolveOverlaySpans(overlays?.get(node.blockId ?? ""), "source", node.runs, overlayFilter),
      renderMark: (mark, children, key) => (
        <OverlayMark key={key} overlay={mark}>
          {children}
        </OverlayMark>
      ),
    };
  }, [useProjection, tree, annotations, overlayFilter, selectedBlockId]);

  // A catalog-keyvalue document reads as a key table: its units are addressed
  // by a key path, and a column of strings with no keys beside them is what a
  // reviewer cannot navigate. The reading follows the format's family from the
  // registry, so a host routes nothing itself; `keyed` overrides it either way.
  const readsAsKeys = keyed ?? (!doc && !!tree && isKeyedFormat(tree.format));

  return (
    <TooltipProvider delayDuration={150}>
      <Ctx.Provider value={ctx}>
        <div
          className={cn(
            "kapi-reference",
            styles.root,
            surface === "app" && styles.app,
            flush && styles.flush,
            className,
          )}
        >
          {readsAsKeys && tree ? (
            <DataPreview
              tree={tree}
              {...(side !== "source" ? { locale: side } : {})}
              {...(model.sourceLocale ? { sourceLocale: model.sourceLocale } : {})}
              {...(onSelectBlock ? { onSelectBlock } : {})}
              {...(selectedBlockId ? { selectedBlockId } : {})}
              {...(blockAttrs ? { blockAttrs } : {})}
              {...(code ? { code } : {})}
              {...(highlights ? { highlights } : {})}
            />
          ) : useProjection && tree?.render ? (
            <RenderedDocument
              node={tree.render}
              locale={model.sourceLocale}
              blocks={blocks}
              {...(resolveImage ? { resolveImage } : {})}
            />
          ) : (
            <PreviewBody doc={model} gridHeaders={gridHeaders} />
          )}
        </div>
      </Ctx.Provider>
    </TooltipProvider>
  );
}
