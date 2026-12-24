import { Fragment, useMemo } from "react";
import type { Run } from "@neokapi/kapi-format";
import type { EditorEntity } from "../model";
import {
  DirectionalText,
  cn,
  getDefaultRegistry,
  referenceCharacters,
  runsToSegments,
  semanticLabel,
  semanticTooltip,
  chipStyle,
  tagColors,
  type SpanInfo,
  type TagColorScheme,
} from "@neokapi/ui-primitives";
import { entityMarks, markEntities } from "../entityMarks";

/** The parts of a text that another text does not have. */
export interface ChangedParts {
  /** Stretches of the plain text, in code points, sorted and apart. */
  text: readonly { start: number; end: number }[];
  /** The inline codes, each by its number among the codes of the text. */
  codes: ReadonlySet<number>;
}

interface FormattedSourceDisplayProps {
  /** The content to show, as the runs the server serves it in. */
  runs: readonly Run[];
  /** Marks what another text does not have, where two are read side by side. */
  changed?: ChangedParts;
  /**
   * Entity annotations to underline, positioned over the plain text. Optional:
   * a target cell has none, and a source cell shows them only where the surface
   * has loaded them.
   */
  entities?: EditorEntity[];
  /**
   * The locale this text is written in (the source language, or the target
   * being displayed). Every caller should pass it: without it this reads
   * left-to-right regardless of the actual language.
   */
  locale?: string;
}

/** Map HTML open tags from the vocabulary to CSS styles for preview rendering. */
const htmlTagStyle: Record<string, React.CSSProperties> = {
  "<b>": { fontWeight: 700 },
  "<strong>": { fontWeight: 700 },
  "<i>": { fontStyle: "italic" },
  "<em>": { fontStyle: "italic" },
  "<u>": { textDecoration: "underline" },
  "<s>": { textDecoration: "line-through" },
  "<del>": { textDecoration: "line-through" },
  "<a>": { textDecoration: "underline", color: "rgb(34, 197, 94)" },
  "<code>": { fontFamily: "monospace", borderRadius: 2 },
  "<sub>": { verticalAlign: "sub", fontSize: "smaller" },
  "<sup>": { verticalAlign: "super", fontSize: "smaller" },
};

/** Derive CSS style from a span's vocabulary HTML rendering. */
function spanStyle(spanType: string): React.CSSProperties {
  const info = getDefaultRegistry().lookupOrFallback(spanType);
  const openTag = info.html.open;
  if (openTag) {
    // Normalize: extract just the tag name portion, e.g. '<b>' from '<b class="x">'
    const match = openTag.match(/^<(\w+)/);
    if (match) {
      return htmlTagStyle[`<${match[1]}>`] ?? {};
    }
  }
  return {};
}

/** Reduce tag bg opacity from ~0.15 to ~0.08 for a subtle tint. */
function tintBg(colors: TagColorScheme): string {
  return colors.bg.replace(/[\d.]+\)$/, "0.08)");
}

/** Slightly darker bg for code spans. */
function codeBg(colors: TagColorScheme): string {
  return colors.bg.replace(/[\d.]+\)$/, "0.2)");
}

/**
 * The indices of the tag segments whose other half is in the sequence: an
 * opening with a later closing of the same id, and that closing. Only a matched
 * pair formats the text between its halves. A half on its own (a draft that
 * wrote one tag form for another) is drawn as a pill, so it neither tints every
 * word after it nor disappears.
 */
function matchedTagSegments(segments: ReturnType<typeof runsToSegments>): Set<number> {
  const matched = new Set<number>();
  const open = new Map<string, number[]>();
  segments.forEach((seg, i) => {
    if (seg.type === "text") return;
    const span = seg.spanInfo;
    if (span.span_type === "opening") {
      open.set(span.id, [...(open.get(span.id) ?? []), i]);
    } else if (span.span_type === "closing") {
      const opening = open.get(span.id)?.pop();
      if (opening !== undefined) {
        matched.add(opening);
        matched.add(i);
      }
    }
  });
  return matched;
}

const CHANGED = "bg-primary/20 text-foreground shadow-[inset_0_-2px_0_0_var(--primary)]";
const CHANGED_CODE = "ring-2 ring-primary";

/**
 * One slice of the plain text with the changed stretches in it marked. `offset`
 * is the slice's own code-point offset, and `draw` draws each piece at its own.
 */
function markChanged(
  slice: string,
  offset: number,
  stretches: ChangedParts["text"],
  draw: (piece: string, at: number) => React.ReactNode,
): React.ReactNode {
  const chars = Array.from(slice);
  const end = offset + chars.length;
  const inside = stretches.filter((s) => s.end > offset && s.start < end);
  if (inside.length === 0) return draw(slice, offset);
  const piece = (from: number, to: number) =>
    draw(chars.slice(from - offset, to - offset).join(""), from);
  const parts: React.ReactNode[] = [];
  let at = offset;
  for (const s of inside) {
    const from = Math.max(s.start, at);
    const to = Math.min(s.end, end);
    if (from > at) parts.push(<Fragment key={at}>{piece(at, from)}</Fragment>);
    parts.push(
      <mark key={from} data-changed="" className={CHANGED}>
        {piece(from, to)}
      </mark>,
    );
    at = to;
  }
  if (at < end) parts.push(<Fragment key={at}>{piece(at, end)}</Fragment>);
  return parts;
}

