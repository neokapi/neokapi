// What sits behind one card, in two tabs. In context draws the block inside
// its container, the component or the document section a reader meets it in
// (InContextView), where any waiting translation can be decided in place.
// Details lists the data: where the text ships, the copies a decision covers,
// the voice it is held to and the closest wording the content memory holds,
// read from the server's review context for the block
// (GET …/blocks/:ref/:bid/review-context) only when the sheet opens.
import type {
  Concept,
  DeckCard,
  DeckCopy,
  ProjectScope,
  ReviewContext,
  StoryIndex,
} from "@neokapi/bowrain-client";
import type { Run } from "@neokapi/kapi-format";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { ActivityIndicator, Modal, Pressable, ScrollView, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { markBusy } from "../lib/busy";
import { fileName, humanize, placeName } from "../lib/where";
import { InContextView, type LoadContainer } from "./InContextView";
import { RunText } from "./RunText";
import { SafeAreaView } from "./SafeArea";

/** The query key of one block's review context in one language. */
export function reviewContextKey(scope: ProjectScope, blockId: string, locale: string) {
  return ["review-context", scope.workspace, scope.project, blockId, locale] as const;
}

type Load = (card: DeckCard, signal?: AbortSignal) => Promise<ReviewContext>;

/** What the sheet can decide in place, through the deck's own queue and fix sheet. */
export interface InContextActions {
  loadContainer: LoadContainer;
  onApprove: (card: DeckCard) => void;
  onFix: (card: DeckCard) => void;
  decided?: ReadonlySet<string>;
  /** Reads a collection's story index, for a component shown running. */
  loadIndex?: (collectionId: string, signal?: AbortSignal) => Promise<StoryIndex>;
  /** Reads a concept of the workspace terms store, for a term opened from a string. */
  loadConcept?: (conceptId: string, signal?: AbortSignal) => Promise<Concept>;
}

export function ContextSheet({
  card,
  scope,
  where,
  load,
  onClose,
  inContext,
}: {
  card: DeckCard | null;
  scope: ProjectScope;
  where: string[];
  load: Load;
  onClose: () => void;
  inContext?: InContextActions;
}) {
  const open = card !== null;
  useEffect(() => {
    markBusy("context-sheet", open);
    return () => markBusy("context-sheet", false);
  }, [open]);
  return (
    <Modal
      visible={open}
      animationType="slide"
      presentationStyle="pageSheet"
      onRequestClose={onClose}
    >
      {card ? (
        <ContextSheetBody
          card={card}
          scope={scope}
          where={where}
          load={load}
          onClose={onClose}
          inContext={inContext}
        />
      ) : null}
    </Modal>
  );
}

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <View className="gap-2">
      <Text className="text-muted-foreground text-xs font-semibold tracking-wide uppercase">
        {title}
      </Text>
      {children}
    </View>
  );
}

function Row({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <View className="flex-row gap-3">
      <Text className="text-muted-foreground w-24 text-sm">{label}</Text>
      <Text
        className={`text-foreground min-w-0 flex-1 text-sm ${mono ? "font-mono" : ""}`}
        selectable
      >
        {value}
      </Text>
    </View>
  );
}

/**
 * The review context's runs as the app draws them. The contract and the
 * format package generate the same Run from one schema, and differ only in
 * whether a constraint flag may be absent.
 */
function drawable(runs: unknown): Run[] {
  return (runs ?? []) as Run[];
}

/** Two run sequences compare whole: codes and plurals count, not only the text. */
function sameRuns(a: readonly Run[] | undefined, b: readonly Run[] | undefined): boolean {
  return JSON.stringify(a ?? []) === JSON.stringify(b ?? []);
}

/** Another text of the project that takes the same translation. */
function Copy({ copy }: { copy: DeckCopy }) {
  const place = placeName(copy.place);
  return (
    <View testID="details-copy" className="gap-0.5">
      <Text className="text-foreground text-sm font-medium">{fileName(copy.item)}</Text>
      {place ? (
        <Text
          className={`text-muted-foreground text-xs ${place.key ? "font-mono" : ""}`}
          selectable
          translate="no"
        >
          {place.text}
        </Text>
      ) : null}
    </View>
  );
}

function Neighbour({ source, same, testID }: { source: Run[]; same: boolean; testID: string }) {
  return (
    <View testID={testID} className="bg-muted gap-1 rounded-xl px-3 py-2">
      <RunText runs={source} size="base" muted />
      {same ? <Text className="text-foreground text-xs font-semibold">Same text</Text> : null}
    </View>
  );
}

