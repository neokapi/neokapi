// A block in its container, laid out the way a reader meets it: a React
// component's strings in order, with the heading as a heading and the button
// as a button; a document's section from its heading down. The block the card
// stood for is marked, the other translations waiting for review carry a dot,
// and any of them can be approved or fixed in place. The server picks the
// container and each unit's role (GET …/blocks/:ref/:bid/container); the app
// only draws what it is given.
import {
  cardOfUnit,
  unitTerms,
  type Concept,
  type ContainerUnit,
  type DeckCard,
  type ProjectScope,
  type ReviewContainer,
  type StoryIndex,
} from "@neokapi/bowrain-client";
import { useQuery } from "@tanstack/react-query";
import { useRef, useState, type ComponentRef, type ReactNode } from "react";
import { Modal, Pressable, ScrollView, Text, useWindowDimensions, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { useReading, type Reading } from "../lib/reading";
import { LARGE_TEXT } from "../lib/textScale";
import { fileName } from "../lib/where";
import { LiveView, useLiveStories } from "./LivePreview";
import { ReadingToggle } from "./ReadingToggle";
import { RunText, type RunMark } from "./RunText";
import { TermSheet, type TermStop } from "./TermSheet";
import { reviewContainerKey } from "../lib/deckRead";
import { useReadState } from "../lib/readState";
import { QueryState } from "./List";
import { readable } from "../lib/wide";

export type LoadContainer = (card: DeckCard, signal?: AbortSignal) => Promise<ReviewContainer>;

/** Which side of each unit the page reads in. */
export type { Reading };

export interface InContextViewProps {
  card: DeckCard;
  scope: ProjectScope;
  load: LoadContainer;
  /** Approve a unit's translation, through the deck's decision queue. */
  onApprove: (card: DeckCard) => void;
  /** Fix or reject a unit: the deck opens its fix sheet for it. */
  onFix: (card: DeckCard) => void;
  /**
   * No text takes a decision: a correction is open beside the document, or the
   * workspace accepts no changes.
   */
  readOnly?: boolean;
  /**
   * Blocks decided in this session, so they read as decided. An undone decision
   * leaves the set, and its block waits again. Without the set, the view counts
   * its own approvals.
   */
  decided?: ReadonlySet<string>;
  /** Drawn below the units: where a page review goes next. */
  footer?: ReactNode;
  /**
   * Reads a collection's story index. Given, a component whose collection
   * declares a Storybook can be opened running, full page.
   */
  loadIndex?: (collectionId: string, signal?: AbortSignal) => Promise<StoryIndex>;
  /** Reads a concept of the workspace terms store, for a term opened from a string. */
  loadConcept?: (conceptId: string, signal?: AbortSignal) => Promise<Concept>;
}

export function InContextView({
  card,
  scope,
  load,
  onApprove,
  onFix,
  readOnly = false,
  decided,
  footer,
  loadIndex,
  loadConcept,
}: InContextViewProps) {
  const [reading, setReading] = useReading("translation");
  const [selected, setSelected] = useState<string>(card.blockId);
  const [approved, setApproved] = useState<ReadonlySet<string>>(new Set());
  const [live, setLive] = useState(false);
  const [termAt, setTermAt] = useState<number | null>(null);
  const scroll = useRef<ComponentRef<typeof ScrollView>>(null);
  const placed = useRef(false);
  // Where the units start in the scroll content (below the header when it
  // scrolls too) and where the focused unit sits among them. The two layouts
  // arrive in either order, so the view opens at the focus once both have.
  const unitsTop = useRef<number | null>(null);
  const focusY = useRef<number | null>(null);
  const placeFocus = () => {
    if (placed.current || unitsTop.current === null || focusY.current === null) return;
    placed.current = true;
    scroll.current?.scrollTo({
      y: Math.max(0, unitsTop.current + focusY.current - 80),
      animated: false,
    });
  };
  // At the largest text sizes the container's header is taller than the
  // sheet, so it scrolls with the units rather than standing above them.
  const large = useWindowDimensions().fontScale >= LARGE_TEXT;

  const ctx = useQuery({
    queryKey: reviewContainerKey(scope, card.blockId, card.locale),
    queryFn: ({ signal }) => load(card, signal),
    staleTime: 60_000,
  });
  // "See it running" is offered only when the component has a story to run.
  const { stories } = useLiveStories(ctx.data, scope, loadIndex);
  const canRun = stories.length > 0;
  const read = useReadState(ctx);

  if (read !== "ready" || !ctx.data) {
    return <QueryState query={ctx} shape="document" size="screen" />;
  }

  const c = ctx.data;
  const isDone = (u: ContainerUnit) => (decided ?? approved).has(u.blockId);
  const waiting = c.units.filter((u) => u.waiting && !isDone(u));
  const approve = (u: ContainerUnit) => {
    onApprove(cardOfUnit(u, card.locale, card.collectionId));
    setApproved((s) => new Set([...s, u.blockId]));
  };

  // Every term the term check found in the container, in reading order, one
  // stop per term per unit, so the term sheet steps through them as the
  // strings read. The spans and the verdict are the check's; nothing here
  // matches text.
  const stops: TermStop[] = c.units.flatMap((u) =>
    unitTerms(u).map((term) => ({ term, blockId: u.blockId, hasTarget: u.target.length > 0 })),
  );
  const marksOf = (u: ContainerUnit, side: "source" | "target"): RunMark[] =>
    stops.flatMap((stop, at) =>
      stop.blockId !== u.blockId
        ? []
        : (side === "source" ? stop.term.source : stop.term.target).map((anchor) => ({
            anchor,
            onPress: () => setTermAt(at),
          })),
    );

  const header = (
    <View className="border-border gap-2 border-b px-4 pt-2 pb-3">
      <Text
        testID="context-kind"
        className="text-muted-foreground text-xs font-semibold tracking-wide uppercase"
      >
        {c.kind === "component"
          ? t("Component")
          : c.kind === "section"
            ? t("Section")
            : t("Around it in the file")}
      </Text>
      <Text
        testID="context-title"
        className="text-foreground text-lg font-semibold"
        numberOfLines={2}
      >
        {c.kind === "window" ? fileName(c.title) : c.title}
      </Text>
      <Text className="text-muted-foreground font-mono text-xs" numberOfLines={1}>
        {fileName(c.item)}
      </Text>
      <View className="flex-row flex-wrap items-center gap-2">
        <ReadingToggle value={reading} onChange={setReading} testIDPrefix="context-reading" />
      </View>
      {canRun ? (
        <Pressable
          testID="context-live"
          accessibilityRole="button"
          accessibilityLabel="See it running"
          accessibilityHint="In its Storybook, with these translations"
          onPress={() => setLive(true)}
          className="border-primary/40 bg-primary/10 mt-1 flex-row items-center gap-3 rounded-xl border px-3 py-2.5"
        >
          <View className="bg-primary h-8 w-8 items-center justify-center rounded-full">
            <Text className="text-primary-foreground text-sm">▶</Text>
          </View>
          <View className="flex-1">
            <Text className="text-foreground text-base font-semibold">See it running</Text>
            <Text className="text-muted-foreground text-xs" numberOfLines={1}>
              In its Storybook, with these translations
            </Text>
          </View>
          <Text className="text-muted-foreground text-xl">›</Text>
        </Pressable>
      ) : null}
    </View>
  );

  return (
    <View className="flex-1">
      <TermSheet
        stops={stops}
        at={termAt}
        locale={card.locale}
        workspace={scope.workspace}
        loadConcept={loadConcept}
        onMove={setTermAt}
        onClose={() => setTermAt(null)}
      />
      {large ? null : header}

      {canRun && loadIndex ? (
        <Modal
          visible={live}
          animationType="slide"
          presentationStyle="fullScreen"
          supportedOrientations={["portrait", "portrait-upside-down", "landscape"]}
          onRequestClose={() => setLive(false)}
        >
          <LiveView
            container={c}
            scope={scope}
            loadIndex={loadIndex}
            start={selected}
            isDone={isDone}
            readOnly={readOnly}
            onApprove={approve}
            onFix={(u) => {
              setLive(false);
              onFix(cardOfUnit(u, card.locale, card.collectionId));
            }}
            onClose={() => setLive(false)}
          />
        </Modal>
      ) : null}

      <ScrollView ref={scroll} contentContainerClassName={`pb-24 ${readable}`}>
        {large ? header : null}
        <View
          className="gap-3 px-4 pt-4"
          onLayout={(e) => {
            unitsTop.current = e.nativeEvent.layout.y;
            placeFocus();
          }}
        >
          {c.moreBefore ? <More /> : null}
          {c.units.map((u) => (
            <View
              key={u.blockId}
              onLayout={(e) => {
                if (u.blockId === c.focus) {
                  focusY.current = e.nativeEvent.layout.y;
                  placeFocus();
                }
              }}
            >
              <Unit
                unit={u}
                reading={reading}
                marks={marksOf}
                focus={u.blockId === c.focus}
                selected={u.blockId === selected}
                done={isDone(u)}
                onSelect={() => setSelected(u.blockId)}
                readOnly={readOnly}
                onApprove={() => approve(u)}
                onFix={() => onFix(cardOfUnit(u, card.locale, card.collectionId))}
              />
            </View>
          ))}
          {c.moreAfter ? <More /> : null}
          {waiting.length > 1 ? (
            <Pressable
              testID="context-approve-all"
              accessibilityRole="button"
              disabled={readOnly}
              onPress={() => waiting.forEach(approve)}
              className={`bg-approve/15 mt-2 items-center rounded-xl py-3 ${readOnly ? "opacity-40" : ""}`}
            >
              <Text className="text-foreground text-base font-semibold">
                {t(
                  "{count, plural, one {Approve the 1 translation waiting here} other {Approve the {count, number} translations waiting here}}",
                  { count: waiting.length },
                )}
              </Text>
            </Pressable>
          ) : null}
          {footer}
        </View>
      </ScrollView>
    </View>
  );
}

function More() {
  return (
    <Text className="text-muted-foreground text-center text-xs">
      More of it continues in the file
    </Text>
  );
}

/** The type size for a unit's role: a heading reads as a heading. */
function sizeOf(u: ContainerUnit): "base" | "lg" | "xl" {
  if (u.role !== "heading") return "base";
  return (u.level ?? 2) <= 2 ? "xl" : "lg";
}

function Unit({
  unit,
  marks,
  reading,
  focus,
  selected,
  done,
  readOnly,
  onSelect,
  onApprove,
  onFix,
}: {
  unit: ContainerUnit;
  marks: (u: ContainerUnit, side: "source" | "target") => RunMark[];
  reading: Reading;
  focus: boolean;
  selected: boolean;
  done: boolean;
  readOnly: boolean;
  onSelect: () => void;
  onApprove: () => void;
  onFix: () => void;
}) {
  const hasTarget = unit.target.length > 0;
  const mainSide = reading === "source" || !hasTarget ? "source" : "target";
  const main = mainSide === "source" ? unit.source : unit.target;
  const size = sizeOf(unit);
  const waiting = unit.waiting && !done;

  const body = (
    <RunText
      runs={main}
      size={size}
      muted={reading !== "source" && !hasTarget}
      tone={mainSide === "target" ? "translation" : undefined}
      marks={marks(unit, mainSide)}
    />
  );
  let drawn = body;
  if (unit.role === "button") {
    drawn = (
      <View className="border-border self-start rounded-full border px-4 py-1.5">{body}</View>
    );
  } else if (unit.role === "list_item") {
    drawn = (
      <View className="flex-row gap-2">
        <Text className="text-muted-foreground text-base">{unit.marker ?? "•"}</Text>
        <View className="flex-1">{body}</View>
      </View>
    );
  } else if (unit.role === "code") {
    drawn = <View className="bg-muted rounded-lg px-3 py-2">{body}</View>;
  } else if (unit.role === "label" || unit.role === "caption") {
    drawn = <View className="opacity-80">{body}</View>;
  }

  return (
    <Pressable
      testID={`context-unit-${unit.blockId}`}
      accessibilityRole="button"
      accessibilityState={{ selected }}
      accessibilityHint={waiting ? t("Waiting for review") : undefined}
      onPress={onSelect}
      className={`gap-2 rounded-xl px-3 py-2 ${focus ? "border-primary border-2" : selected ? "border-border border" : ""}`}
    >
      <View className="flex-row items-start gap-2">
        <View className="pt-2">
          <View
            testID={waiting ? "context-waiting-dot" : done ? "context-done-dot" : undefined}
            className={`h-2 w-2 rounded-full ${waiting ? "bg-corrective" : done ? "bg-approve" : "bg-transparent"}`}
          />
        </View>
        <View className="flex-1 gap-1">
          {reading === "both" && hasTarget ? (
            <RunText runs={unit.source} size="base" muted marks={marks(unit, "source")} />
          ) : null}
          {drawn}
        </View>
      </View>
      {selected && waiting ? (
        <View className={`flex-row gap-2 pl-4 ${readOnly ? "opacity-40" : ""}`}>
          <Pressable
            testID="context-approve"
            accessibilityRole="button"
            disabled={readOnly}
            onPress={onApprove}
            className="bg-approve/15 rounded-lg px-4 py-2"
          >
            <Text className="text-foreground text-sm font-semibold">Approve</Text>
          </Pressable>
          <Pressable
            testID="context-fix"
            accessibilityRole="button"
            disabled={readOnly}
            onPress={onFix}
            className="bg-muted rounded-lg px-4 py-2"
          >
            <Text className="text-foreground text-sm font-semibold">Fix</Text>
          </Pressable>
        </View>
      ) : null}
      {selected && done ? (
        <Text className="text-muted-foreground pl-4 text-xs">Decided</Text>
      ) : null}
    </Pressable>
  );
}
