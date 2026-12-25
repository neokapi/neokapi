// A run sequence drawn for reading. Placeholders are chips that show a
// variable's name or word the code's kind; a paired code draws its content
// as styled text, with no tags. Nothing shows a code's native data: every
// code goes through codeDisplays and CodeChip. The projection is a RunSpec
// over every run kind, so no kind can be dropped without saying so; a plural
// or select shows every form, labelled.
//
// Marks (terms) arrive as run anchors computed by the engine and are drawn
// where they point: the component matches no text of its own. The looks of a
// document (its colours and sizes) arrive placed on the text in the same way.
import {
  codeDisplays,
  cutByLook,
  LOOK_SCALE,
  matchedPairs,
  projectRuns,
  runsPlainText,
  textRunPartsForAnchor,
  type AnchorLike,
  type DrawnLook,
  type ModelRunSpec,
  type PlacedLook,
  type Run,
} from "@neokapi/kapi-format";
import { Fragment, type ReactNode } from "react";
import { Platform, Text, useColorScheme, type TextStyle } from "react-native";

import { CodeChip } from "./CodeChip";

export interface RunTextProps {
  runs: readonly Run[];
  /** Larger text for the card's main reading. */
  size?: "base" | "lg" | "xl";
  /** Secondary ink, for the source above a translation. */
  muted?: boolean;
  /**
   * `translation` draws the runs in the translation's ink and a serif face,
   * so a reader tells a translation from its source at a glance.
   */
  tone?: "translation";
  testID?: string;
  /** Spans to mark, such as terms, each opening something when tapped. */
  marks?: readonly RunMark[];
  /** How the document shows the whole text. Its background is the caller's to draw. */
  look?: DrawnLook;
  /** How the document shows parts of the text (placeLooks). */
  looks?: readonly PlacedLook[];
}

/** A span of the runs to mark, by run anchor, and what tapping it does. */
export interface RunMark {
  anchor: AnchorLike;
  onPress: () => void;
}

/** A marked part of one text run, as UTF-16 indices into its text. */
interface MarkedPart {
  start: number;
  end: number;
  mark: RunMark;
}

/**
 * The marked parts of each text run, top-level or inside a form, in order,
 * keyed by the run.
 * Where two marks overlap, the one that starts first is kept.
 */
export function markedParts(
  runs: readonly Run[],
  marks: readonly RunMark[],
): Map<Run, MarkedPart[]> {
  const out = new Map<Run, MarkedPart[]>();
  for (const mark of marks) {
    // The anchor's path leads into a plural or select form when the term sits
    // there, and the form is drawn below with the same run objects.
    for (const part of textRunPartsForAnchor(runs, mark.anchor)) {
      out.set(part.run, [...(out.get(part.run) ?? []), { start: part.start, end: part.end, mark }]);
    }
  }
  for (const [run, parts] of out) {
    parts.sort((a, b) => a.start - b.start);
    out.set(
      run,
      parts.filter((p, i) => i === 0 || p.start >= parts[i - 1].end),
    );
  }
  return out;
}

/** How the parts of a text look in its document, and what draws them. */
interface Looks {
  placed: readonly PlacedLook[];
  /** The first look that ends after the text drawn so far. */
  next: { index: number };
  style: (look: DrawnLook) => TextStyle;
  /** Whether the whole text stands on a colour of the document's. */
  ground: boolean;
}

function markText(text: string, parts: readonly MarkedPart[], ground = false): ReactNode[] {
  const out: ReactNode[] = [];
  let at = 0;
  parts.forEach((p, j) => {
    if (p.start > at) out.push(text.slice(at, p.start));
    out.push(
      <Text
        key={j}
        testID="run-mark"
        accessibilityRole="button"
        onPress={p.mark.onPress}
        className={ground ? "underline" : "text-primary underline"}
      >
        {text.slice(p.start, p.end)}
      </Text>,
    );
    at = p.end;
  });
  if (at < text.length) out.push(text.slice(at));
  return out;
}