export function ContextSheetBody({
  card,
  scope,
  where,
  load,
  onClose,
  inContext,
}: {
  card: DeckCard;
  scope: ProjectScope;
  where: string[];
  load: Load;
  onClose: () => void;
  inContext?: InContextActions;
}) {
  // In context opens first when the sheet can draw it.
  const [tab, setTab] = useState<"context" | "details">(inContext ? "context" : "details");
  return (
    <SafeAreaView className="bg-background flex-1" edges={["bottom", "left", "right"]}>
      <View className="border-border flex-row flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b px-4 py-3">
        {inContext ? (
          <View
            accessibilityRole="tablist"
            className="bg-muted max-w-full flex-row flex-wrap rounded-lg p-0.5"
          >
            {(["context", "details"] as const).map((k) => (
              <Pressable
                key={k}
                testID={`sheet-tab-${k}`}
                accessibilityRole="tab"
                accessibilityState={{ selected: tab === k }}
                onPress={() => setTab(k)}
                className={`rounded-md px-3 py-1 ${tab === k ? "bg-background" : ""}`}
              >
                <Text
                  className={`text-base ${tab === k ? "text-foreground font-semibold" : "text-muted-foreground"}`}
                >
                  {k === "context" ? t("In context") : t("Details")}
                </Text>
              </Pressable>
            ))}
          </View>
        ) : (
          <Text className="text-foreground text-lg font-semibold">Details</Text>
        )}
        <Pressable
          testID="details-close"
          accessibilityRole="button"
          onPress={onClose}
          hitSlop={12}
          className="ml-auto"
        >
          <Text className="text-primary text-base">Close</Text>
        </Pressable>
      </View>
      {inContext && tab === "context" ? (
        <InContextView
          card={card}
          scope={scope}
          load={inContext.loadContainer}
          onApprove={inContext.onApprove}
          onFix={inContext.onFix}
          decided={inContext.decided}
          loadIndex={inContext.loadIndex}
          loadConcept={inContext.loadConcept}
        />
      ) : (
        <DetailsBody card={card} scope={scope} where={where} load={load} />
      )}
    </SafeAreaView>
  );
}

function DetailsBody({
  card,
  scope,
  where,
  load,
}: {
  card: DeckCard;
  scope: ProjectScope;
  where: string[];
  load: Load;
}) {
  const ctx = useQuery({
    queryKey: reviewContextKey(scope, card.blockId, card.locale),
    queryFn: ({ signal }) => load(card, signal),
    staleTime: 5 * 60_000,
  });
  const point = ctx.data?.point;
  const hood = ctx.data?.neighbourhood;
  const match = ctx.data?.history?.match;
  const place = placeName(card.place);
  const before = hood?.before ?? [];
  const after = hood?.after ?? [];
  const extraAxes = Object.entries(point?.coordinates ?? {}).filter(
    ([axis]) => axis !== "product" && axis !== "channel",
  );

  return (
    <ScrollView contentContainerClassName="gap-6 p-4 pb-12">
      <Section title="Where it appears">
        {where.length > 0 ? (
          <Text className="text-foreground text-base font-semibold">{where.join(" · ")}</Text>
        ) : null}
        {point?.collection ? <Row label="Collection" value={humanize(point.collection)} /> : null}
        {extraAxes.map(([axis, value]) => (
          <Row key={axis} label={humanize(axis)} value={value} />
        ))}
        <Row label="File" value={card.item} mono />
        {place ? (
          <Row label={place.key ? t("Key") : t("Place")} value={place.text} mono={place.key} />
        ) : null}
      </Section>

      {card.copies && card.copies.length > 0 ? (
        <Section title="Same translation">
          {card.copies.map((c) => (
            <Copy key={c.blockId} copy={c} />
          ))}
        </Section>
      ) : null}

      {card.selfReview ? (
        <Section title="Review">
          <View testID="details-self-review">
            <Row label="Self-reviewed by" value={card.selfReview.by} />
          </View>
        </Section>
      ) : null}

      {ctx.isPending ? (
        <ActivityIndicator />
      ) : ctx.isError ? (
        <View className="items-start gap-2">
          <Text className="text-muted-foreground text-sm">
            Could not load this. Check your connection.
          </Text>
          <Pressable accessibilityRole="button" onPress={() => void ctx.refetch()}>
            <Text className="text-primary text-sm">Try again</Text>
          </Pressable>
        </View>
      ) : (
        <>
          {before.length + after.length > 0 ? (
            <Section title="Around it in the file">
              {before.map((n, i) => (
                <Neighbour
                  key={n.key ?? `b${i}`}
                  testID={`details-before-${i}`}
                  source={drawable(n.source)}
                  same={sameRuns(drawable(n.source), card.source)}
                />
              ))}
              <View
                testID="details-this"
                className="border-primary gap-1 rounded-xl border px-3 py-2"
              >
                <Text className="text-primary text-xs font-semibold">This text</Text>
                <RunText runs={card.source} size="base" />
              </View>
              {after.map((n, i) => (
                <Neighbour
                  key={n.key ?? `a${i}`}
                  testID={`details-after-${i}`}
                  source={drawable(n.source)}
                  same={sameRuns(drawable(n.source), card.source)}
                />
              ))}
            </Section>
          ) : null}

          {point?.voice ? (
            <Section title="Voice profile">
              <Text className="text-foreground text-sm">{point.voice.name}</Text>
            </Section>
          ) : null}

          {match ? (
            <Section title="Approved before for the same words">
              {match.target_runs && match.target_runs.length > 0 ? (
                <RunText runs={drawable(match.target_runs)} size="base" />
              ) : (
                <Text className="text-foreground text-sm">{match.target}</Text>
              )}
            </Section>
          ) : null}
        </>
      )}
    </ScrollView>
  );
}
