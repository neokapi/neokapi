// What a first load shows, on every screen: grey shapes in the place of the
// content, until the content is there. Each shape has the outline of one kind of
// content, so the screen does not move when the content takes its place.
import { t } from "@neokapi/i18n-react/runtime";
import { useEffect, type ReactNode } from "react";
import { AccessibilityInfo, Animated, View } from "react-native";

/** One pulse for every skeleton on view, so they dim and light up together. */
const pulse = new Animated.Value(1);
let onView = 0;
let stopPulse: (() => void) | undefined;

/** Runs the pulse, except while the person has asked the system to reduce motion. */
function startPulse(): () => void {
  let live = true;
  let loop: Animated.CompositeAnimation | undefined;
  const follow = (reduce: boolean) => {
    if (!live) return;
    loop?.stop();
    loop = undefined;
    pulse.setValue(1);
    if (reduce) return;
    loop = Animated.loop(
      Animated.sequence([
        Animated.timing(pulse, { toValue: 0.5, duration: 700, useNativeDriver: true }),
        Animated.timing(pulse, { toValue: 1, duration: 700, useNativeDriver: true }),
      ]),
    );
    loop.start();
  };
  void AccessibilityInfo.isReduceMotionEnabled()
    .then(follow)
    .catch(() => undefined);
  const sub = AccessibilityInfo.addEventListener("reduceMotionChanged", follow);
  return () => {
    live = false;
    sub.remove();
    loop?.stop();
  };
}

function usePulse(): Animated.Value {
  useEffect(() => {
    if (onView++ === 0) stopPulse = startPulse();
    return () => {
      if (--onView === 0) stopPulse?.();
    };
  }, []);
  return pulse;
}

/**
 * A grey shape inside something that is already there, such as the count of a
 * card. A screen reader passes over it: the card around it reads as loading.
 */
export function Pulse({ children }: { children: ReactNode }) {
  return (
    <Animated.View
      accessibilityElementsHidden
      importantForAccessibility="no-hide-descendants"
      style={{ opacity: usePulse() }}
    >
      {children}
    </Animated.View>
  );
}

/** In place of a count that is loading, with the size of a CountPill. */
export function LoadingPill() {
  return (
    <Pulse>
      <View className="bg-border h-7 w-9 rounded-full" />
    </Pulse>
  );
}

/**
 * In place of a line of text that is loading, inside a card that is already
 * there. The children are the text element without its words, which gives the
 * line its height at every text size.
 */
export function LoadingLine({
  bar = "bg-border",
  children,
}: {
  /** The bar's colour, on a card with a colour of its own. */
  bar?: string;
  children: ReactNode;
}) {
  return (
    <Pulse>
      <View className="justify-center">
        {children}
        <View className={`absolute h-3 w-1/2 rounded-full ${bar}`} />
      </View>
    </Pulse>
  );
}

/** The words of a LoadingLine: a space that has the height of the text. */
export const NO_WORDS = "\u00a0";

interface ShapeProps {
  /** On a page the shape has the side padding of the page's own content. */
  inset: boolean;
}

function Bar({ className }: { className: string }) {
  return <View className={`bg-border rounded-full ${className}`} />;
}

function times(count: number, draw: (i: number) => ReactNode): ReactNode[] {
  return Array.from({ length: count }, (_, i) => draw(i));
}

const side = (inset: boolean) => (inset ? "px-4" : "");

/** A mark, with a name and a line beside it. */
function MarkAndName() {
  return (
    <View className="flex-row items-center gap-3">
      <View className="bg-border h-11 w-11 rounded-xl" />
      <View className="flex-1 gap-2">
        <Bar className="h-4 w-2/3" />
        <Bar className="h-3 w-1/3" />
      </View>
    </View>
  );
}

/** Cards with a mark, a name and a line: projects, languages, review decks. */
function Cards({ inset }: ShapeProps) {
  return (
    <View className={`gap-3 ${side(inset)}`}>
      {times(3, (i) => (
        <View key={i} className="bg-card border-border rounded-3xl border p-4">
          <MarkAndName />
        </View>
      ))}
    </View>
  );
}

/** The activity of a project: a day, then its cards. */
function Feed({ inset }: ShapeProps) {
  return (
    <View>
      <Bar className={`mt-6.5 mb-3.5 h-4 w-1/5 ${inset ? "mx-5" : ""}`} />
      <Cards inset={inset} />
    </View>
  );
}

/** The card of the next step on Home, with its button. */
function NextStep({ inset }: ShapeProps) {
  return (
    <View className={side(inset)}>
      <View className="bg-card border-border min-h-64 justify-between gap-4 rounded-3xl border p-5 pt-6.5">
        <Bar className="h-4 w-1/4" />
        <MarkAndName />
        <Bar className="h-4 w-3/4" />
        <View className="bg-border h-[50px] rounded-2xl" />
      </View>
    </View>
  );
}

