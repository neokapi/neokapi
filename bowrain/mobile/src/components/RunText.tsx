// A run sequence drawn for reading. Placeholders are chips that show a
// variable's name or word the code's kind; a paired code draws its content
// as styled text, with no tags. Nothing shows a code's native data: every
// code goes through codeDisplays and CodeChip. The projection is a RunSpec
// over every run kind, so no kind can be dropped without saying so; a plural
// or select shows every form, labelled.
//
// Marks (terms) arrive as run anchors computed by the engine and are drawn
// where they point: the component matches no text of its own.
import {
  codeDisplays,
  matchedPairs,
  projectRuns,
  textRunPartsForAnchor,
  type AnchorLike,
  type ModelRunSpec,
  type Run,
} from "@neokapi/kapi-format";
import { Fragment, type ReactNode } from "react";
import { Platform, Text } from "react-native";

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

function markText(text: string, parts: readonly MarkedPart[]): ReactNode[] {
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
        className="text-primary underline"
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

/**
 * Text inside a pair, marked over its words only. A line break ends the mark
 * and a stretch of only spaces carries none, so the tint never runs across an
 * empty line or the space at the end of one.
 */
function pairText(text: string, key: string): ReactNode {
  return (
    <Text key={key}>
      {text.split(/(\s+)/).map((piece, j) =>
        piece === "" ? null : /^\s+$/.test(piece) ? (
          piece
        ) : (
          <Text key={j} testID="run-in-pair" className={IN_PAIR}>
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
): ModelRunSpec<ReactNode> {
  const code = codeDisplays(runs);
  // Only a pair whose two halves are both here marks the text between them.
  // A half on its own (a draft that wrote one tag form for another) is drawn
  // as a code, and the text after it reads as plain text.
  const paired = matchedPairs(runs);
  let i = 0;
  let depth = 0;
  const key = () => `${prefix}-${i++}`;
  return {
    text: (r) => {
      const k = key();
      const marked = parts?.get(r);
      if (marked)
        return (
          <Text key={k} className={depth > 0 ? IN_PAIR : undefined}>
            {markText(r.text, marked)}
          </Text>
        );
      return depth > 0 ? pairText(r.text, k) : <Text key={k}>{r.text}</Text>;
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
    plural: ({ plural }) => {
      const k = key();
      return (
        <Fragment key={k}>
          <CodeChip display={code.choice(plural.pivot)} testID="run-chip" />
          {branchList(k, plural.forms, parts)}
        </Fragment>
      );
    },
    select: ({ select }) => {
      const k = key();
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
): ReactNode[] {
  return projectRuns(runs, spec(runs, prefix, parts));
}

const SIZES = {
  base: "text-base leading-6",
  lg: "text-lg leading-7",
  xl: "text-2xl leading-9 font-medium",
} as const;

/** The serif face a translation reads in: the system's own on each platform. */
export const TRANSLATION_FONT = Platform.select({ ios: "ui-serif", default: "serif" });

export function RunText({ runs, size = "base", muted = false, tone, testID, marks }: RunTextProps) {
  const parts = marks?.length ? markedParts(runs, marks) : undefined;
  const translation = tone === "translation" && !muted;
  const ink = muted
    ? "text-muted-foreground"
    : translation
      ? "text-translation"
      : "text-foreground";
  return (
    <Text
      testID={testID}
      className={`${ink} ${SIZES[size]}`}
      style={translation ? { fontFamily: TRANSLATION_FONT } : undefined}
    >
      {renderRuns(runs, "r", parts)}
    </Text>
  );
}
