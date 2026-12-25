// inlineContent — the two things every reading of a block's inline content has
// to draw, and the weave that puts them in the right order.
//
// A run sequence flattens into text plus the codes positioned in it (see
// `runsText` / `runsCodes`, both declared projections of the same sequence), and
// a surface layers overlay marks over that text. Text, codes and marks are three
// segmentations of one string, and reading them back in order is fiddly enough
// that the document preview and the keyed table would drift if each wrote it:
// a code inside an overlay splits the mark in two around it, and a code at the
// very end of a line lands after the last character.
//
// A code is read one of two ways (see ./inlineStyle): a PRESENTATIONAL code —
// bold, italic, monospace — wraps the text between its open and close in the
// real element, so a `<code>` pair reads as monospace rather than `[CODE]…/code`
// chips around plain text. An OPAQUE code — a placeholder, a link, a break —
// stands for something with no rendered form, so it stays a chip.

import React from "react";
import { cn } from "../../lib/utils";
import {
  chipDisplayLabel,
  chipStyle,
  isLineBreakCode,
  namedChipLabel,
  referenceCharacters,
  semanticTooltip,
} from "../editor/tagSemantics";
import { isLookElement, isPresentationalCode, presentationalTag } from "./inlineStyle";
import type { InlineCode } from "./renderDoc";
import type { ResolvedSpan, TextSegment } from "./overlayHighlight";
import styles from "./FormatPreview.module.css";

/**
 * One inline code as a chip: the vocabulary's short label in its type color,
 * with its role on the tooltip. What the page shows as text, such as a character
 * reference or the number a field gives, is drawn as that text. Deliberately the same pill the
 * editor's cell renderers draw, so a placeholder reads identically wherever it
 * is shown: a source that quietly lost its `{{name}}` reads as a translation
 * that invented one.
 *
 * A break ends the line, with nothing drawn for it. One that carries a mark
 * keeps its chip, so that the mark has something to go around.
 */
export function InlineCodeChip({
  code,
  plain = false,
  marked = false,
}: {
  code: InlineCode;
  /** A mark goes around the code. */
  marked?: boolean;
  /**
   * Draws the chip in the ink of the text, by the code's own name. For a
   * reading where a colour says how something stands with a check.
   */
  plain?: boolean;
}): React.ReactElement {
  const characters = code.span.page_text ?? referenceCharacters(code.span);
  if (characters !== undefined) {
    return (
      <span data-inline-code={code.span.span_type} data-characters="true">
        {characters}
      </span>
    );
  }
  const isBreak = isLineBreakCode(code.span);
  if (isBreak && !marked) {
    return <br data-inline-code={code.span.span_type} data-line-break="true" />;
  }
  const pill = (
    <span
      className={cn(styles.inlineCode, plain && styles.inlineCodePlain)}
      {...(plain ? {} : { style: chipStyle(code.span) })}
      title={semanticTooltip(code.span)}
      data-inline-code={code.span.span_type}
      {...(isBreak ? { "data-line-break": "true" } : {})}
      dir="ltr"
    >
      {plain ? namedChipLabel(code.span) : chipDisplayLabel(code.span)}
    </span>
  );
  if (!isBreak) return pill;
  return (
    <>
      {pill}
      <br />
    </>
  );
}

/**
 * One overlay-marked stretch of text, with its reason on the tooltip. The
 * document preview draws a richer mark, with a roll animation for a term; this
 * is the plain one, for a surface with no motion of its own.
 */
export function OverlayText({ segment }: { segment: TextSegment }): React.ReactElement {
  const overlay = segment.overlay;
  if (!overlay) return <>{segment.text}</>;
  return <PlainMark overlay={overlay}>{segment.text}</PlainMark>;
}

/**
 * The plain mark around whatever a resolved span covers: a stretch of text, or
 * the chip of an inline code a run anchor names. It carries the span's overlay
 * type and its emphasis as data attributes, so a style or a test can address
 * the one the reader came for apart from the ones drawn beside it.
 */
export function PlainMark({
  overlay,
  children,
}: {
  overlay: ResolvedSpan;
  children: React.ReactNode;
}): React.ReactElement {
  return (
    <mark
      className={cn(styles.overlay, overlay.style.className)}
      data-overlay-type={overlay.type}
      data-emphasis={overlay.emphasis}
      title={overlay.tooltip}
    >
      {children}
    </mark>
  );
}

/**
 * The zero-width span that marks an inline code, if one does: a run anchor on a
 * placeholder or a paired code names the code by id and sits at its offset,
 * because the code has no text of its own for a mark to cover.
 */
export function codeMarkFor(
  marks: readonly ResolvedSpan[] | undefined,
  code: InlineCode,
): ResolvedSpan | undefined {
  if (!marks) return undefined;
  return marks.find(
    (m) =>
      m.start === m.end &&
      m.code !== undefined &&
      m.code === code.span.id &&
      m.start === code.offset,
  );
}

/** Draws what a paired code encloses, in place of a chip on either side of it. */
export type WrapPair = (
  open: InlineCode,
  children: React.ReactNode[],
  key: string,
) => React.ReactNode;

/** One nesting level of the weave: a pair being filled, or the root. */
interface Frame {
  /** The element the frame closes into, or null to close into a fragment. */
  tag: keyof React.JSX.IntrinsicElements | null;
  /** The pair a host's {@link WrapPair} draws, by the code that opened it. */
  wrap?: { open: InlineCode; draw: WrapPair };
  children: React.ReactNode[];
  key: string;
}