/** Home: the card of the next step, then the titled workspaces. */
function Home({ inset }: ShapeProps) {
  return (
    <View className={side(inset)}>
      <NextStep inset={false} />
      <Bar className="mx-1 mt-8 mb-3 h-5 w-2/5" />
      <View className="bg-card border-border rounded-3xl border p-4">
        <MarkAndName />
      </View>
    </View>
  );
}

/** Cards of text under a small line: decisions, ready-made fixes, collections. */
function TextCards({ inset }: ShapeProps) {
  return (
    <View className={`gap-3 ${side(inset)}`}>
      {times(inset ? 4 : 2, (i) => (
        <View key={i} className="bg-card border-border gap-3 rounded-2xl border p-4">
          <Bar className="h-3 w-1/4" />
          <Bar className="h-4 w-5/6" />
          <Bar className="h-4 w-1/2" />
        </View>
      ))}
    </View>
  );
}

/** A count, then rows over the full width with a mark, a name and a line: documents. */
function Rows() {
  return (
    <View>
      <Bar className="mx-5 mt-1 mb-3 h-3 w-1/4" />
      {times(8, (i) => (
        <View
          key={i}
          className="bg-card border-border min-h-14 flex-row items-center gap-3 border-b px-4 py-3"
        >
          <View className="bg-border h-5 w-5 rounded" />
          <View className="flex-1 gap-2">
            <Bar className="h-4 w-1/2" />
            <Bar className="h-3 w-1/4" />
          </View>
        </View>
      ))}
    </View>
  );
}

/** Rows over the full width, with a count and a line of progress: collections. */
function ProgressRows() {
  return (
    <View>
      {times(6, (i) => (
        <View key={i} className="bg-card border-border gap-3 border-b px-4 py-3.5">
          <View className="flex-row items-center gap-3">
            <View className="flex-1 gap-2">
              <Bar className="h-4 w-1/2" />
              <Bar className="h-3 w-2/3" />
            </View>
            <Bar className="h-7 w-9" />
          </View>
          <Bar className="h-1 w-full" />
        </View>
      ))}
    </View>
  );
}

/** Rows in one card, each with a mark: reasons, collections to pin to, terms found. */
function GroupedRows({ inset }: ShapeProps) {
  return (
    <View className={side(inset)}>
      <View className="bg-card overflow-hidden rounded-2xl">
        {times(3, (i) => (
          <View
            key={i}
            className={`min-h-14 flex-row items-center gap-3 px-4 py-3 ${i > 0 ? "border-border border-t" : ""}`}
          >
            <View className="bg-border h-5 w-5 rounded" />
            <View className="flex-1 gap-2">
              <Bar className="h-4 w-1/2" />
              <Bar className="h-3 w-1/4" />
            </View>
          </View>
        ))}
      </View>
    </View>
  );
}

/** Titled groups of one-line rows, as on a settings screen. */
function Sections({ inset }: ShapeProps) {
  return (
    <View className={`gap-7 ${side(inset)}`}>
      {times(2, (section) => (
        <View key={section} className="gap-2.5">
          <Bar className="mx-4 h-3 w-1/3" />
          <View className="bg-card overflow-hidden rounded-xl">
            {times(3, (i) => (
              <View
                key={i}
                className={`min-h-12 justify-center px-4 ${i > 0 ? "border-border border-t" : ""}`}
              >
                <Bar className="h-4 w-1/2" />
              </View>
            ))}
          </View>
        </View>
      ))}
    </View>
  );
}

/** Cards side by side, cut off at the edge as the shelf of a page is. */
function Shelf({ inset }: ShapeProps) {
  return (
    <View className={`flex-row gap-3 overflow-hidden ${side(inset)}`}>
      {times(4, (i) => (
        <View
          key={i}
          style={{ width: 240 }}
          className="bg-card border-border min-h-24 shrink-0 gap-3 rounded-2xl border p-3.5"
        >
          <Bar className="h-3 w-1/4" />
          <Bar className="h-4 w-5/6" />
          <Bar className="h-4 w-1/2" />
        </View>
      ))}
    </View>
  );
}

/** The card of one thing: its kind, its name and a few lines. */
function Card({ inset }: ShapeProps) {
  return (
    <View className={side(inset)}>
      <View className="bg-card border-border gap-3 rounded-2xl border p-4">
        <Bar className="h-3 w-1/4" />
        <Bar className="h-6 w-3/4" />
        <Bar className="h-4 w-full" />
        <Bar className="h-4 w-1/2" />
      </View>
    </View>
  );
}

/** The page of one thing: its card, then a titled shelf of what belongs to it. */
function Detail({ inset }: ShapeProps) {
  return (
    <View className="gap-6">
      <Card inset={inset} />
      <View className="gap-3">
        <Bar className={`h-5 w-1/3 ${inset ? "mx-5" : ""}`} />
        <Shelf inset={inset} />
      </View>
    </View>
  );
}

