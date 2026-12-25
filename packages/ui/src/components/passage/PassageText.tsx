import type { PassagePicture } from "@neokapi/contract-types";
import { codeKind, type CodeKind } from "@neokapi/kapi-format";
import * as React from "react";
import { DirectionalText } from "../../lib/text-direction";
import { cn } from "../../lib/utils";
import { semanticCategory } from "../editor/tagSemantics";
import { DocumentPicture } from "../preview/DocumentPicture";
import { InlineCodeChip, weaveInline, type WrapPair } from "../preview/inlineContent";
import { lookProps } from "../preview/look";
import type { InlineCode } from "../preview/renderDoc";
import { MarkIcon, MarkTrigger } from "./MarkPopover";
import { textPieces, type PlacedMark, type PlacedText, type TextPiece } from "./place";
import { asksForSomething, markTone } from "./marks";
import styles from "./PassageView.module.css";

/**
 * What a pair of codes that names an element draws around its words. A link
 * reads as its words: its two halves say nothing to a reader. An element with
 * no look of its own here, such as a component, keeps its two chips.
 */
const PAIRS: Partial<Record<CodeKind, WrapPair>> = {
  link: (_open, children, key) => (
    <span key={key} className={styles.link}>
      {children}
    </span>
  ),
  bold: (_open, children, key) => <strong key={key}>{children}</strong>,
  italic: (_open, children, key) => <em key={key}>{children}</em>,
  code: (_open, children, key) => <code key={key}>{children}</code>,
};

const drawPair = ({ span }: InlineCode): WrapPair | undefined =>
  semanticCategory(span) === "linking" ? PAIRS.link : PAIRS[codeKind(span.type, span.sub_type)];

/** How many lines fit under a line of text. A mark past them is in the details. */
const MAX_LANES = 3;

/** The words, with one line under them for each mark, in the pattern of its kind. */
function Underlined({
  marks,
  children,
}: {
  marks: readonly PlacedMark[];
  children: React.ReactNode;
}): React.ReactElement {
  return (
    <>
      {marks
        .filter((m) => m.lane < MAX_LANES)
        .reduce<React.ReactNode>(
          (inside, m) => (
            <span
              className={styles.underline}
              data-kind={m.mark.kind}
              data-tone={markTone(m.mark)}
              data-lane={m.lane}
            >
              {inside}
            </span>
          ),
          children,
        )}
    </>
  );
}

export interface PassageTextProps {
  placed: PlacedText;
  /**
   * The text is the place asked for. A mark that asks for something carries the
   * icon of its kind there, which the quieter text around it leaves out.
   */
  focus?: boolean;
  /** The pictures of the unit. Each one in the text is drawn where its code is. */
  pictures?: readonly PassagePicture[];
  className?: string;
}

/**
 * One edition of a unit, read as its document reads it: styles as styles, codes
 * as chips, links as their words, and every mark on the words the engine placed
 * it on.
 */
export function PassageText({
  placed,
  focus = false,
  pictures,
  className,
}: PassageTextProps): React.ReactElement {
  const pieces = React.useMemo(() => textPieces(placed), [placed]);

  const nodes = React.useMemo(() => {
    // A mark can be drawn in several pieces, where another mark or a code cuts
    // it. The first piece is the one Tab stops at.
    const stopped = new Set<PlacedMark>();
    const drawn = new Map<TextPiece, number>();
    const firstPiece = (marks: readonly PlacedMark[]) => {
      const fresh = marks.some((m) => !stopped.has(m));
      for (const m of marks) stopped.add(m);
      return fresh;
    };

    // What the document shows goes around what is recorded, so that a line under
    // the words is drawn in an ink that can be read on their background.
    const text = (piece: TextPiece, part: string, key: string) =>
      piece.look ? (
        <span key={key} {...lookProps(piece.look)}>
          {words(piece, part, key)}
        </span>
      ) : (
        words(piece, part, key)
      );

    const words = (piece: TextPiece, part: string, key: string) => {
      const upTo = (drawn.get(piece) ?? 0) + part.length;
      drawn.set(piece, upTo);
      const read = piece.words ? (
        <mark className={styles.words} data-passage-words="true">
          {part}
        </mark>
      ) : (
        part
      );
      if (piece.marks.length === 0) return <React.Fragment key={key}>{read}</React.Fragment>;
      const icons = focus && upTo === piece.text.length ? piece.ends : [];
      return (
        <MarkTrigger
          key={key}
          marks={piece.marks.map((m) => m.mark)}
          tabStop={firstPiece(piece.marks)}
          data-passage-mark={piece.marks.map((m) => m.mark.kind).join(" ")}
        >
          <Underlined marks={piece.marks}>{read}</Underlined>
          {icons
            .filter((m) => asksForSomething(m.mark))
            .map((m, i) => (
              <MarkIcon key={i} mark={m.mark} className={styles.markIcon} />
            ))}
        </MarkTrigger>
      );
    };

    const code = (c: InlineCode, key: string) => {
      const on = placed.marks.filter(
        (m) => m.end === m.start && m.code === c.span.id && m.start === c.offset,
      );
      const drawn = pictures?.filter((p) => p.code === c.span.id) ?? [];
      const chip =
        drawn.length > 0 ? (
          drawn.map((p, i) => <DocumentPicture key={i} picture={p} />)
        ) : (
          <InlineCodeChip code={c} plain marked={on.length > 0} />
        );
      if (on.length === 0) return <React.Fragment key={key}>{chip}</React.Fragment>;
      return (
        <MarkTrigger
          key={key}
          marks={on.map((m) => m.mark)}
          tabStop={firstPiece(on)}
          className={styles.onCode}
          data-tone={markTone(on[0].mark)}
          data-passage-mark={on.map((m) => m.mark.kind).join(" ")}
        >
          {chip}
          {focus &&
            on.map((m, i) => <MarkIcon key={i} mark={m.mark} className={styles.markIcon} />)}
        </MarkTrigger>
      );
    };

    return weaveInline(pieces, placed.codes, placed.text.length, text, code, drawPair);
  }, [pieces, placed, focus, pictures]);

  return (
    <DirectionalText
      locale={placed.locale}
      translate="no"
      className={cn(styles.text, className)}
      data-passage-side={placed.side}
    >
      {nodes}
    </DirectionalText>
  );
}