function branchList(
  prefix: string,
  branches: Record<string, Run[] | undefined>,
  parts?: Map<Run, MarkedPart[]>,
): ReactNode {
  return Object.entries(branches).map(([form, runs]) => (
    <Text key={`${prefix}-${form}`}>
      {"\n"}
      <Text className="text-muted-foreground text-xs">{form}: </Text>
      {renderRuns(runs ?? [], `${prefix}-${form}`, parts)}
    </Text>
  ));
}

// Text inside a paired code reads as marked: underlined and tinted, the way
// a link or a styled span sits in a sentence.
export const IN_PAIR = "bg-chip/40 underline decoration-dotted";

/** The same on a colour of the document's, whose ink was chosen for it. */
const IN_PAIR_ON_GROUND = "underline decoration-dotted";

/**
 * Text inside a pair, marked over its words only. A line break ends the mark
 * and a stretch of only spaces carries none, so the tint never runs across an
 * empty line or the space at the end of one.
 */
function pairText(text: string, key: string, ground = false): ReactNode {
  return (
    <Text key={key}>
      {text.split(/(\s+)/).map((piece, j) =>
        piece === "" ? null : /^\s+$/.test(piece) ? (
          piece
        ) : (
          <Text key={j} testID="run-in-pair" className={ground ? IN_PAIR_ON_GROUND : IN_PAIR}>
            {piece}
          </Text>
        ),
      )}
    </Text>
  );
}

function spec(
  runs: readonly Run[],
  prefix: string,
  parts?: Map<Run, MarkedPart[]>,
  looks?: Looks,
): ModelRunSpec<ReactNode> {
  const code = codeDisplays(runs);
  // Only a pair whose two halves are both here marks the text between them.
  // A half on its own (a draft that wrote one tag form for another) is drawn
  // as a code, and the text after it reads as plain text.
  const paired = matchedPairs(runs);
  let i = 0;
  let depth = 0;
  const key = () => `${prefix}-${i++}`;
  // Where the text drawn so far ends, for the looks. A code has no width.
  let at = 0;
  const textNode = (
    text: string,
    marked: readonly MarkedPart[] | undefined,
    k: string,
    ground = looks?.ground,
  ) => {
    if (marked?.length)
      return (
        <Text key={k} className={depth > 0 ? (ground ? IN_PAIR_ON_GROUND : IN_PAIR) : undefined}>
          {markText(text, marked, ground)}
        </Text>
      );
    return depth > 0 ? pairText(text, k, ground) : <Text key={k}>{text}</Text>;
  };
  return {
    text: (r) => {
      const k = key();
      const marked = parts?.get(r);
      if (!looks) return textNode(r.text, marked, k);
      let from = 0;
      const nodes = cutByLook(r.text, at, looks.placed, looks.next).map((piece, j) => {
        const [start, end] = [from, from + piece.text.length];
        from = end;
        const inside = marked?.flatMap((m) =>
          m.start < end && m.end > start
            ? [{ ...m, start: Math.max(m.start, start) - start, end: Math.min(m.end, end) - start }]
            : [],
        );
        const node = textNode(
          piece.text,
          inside,
          `${k}-${j}`,
          looks.ground || !!piece.look?.background,
        );
        return piece.look ? (
          <Text key={`${k}-${j}`} testID="run-look" style={looks.style(piece.look)}>
            {node}
          </Text>
        ) : (
          node
        );
      });
      at += r.text.length;
      return <Fragment key={k}>{nodes}</Fragment>;
    },
    ph: ({ ph }) => {
      const display = code.ph(ph);
      const k = key();
      if (display.kind === "character") {
        return depth > 0 ? pairText(display.name!, k) : <Text key={k}>{display.name}</Text>;
      }
      // A line break reads as a break: its chip, then the line ends.
      if (display.kind === "break") {
        return (
          <Fragment key={k}>
            <CodeChip display={display} testID="run-chip" />
            {"\n"}
          </Fragment>
        );
      }
      return <CodeChip key={k} display={display} testID="run-chip" />;
    },
    pcOpen: (r) => {
      if (!paired.has(r)) {
        return <CodeChip key={key()} display={code.pcOpen(r.pcOpen)} testID="run-chip" />;
      }
      depth++;
      return null;
    },
    pcClose: (r) => {
      if (!paired.has(r)) {
        return <CodeChip key={key()} display={code.pcClose(r.pcClose)} testID="run-chip" />;
      }
      depth = Math.max(0, depth - 1);
      return null;
    },
    sub: ({ sub }) => <CodeChip key={key()} display={code.sub(sub)} testID="run-chip" />,
    plural: (r) => {
      const { plural } = r;
      const k = key();
      at += runsPlainText([r]).length;
      return (
        <Fragment key={k}>
          <CodeChip display={code.choice(plural.pivot)} testID="run-chip" />
          {branchList(k, plural.forms, parts)}
        </Fragment>
      );
    },
    select: (r) => {
      const { select } = r;
      const k = key();
      at += runsPlainText([r]).length;
      return (
        <Fragment key={k}>
          <CodeChip display={code.choice(select.pivot)} testID="run-chip" />
          {branchList(k, select.cases, parts)}
        </Fragment>
      );
    },
    fallback: () => <CodeChip key={key()} display={code.unknown()} testID="run-chip-unknown" />,
  };
}

