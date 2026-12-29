// One text of a document, drawn by its role: a heading as a heading, a list
// item with its bullet, code in a box. Its words are drawn from their runs, and
// what is recorded about some of them is marked where the engine says it sits.
// Colours, sizes and edges are the document's, as far as they can be read on
// this screen (drawLook).
import type { PassageMark } from "@neokapi/contract-types";
import {
  drawLook,
  textLook,
  textRunPartsForAnchor,
  type DrawnLook,
  type PlacedLook,
} from "@neokapi/kapi-format";
import {
  asksForSomething,
  isHistory,
  markTone,
  type MarkTone,
} from "@neokapi/ui-primitives/components/passage/marks.ts";
import type { PlacedText, PlacedUnit } from "@neokapi/ui-primitives/components/passage/place.ts";
import { isRTLLocale } from "@neokapi/ui-primitives/lib/locale-direction.ts";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useMemo } from "react";
import { Platform, Pressable, Text, useColorScheme, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { listOf } from "../../lib/feed";
import { runsOf, shownText, type UnitText } from "../../lib/passageRows";
import { MARK_KINDS, placeFacts } from "../../lib/passageWords";
import { MarkdownText } from "../MarkdownText";
import { RunText, type RunMark } from "../RunText";
import { markByline, MarkIcon } from "./MarkSheet";

const MONO = Platform.select({ ios: "Menlo", default: "monospace" });

/**
 * How the words of a mark are drawn. The tint lets the colour of a cell through,
 * whose ink was chosen for it, and the line and the sign after the words say the
 * same without a colour.
 */
const MARKED: Record<MarkTone, string> = {
  destructive: "bg-reject/15 underline",
  warning: "bg-warning-foreground/15 underline",
  muted: "bg-muted-foreground/15 underline",
  plain: "underline decoration-dotted",
};

/** Which mark draws the words that several are about. */
const WEIGHT: Record<MarkTone, number> = { destructive: 3, warning: 2, muted: 1, plain: 0 };

export type OpenMarks = (marks: readonly PassageMark[]) => void;

/** The marks on the words of a text, and the ones about all of it. */
function marksOf(text: PlacedText): { inText: PlacedText["marks"]; whole: PassageMark[] } {
  // A mark on a code, or on words this text does not hold, has none to sit on.
  const sits = ({ mark }: PlacedText["marks"][number]) =>
    mark.span !== undefined && textRunPartsForAnchor(text.runs, mark.span).length > 0;
  return {
    inText: text.marks.filter(sits),
    whole: [...text.whole, ...text.marks.filter((m) => !sits(m)).map((m) => m.mark)],
  };
}

/** What to draw for the look of a unit and of the parts of its text. */
function unitLook(
  { unit }: PlacedUnit,
  text: PlacedText,
): { look?: DrawnLook; looks?: readonly PlacedLook[] } {
  // Code keeps the box it is drawn in.
  if (unit.role === "code") return {};
  const cell = drawLook({ background: unit.cell?.background });
  const look = { ...cell, ...textLook(unit.appearance, unit.role === "heading", cell.background) };
  return { look, looks: text.looks };
}

function useMarks(text: PlacedText, ink: string | undefined, onOpen: OpenMarks): RunMark[] {
  const [reject, warning, muted] = useCSSVariable([
    "--color-reject",
    "--color-warning-foreground",
    "--color-muted-foreground",
  ]).map(String);
  return useMemo(() => {
    const colors: Record<MarkTone, string> = {
      destructive: reject,
      warning,
      muted,
      plain: muted,
    };
    const { inText } = marksOf(text);
    return inText.map(({ mark, start, end }) => {
      const tone = markTone(mark);
      return {
        anchor: mark.span!,
        className: MARKED[tone],
        weight: WEIGHT[tone],
        // Words can be under several marks, and one press opens them all.
        onPress: () =>
          onOpen(inText.filter((m) => m.start < end && m.end > start).map((m) => m.mark)),
        after: asksForSomething(mark) ? (
          <Text testID="passage-mark-sign">
            {"\u00a0"}
            <Ionicons name={MARK_KINDS[mark.kind].icon} size={13} color={ink ?? colors[tone]} />
          </Text>
        ) : undefined,
      };
    });
  }, [text, ink, onOpen, reject, warning, muted]);
}

/** The words of a unit in one of its editions. */
function Words({
  unit,
  text,
  small,
  flows,
  muted,
  translated,
  onOpenMarks,
}: {
  unit: PlacedUnit;
  text: PlacedText;
  /** In a table, where there is little room. */
  small: boolean;
  flows: boolean;
  muted: boolean;
  translated: boolean;
  onOpenMarks: OpenMarks;
}) {
  const theme = useColorScheme() === "dark" ? "dark" : "light";
  const { role, level = 2, marker = "•", markup } = unit.unit;
  const { look, looks } = useMemo(() => unitLook(unit, text), [unit, text]);
  const ink = look?.background ? look.color?.[theme] : undefined;
  const marks = useMarks(text, ink, onOpenMarks);
  const size = small ? "sm" : "base";
  const rtl = isRTLLocale(text.locale);
  const shown = {
    runs: runsOf(text),
    rtl,
    flows,
    muted,
    tone: translated ? ("translation" as const) : undefined,
    marks,
    onRecorded: marks.length > 0 ? () => onOpenMarks(text.marks.map((m) => m.mark)) : undefined,
  };
  if (role === "heading") {
    return (
      <View accessibilityRole="header">
        <RunText
          {...shown}
          size={small ? "sm" : level <= 2 ? "xl" : "lg"}
          look={look}
          looks={looks}
        />
      </View>
    );
  }
  if (role === "code") {
    return (
      <View className="bg-muted rounded-lg px-3 py-2">
        <RunText {...shown} size={size} />
      </View>
    );
  }
  // A string of a data file can hold Markdown that no reader has taken apart.
  if (role === "text" && markup === "markdown")
    return <MarkdownText runs={runsOf(text)} size="base" />;
  if (role === "list_item") {
    return (
      <View className={`gap-2 ${rtl ? "flex-row-reverse" : "flex-row"}`}>
        <Text
          className={`text-muted-foreground ${small ? "text-sm leading-5" : "text-base leading-6"}`}
          style={ink ? { color: ink } : undefined}
        >
          {marker}
        </Text>
        <View className="flex-1">
          <RunText {...shown} size={size} look={look} looks={looks} />
        </View>
      </View>
    );
  }
  if (role === "button") {
    return (
      <View className="border-border self-start rounded-lg border px-3 py-1.5">
        <RunText {...shown} size={size} look={look} looks={looks} />
      </View>
    );
  }
  return <RunText {...shown} size={size} look={look} looks={looks} />;
}

/** The document's own text beside its translation. A term the translation misses is marked here. */
function Original({
  text,
  flows,
  onOpenMarks,
}: {
  text: PlacedText;
  flows: boolean;
  onOpenMarks: OpenMarks;
}) {
  const marks = useMarks(text, undefined, onOpenMarks);
  return (
    <View testID="passage-original" className="border-border mt-1 border-l-2 pl-2">
      <RunText
        runs={runsOf(text)}
        size="sm"
        muted
        marks={marks}
        onRecorded={marks.length > 0 ? () => onOpenMarks(text.marks.map((m) => m.mark)) : undefined}
        rtl={isRTLLocale(text.locale)}
        flows={flows}
      />
    </View>
  );
}

/** One mark about a whole text, on a line beneath it. */
function Recorded({ mark, onOpen }: { mark: PassageMark; onOpen: OpenMarks }) {
  const byline = markByline(mark);
  return (
    <Pressable
      testID="passage-recorded"
      accessibilityRole="button"
      onPress={() => onOpen([mark])}
      className="flex-row gap-1.5 py-1"
    >
      <View className="pt-0.5">
        <MarkIcon mark={mark} size={14} />
      </View>
      <Text className="text-muted-foreground flex-1 text-xs leading-5">
        <Text translate="no">{mark.title}</Text>
        {byline ? <Text translate="no">{`  ${byline}`}</Text> : null}
      </Text>
    </Pressable>
  );
}

/** The same in a cell, which has room for the signs alone. */
function RecordedSigns({ marks, onOpen }: { marks: readonly PassageMark[]; onOpen: OpenMarks }) {
  if (marks.length === 0) return null;
  return (
    <Pressable
      testID="passage-recorded-signs"
      accessibilityRole="button"
      accessibilityLabel={listOf(
        marks.map((m) => m.title),
        activeLocale(),
      )}
      hitSlop={10}
      onPress={() => onOpen(marks)}
      className="flex-row flex-wrap gap-1.5 self-start pt-0.5"
    >
      {marks.map((mark, i) => (
        <MarkIcon key={`${mark.kind}:${mark.id}:${i}`} mark={mark} size={14} />
      ))}
    </Pressable>
  );
}

/**
 * A text of a document and what a reader is told beside it. The text the
 * document was opened at has its state, its original and all that is recorded
 * about it. Any other text has only what asks for something.
 */
export function DocumentText({
  text: { unit, name, hidden, flows },
  asked,
  small = false,
  onOpenMarks,
}: {
  text: UnitText;
  /** The edition the reader asked for. */
  asked: string | undefined;
  small?: boolean;
  onOpenMarks: OpenMarks;
}) {
  const theme = useColorScheme() === "dark" ? "dark" : "light";
  const main = shownText(unit);
  const other = unit.edition && unit.focus && !unit.unit.fixed ? unit.source : undefined;
  const about = [main, other].flatMap((text) => (text ? marksOf(text).whole : []));
  // The words of a text written in Markdown are drawn without their marks.
  const drawnWithout =
    unit.unit.role === "text" && unit.unit.markup === "markdown"
      ? marksOf(main).inText.map((m) => m.mark)
      : [];
  const recorded = [...drawnWithout, ...about].filter((m) => unit.focus || !isHistory(m));
  const facts = unit.focus ? placeFacts(unit.unit, unit.missing) : [];
  // What is said beside the text at the place has the app's own colours, so the
  // colour of its cell goes behind the text alone.
  const { appearance, cell } = unit.unit;
  const ground = drawLook({
    background: appearance?.background ?? (unit.focus ? cell?.background : undefined),
  }).background;
  const words = (
    <Words
      unit={unit}
      text={main}
      small={small}
      flows={flows}
      muted={asked !== undefined && unit.missing}
      translated={main.side === "edition"}
      onOpenMarks={onOpenMarks}
    />
  );
  // A cell has room for the sign alone.
  const shown =
    hidden && small ? (
      <View className="flex-row gap-1">
        <HiddenSign />
        <View className="flex-1">{words}</View>
      </View>
    ) : (
      words
    );
  return (
    <View className="gap-0.5">
      {hidden && !small ? (
        <Text className="text-muted-foreground text-xs">{t("Hidden in the document")}</Text>
      ) : null}
      {name ? (
        <Text className="text-muted-foreground text-xs" style={{ fontFamily: MONO }} translate="no">
          {name}
        </Text>
      ) : null}
      {ground ? (
        <View
          testID="explore-document-ground"
          className="-mx-2 rounded-md px-2 py-1"
          style={{ backgroundColor: ground[theme] }}
        >
          {shown}
        </View>
      ) : (
        shown
      )}
      {other ? <Original text={other} flows={flows} onOpenMarks={onOpenMarks} /> : null}
      {facts.map((fact) => (
        <Text key={fact} className="text-muted-foreground text-xs">
          {fact}
        </Text>
      ))}
      {small && !unit.focus ? (
        <RecordedSigns marks={recorded} onOpen={onOpenMarks} />
      ) : (
        recorded.map((mark, i) => (
          <Recorded key={`${mark.kind}:${mark.id}:${i}`} mark={mark} onOpen={onOpenMarks} />
        ))
      )}
    </View>
  );
}

function HiddenSign() {
  const muted = useCSSVariable("--color-muted-foreground");
  return (
    <View accessible accessibilityLabel={t("Hidden in the document")} className="pt-0.5">
      <Ionicons name="eye-off-outline" size={13} color={String(muted)} />
    </View>
  );
}