interface StackEntry {
  span: SpanInfo;
  style: React.CSSProperties;
  colors: TagColorScheme;
}

/**
 * Read-only display of a run sequence with actual formatting applied.
 *
 * Instead of abstract tag chips, text is rendered with the visual
 * formatting each paired code implies (bold appears bold, links underlined,
 * etc.) plus a faint background tint in the category color.
 *
 * Placeholders (br, img) appear as small inline pills, matching
 * the TagChipComponent placeholder style. The runs are read through the
 * primitives' chip projection, which answers for every run kind: a plural or
 * select reads as its ICU spelling.
 */
export function FormattedSourceDisplay({
  runs,
  changed,
  entities,
  locale,
}: FormattedSourceDisplayProps) {
  const segments = useMemo(() => runsToSegments(runs), [runs]);

  // Entity positions are stated over the plain text: the text segments
  // concatenated, with the inline codes contributing nothing. They are
  // resolved once here and applied as each text segment is emitted.
  const marks = useMemo(
    () =>
      entityMarks(
        segments.reduce((text, seg) => (seg.type === "text" ? text + seg.value : text), ""),
        entities,
      ),
    [segments, entities],
  );

  const rendered = useMemo(() => {
    const elements: React.ReactNode[] = [];
    const stack: StackEntry[] = [];
    const paired = matchedTagSegments(segments);
    // Running code-point offset into the plain text, for the marks over it, and
    // the number of the code that comes next.
    let plainOffset = 0;
    let codeNumber = 0;

    for (let i = 0; i < segments.length; i++) {
      const seg = segments[i];

      const isChanged = seg.type === "tag" && (changed?.codes.has(codeNumber++) ?? false);
      const characters = seg.type === "tag" ? referenceCharacters(seg.spanInfo) : undefined;

      if (seg.type === "text" || characters !== undefined) {
        // Build merged style from all currently-open spans
        const mergedStyle: React.CSSProperties = {};
        const textDecorations: string[] = [];

        for (const entry of stack) {
          Object.assign(mergedStyle, entry.style);
          // Collect text-decoration values for merging
          if (entry.style.textDecoration) {
            textDecorations.push(entry.style.textDecoration as string);
          }
        }

        if (textDecorations.length > 0) {
          mergedStyle.textDecoration = textDecorations.join(" ");
        }

        // Background tint from innermost span
        if (stack.length > 0) {
          const inner = stack[stack.length - 1];
          const isCode = inner.style.fontFamily === "monospace";
          const bg = isCode ? codeBg(inner.colors) : tintBg(inner.colors);
          mergedStyle.backgroundColor = bg;
          mergedStyle.borderRadius = 2;
          mergedStyle.padding = "0 1px";
        }

        // Tooltip from innermost span
        const tooltip =
          stack.length > 0 ? semanticTooltip(stack[stack.length - 1].span) : undefined;

        // A character reference reads as text. It is a code all the same: it
        // has a number among the codes, and no width in the plain text the
        // marks are stated over.
        const text = seg.type === "text" ? seg.value : "";
        const offset = plainOffset;
        plainOffset += Array.from(text).length;

        elements.push(
          <span key={i} style={mergedStyle} title={tooltip}>
            {characters !== undefined && isChanged ? (
              <mark data-changed="" className={CHANGED}>
                {characters}
              </mark>
            ) : (
              (characters ??
              markChanged(text, offset, changed?.text ?? [], (piece, at) =>
                markEntities(piece, at, marks),
              ))
            )}
          </span>,
        );
      } else {
        // Tag segment
        const span = seg.spanInfo;
        const colors = tagColors(span);

        if (span.span_type === "opening" && paired.has(i)) {
          stack.push({ span, style: spanStyle(span.type), colors });
          // No visible element: the formatting applies to the enclosed text.
        } else if (span.span_type === "closing" && paired.has(i)) {
          // Pop matching entry
          for (let j = stack.length - 1; j >= 0; j--) {
            if (stack[j].span.id === span.id) {
              stack.splice(j, 1);
              break;
            }
          }
          // No visible element
        } else if (span.type === "struct:break") {
          // Line break: a return symbol, then an actual break.
          elements.push(
            <span key={i}>
              <span
                className={cn(
                  "text-gray-500/80 text-xs select-none cursor-default",
                  isChanged && CHANGED_CODE,
                )}
                data-changed={isChanged ? "" : undefined}
                title="Line break"
              >
                {"⏎"}
              </span>
              <br />
            </span>,
          );
        } else {
          // Placeholder: a small inline pill. The label comes from the
          // registry, which expands the vocabulary's template over the span, so
          // a variable chip names the variable rather than its type.
          const label = semanticLabel(span);

          elements.push(
            <span
              key={i}
              className={cn(
                "inline-flex items-center px-1 mx-px rounded-sm border text-[10px] font-mono font-medium leading-4 align-middle cursor-default select-none whitespace-nowrap",
                isChanged && CHANGED_CODE,
              )}
              style={chipStyle(span)}
              title={semanticTooltip(span)}
              data-inline-code={span.span_type}
              data-changed={isChanged ? "" : undefined}
              dir="ltr"
            >
              {label}
            </span>,
          );
        }
      }
    }

    return elements;
  }, [segments, marks, changed]);

  return <DirectionalText locale={locale}>{rendered}</DirectionalText>;
}