/** The nodes for a run sequence, to draw inside a Text of the caller's own. */
export function renderRuns(
  runs: readonly Run[],
  prefix: string,
  parts?: Map<Run, MarkedPart[]>,
  looks?: Looks,
): ReactNode[] {
  return projectRuns(runs, spec(runs, prefix, parts, looks));
}

const SIZES = {
  base: "text-base leading-6",
  lg: "text-lg leading-7",
  xl: "text-2xl leading-9 font-medium",
} as const;

/** The font size and line height those classes give. */
const POINTS = { base: [16, 24], lg: [18, 28], xl: [24, 36] } as const;

/** Whether a text runs from right to left, which its first letter says. */
const RIGHT_TO_LEFT =
  /^[^A-Za-z\u00c0-\u058f\u0900-\ufaff]*[\u0590-\u08ff\ufb1d-\ufdff\ufe70-\ufeff]/;

/** The side of the screen each edge is on. */
function side(align: NonNullable<DrawnLook["align"]>, rtl: boolean): TextStyle["textAlign"] {
  if (align === "center" || align === "justify") return align;
  return (align === "end") === rtl ? "left" : "right";
}

/** What draws a look in one theme, for a text of one size. */
function lookStyle(theme: "light" | "dark", size: keyof typeof SIZES) {
  const [font, line] = POINTS[size];
  return (look: DrawnLook): TextStyle => {
    const scale = look.size && LOOK_SCALE[look.size];
    return {
      ...(look.color ? { color: look.color[theme] } : {}),
      ...(look.background ? { backgroundColor: look.background[theme] } : {}),
      ...(scale
        ? { fontSize: Math.round(font * scale), lineHeight: Math.round(line * Math.max(scale, 1)) }
        : {}),
    };
  };
}

/** The serif face a translation reads in: the system's own on each platform. */
export const TRANSLATION_FONT = Platform.select({ ios: "ui-serif", default: "serif" });

export function RunText({
  runs,
  size = "base",
  muted = false,
  tone,
  testID,
  marks,
  look,
  looks,
}: RunTextProps) {
  const theme = useColorScheme() === "dark" ? "dark" : "light";
  const translation = tone === "translation" && !muted;
  const parts = marks?.length ? markedParts(runs, marks) : undefined;
  const style = lookStyle(theme, size);
  const { background, ...whole } = look ?? {};
  const drawn: TextStyle = {
    ...(translation ? { fontFamily: TRANSLATION_FONT } : {}),
    ...style(whole),
    ...(look?.align
      ? { textAlign: side(look.align, RIGHT_TO_LEFT.test(runsPlainText([...runs]))) }
      : {}),
  };
  const ink = muted
    ? "text-muted-foreground"
    : translation
      ? "text-translation"
      : "text-foreground";
  return (
    <Text
      testID={testID}
      className={`${ink} ${SIZES[size]}`}
      style={Object.keys(drawn).length > 0 ? drawn : undefined}
    >
      {renderRuns(
        runs,
        "r",
        parts,
        looks?.length || background
          ? { placed: looks ?? [], next: { index: 0 }, style, ground: background !== undefined }
          : undefined,
      )}
    </Text>
  );
}