/** Whether two codes are the halves of one pair. */
function samePair(open: InlineCode, close: InlineCode): boolean {
  return open.span.id === close.span.id && open.span.type === close.span.type;
}

/** Whether the pair the code at `i` opens is closed further on in the line. */
function closesLater(codes: readonly InlineCode[], i: number): boolean {
  return codes.some((c, j) => j > i && c.span.span_type === "closing" && samePair(codes[i], c));
}

/**
 * Whether the code at `i` shows as the style of the text it is around. An
 * element with nothing in it has no text to show, so it stays a chip.
 */
function isStyle(codes: readonly InlineCode[], i: number): boolean {
  const { span } = codes[i];
  if (!isPresentationalCode(span)) return false;
  if (!isLookElement(span)) return true;
  const next = codes[span.span_type === "opening" ? i + 1 : i - 1];
  const empty =
    next?.offset === codes[i].offset &&
    next.span.span_type !== span.span_type &&
    samePair(codes[i], next);
  return !empty;
}

/**
 * Weave a line's inline codes back into its overlay segments, in reading order,
 * rendering presentational codes as their real inline element.
 *
 * The two segmentations are independent: overlays cover ranges of text, codes
 * sit *between* characters, so a code inside an overlay splits that segment into
 * two marks around the code rather than dropping either. A presentational pair
 * (bold, italic, code) wraps the text and marks between its open and close in
 * the element, so an overlay over text inside a `<strong>` renders as a `<mark>`
 * inside that `<strong>`, and a code inside an overlay composes the same way.
 * Opaque codes (placeholders, links, breaks) render as chips in place.
 *
 * `limit` is how far the text has been revealed (a typewriter's visible prefix),
 * so a code appears only once its position has been reached; pass the full
 * length for a static reading. `renderText` draws one stretch of text, so a
 * caller can wrap it in its own mark or word diff; `renderCode` draws one
 * opaque code, so a caller can mark the chip a run anchor names. Absent, the
 * chip is drawn as it is. `pairFor` lets a caller draw an opaque pair, such as
 * a link, around the text it encloses. It is asked only about an opening whose
 * closing is in the line, so half a pair always stays a chip.
 */
export function weaveInline<S extends { text: string } = TextSegment>(
  segments: readonly S[],
  codes: readonly InlineCode[],
  limit: number,
  renderText: (segment: S, text: string, key: string) => React.ReactNode,
  renderCode?: (code: InlineCode, key: string) => React.ReactNode,
  pairFor?: (open: InlineCode) => WrapPair | undefined,
): React.ReactNode[] {
  const root: Frame = { tag: null, children: [], key: "root" };
  const stack: Frame[] = [root];
  const top = () => stack[stack.length - 1];
  let ci = 0;
  let key = 0;

  const emitText = (seg: S, text: string) => {
    if (!text) return;
    top().children.push(renderText(seg, text, `t${key++}`));
  };
  const closeFrame = () => {
    const frame = stack.pop()!;
    if (frame.wrap) {
      top().children.push(frame.wrap.draw(frame.wrap.open, frame.children, frame.key));
      return;
    }
    top().children.push(
      frame.tag
        ? React.createElement(frame.tag, { key: frame.key }, ...frame.children)
        : React.createElement(React.Fragment, { key: frame.key }, ...frame.children),
    );
  };
  const emitCode = (code: InlineCode, i: number) => {
    const span = code.span;
    // A presentational pair opens a frame and closes it into its real element;
    // everything in between (text, marks, other codes) nests inside.
    const style = isStyle(codes, i);
    if (span.span_type === "opening" && style) {
      stack.push({ tag: presentationalTag(span), children: [], key: `s${i}` });
      return;
    }
    if (span.span_type === "closing" && style) {
      if (stack.length > 1) closeFrame();
      return;
    }
    // An opaque pair the caller draws opens a frame of its own, and closes the
    // frames left open inside it.
    if (span.span_type === "opening" && pairFor && closesLater(codes, i)) {
      const draw = pairFor(code);
      if (draw) {
        stack.push({ tag: null, wrap: { open: code, draw }, children: [], key: `s${i}` });
        return;
      }
    }
    if (span.span_type === "closing") {
      const opened = stack.findIndex((f) => f.wrap !== undefined && samePair(f.wrap.open, code));
      if (opened > 0) {
        while (stack.length > opened) closeFrame();
        return;
      }
    }
    // An opaque code (placeholder, link, break, unknown) stays a chip.
    top().children.push(
      renderCode ? renderCode(code, `c${i}`) : <InlineCodeChip key={`c${i}`} code={code} />,
    );
  };
  const emitCodesAt = (offset: number) => {
    while (ci < codes.length && codes[ci].offset <= offset) {
      emitCode(codes[ci], ci);
      ci++;
    }
  };

  let pos = 0;
  for (const seg of segments) {
    const start = pos;
    const end = pos + seg.text.length;
    let cursor = start;
    while (ci < codes.length && codes[ci].offset < end) {
      const at = Math.max(codes[ci].offset, start);
      emitText(seg, seg.text.slice(cursor - start, at - start));
      cursor = at;
      emitCodesAt(at);
    }
    emitText(seg, seg.text.slice(cursor - start));
    pos = end;
  }
  // Codes trailing the last character (a closing tag at the end of a line).
  emitCodesAt(limit);
  // Close any presentational pair whose closing never came, so its text still
  // renders rather than vanishing with the open frame.
  while (stack.length > 1) closeFrame();
  return root.children;
}