/** A document: a heading, then paragraphs. */
function Document({ inset }: ShapeProps) {
  return (
    <View className={`gap-7 ${inset ? "px-7" : ""}`}>
      <Bar className="h-6 w-1/2" />
      {times(4, (i) => (
        <View key={i} className="gap-3">
          <Bar className="h-4 w-full" />
          <Bar className="h-4 w-11/12" />
          <Bar className={`h-4 ${i % 2 === 0 ? "w-2/3" : "w-2/5"}`} />
        </View>
      ))}
    </View>
  );
}

/** The card of a review: its first row, one text, a line, and the other text. */
function ReviewCard({ inset }: ShapeProps) {
  return (
    <View className={`grow ${side(inset)}`}>
      <View className="bg-card border-border min-h-64 grow gap-5 rounded-[28px] border p-5">
        <Bar className="h-4 w-1/3" />
        <View className="gap-3">
          <Bar className="h-5 w-full" />
          <Bar className="h-5 w-2/3" />
        </View>
        <View className="bg-border h-px" />
        <View className="gap-3">
          <Bar className="h-5 w-11/12" />
          <Bar className="h-5 w-1/2" />
        </View>
      </View>
    </View>
  );
}

/** The tiles of a map, the largest first. */
function Tiles() {
  const tile = "bg-border rounded-md";
  return (
    <View className="flex-row gap-1" style={{ aspectRatio: 1.25 }}>
      <View className={`${tile} flex-[3]`} />
      <View className="flex-[2] gap-1">
        <View className={`${tile} flex-[3]`} />
        <View className="flex-[2] flex-row gap-1">
          <View className={`${tile} flex-1`} />
          <View className={`${tile} flex-1`} />
        </View>
      </View>
    </View>
  );
}

/** A map: a line above it, then its tiles. */
function MapTiles({ inset }: ShapeProps) {
  return (
    <View className={`gap-3 ${side(inset)}`}>
      <Bar className="mx-1 h-3 w-1/3" />
      <Tiles />
    </View>
  );
}

/** The map of a project's places: what it is grouped by, as chips, then its tiles. */
function GroupedMap({ inset }: ShapeProps) {
  return (
    <View className={`gap-4 ${side(inset)}`}>
      <View className="gap-1.5">
        <View className="mx-1 h-5 justify-center">
          <Bar className="h-3 w-1/5" />
        </View>
        <View className="flex-row gap-2">
          <Bar className="h-11 w-24" />
          <Bar className="h-11 w-16" />
        </View>
      </View>
      <Tiles />
    </View>
  );
}

/** A few lines of text, in a part of a sheet. */
function Lines({ inset }: ShapeProps) {
  return (
    <View className={`gap-3 py-1 ${side(inset)}`}>
      <Bar className="h-4 w-2/3" />
      <Bar className="h-4 w-5/6" />
      <Bar className="h-4 w-1/2" />
    </View>
  );
}

/** One line of text, in a card that is already there. */
function Line({ inset }: ShapeProps) {
  return (
    <View className={`h-5 justify-center ${side(inset)}`}>
      <Bar className="h-3 w-1/2" />
    </View>
  );
}

const SHAPES = {
  cards: Cards,
  home: Home,
  "next-step": NextStep,
  feed: Feed,
  "text-cards": TextCards,
  rows: Rows,
  "progress-rows": ProgressRows,
  "grouped-rows": GroupedRows,
  sections: Sections,
  shelf: Shelf,
  card: Card,
  detail: Detail,
  document: Document,
  "review-card": ReviewCard,
  map: MapTiles,
  "grouped-map": GroupedMap,
  lines: Lines,
  line: Line,
} as const;

/** The outline of the content that will be in the skeleton's place. */
export type SkeletonShape = keyof typeof SHAPES;

export const SKELETON_SHAPES = Object.keys(SHAPES) as SkeletonShape[];

/**
 * The first load of a screen or a part of it. The shape is one element for a
 * screen reader, which reads "Loading" once.
 */
export function Skeleton({
  shape,
  inset = true,
  testID,
}: {
  shape: SkeletonShape;
  /** False inside something that has its own side padding, such as a sheet's section. */
  inset?: boolean;
  testID?: string;
}) {
  const Shape = SHAPES[shape];
  // A review card takes the height that is left on its screen.
  const grow = shape === "review-card" ? { flexGrow: 1 } : undefined;
  return (
    <Animated.View
      testID={testID ?? `loading-${shape}`}
      accessible
      accessibilityRole="progressbar"
      accessibilityLabel={t("Loading")}
      style={[grow, { opacity: usePulse() }]}
    >
      <Shape inset={inset} />
    </Animated.View>
  );
}
