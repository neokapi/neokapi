// The review deck for one language. It opens on cards: a stack swiped or
// tapped to decide, one at a time, each showing the source, the translation
// or both as the person chose (lib/reading.ts). A wide window has the text in
// its document beside the card. Pages is the other view: each component and
// each document with its waiting translations, reviewed together in place. A
// page opens beside the list in a wide window, and over it in a narrow one
// (page.tsx). A decision waits on the device for a few seconds
// under an Undo bar, then goes to the offline queue and is sent in order.
// Undo takes back the last one and the card comes back from the side it left
// by; Reviewed lists every decision made here, each with its own Undo. Opened from a language's collections, the deck holds one
// collection, and its end offers the next one with anything waiting.
import type {
  CoAuthored,
  DeckCard,
  DeckCollection,
  DeckPage,
  FixReason,
  Project,
  ProjectScope,
} from "@neokapi/bowrain-client";
import type { Run } from "@neokapi/kapi-format";
import {
  useInfiniteQuery,
  useMutation,
  useMutationState,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import * as Crypto from "expo-crypto";
import Ionicons from "@expo/vector-icons/Ionicons";
import * as Haptics from "expo-haptics";
import { router, Stack, useFocusEffect, useLocalSearchParams } from "expo-router";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Platform, Pressable, ScrollView, Text, useWindowDimensions, View } from "react-native";
import { useSharedValue } from "react-native-reanimated";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";
import { SafeAreaView } from "../../../components/SafeArea";

import { ActionBar, ActionBarSpace } from "../../../components/ActionBar";
import { ContextSheet, type InContextActions } from "../../../components/ContextSheet";
import { InContextView } from "../../../components/InContextView";
import { Pane } from "../../../components/Pane";
import { PageSections } from "../../../components/PageSections";
import { ReadOnlyNote } from "../../../components/ReadOnly";
import { PagesList } from "../../../components/PagesList";
import { DecisionNotices } from "../../../components/DecisionNotices";
import { DeskList } from "../../../components/DeskList";
import { FixSheet } from "../../../components/FixSheet";
import { CoAuthoredToggle } from "../../../components/CoAuthoredToggle";
import { ReadingToggle } from "../../../components/ReadingToggle";
import { ReviewCard } from "../../../components/ReviewCard";
import {
  StackedCard,
  SwipeCard,
  type SwipeAction,
  type SwipeCardHandle,
  type SwipeSide,
} from "../../../components/SwipeCard";
import { openWhy } from "../../../lib/explore";
import { useAuth } from "../../../lib/auth";
import { UndoSnackbar } from "../../../components/UndoSnackbar";
import {
  DECISION_KEY,
  hidesCard,
  holdDecision,
  lastDecision,
  planUndo,
  readStanding,
  undoDecision,
  useDecisionLog,
  WITHDRAW_KEY,
  type DecisionKind,
  type LoggedDecision,
  type WithdrawVars,
} from "../../../lib/decisions";
import { collectionFromParam, collectionParam, nextCollection } from "../../../lib/deckCollections";
import { cardId, cardsToCome, deckView, mergePages } from "../../../lib/deckView";
import { opensOnPages } from "../../../lib/pages";
import { useReading } from "../../../lib/reading";
import { whereParts } from "../../../lib/where";
import {
  collectionsRead,
  deckPagesRead,
  deckRead,
  reviewContainerKey,
} from "../../../lib/deckRead";
import { CARDS_AHEAD } from "../../../lib/loadAhead";
import { deckColumn, isWide, READABLE } from "../../../lib/wide";
import { useReadState } from "../../../lib/readState";
import { QueryState, ReadNotice } from "../../../components/List";
import { useOfflineText } from "../../../components/OfflineLine";
import { useOnline } from "../../../lib/online";
import { canUndoIn, useReadOnly } from "../../../lib/readOnly";

/** How many cards wait visibly behind the top one. */
const STACK = 2;

const NO_CARDS: DeckCard[] = [];

const displayFont = Platform.select({ ios: "ui-serif", default: "serif" });

export default function DeckScreen() {
  const params = useLocalSearchParams<{
    ws: string;
    project: string;
    locale: string;
    collection?: string;
    name?: string;
    sample?: string;
    rule?: string;
    ruleName?: string;
    pinned?: string;
    pinnedName?: string;
  }>();
  const { ws, project, locale } = params;
  // The review plan opens the deck on the interface sample under the
  // involvement Context: one page in ten per channel, and every page with a
  // failing finding.
  const sample = params.sample === "true";
  // A rule narrows the deck to the translations with a finding of it (the
  // review plan's exceptions by rule). Such a deck is dealt as cards.
  const rule = params.rule || undefined;
  // A pinned collection narrows the deck to its blocks: a review batch, dealt
  // as cards.
  const pinned = params.pinned || undefined;
  const collection = collectionFromParam(params.collection);
  const collectionName =
    collection === undefined ? undefined : params.name || t("Not in a collection");
  const { client } = useAuth();
  const qc = useQueryClient();
  const online = useOnline();
  const readOnly = useReadOnly(ws);
  const [pageBackground, pageForeground] = useCSSVariable([
    "--color-background",
    "--color-foreground",
  ]);
  const scope: ProjectScope = useMemo(() => ({ workspace: ws, project }), [ws, project]);
  const sourceLanguage =
    qc.getQueryData<Project[]>(["projects", ws])?.find((p) => p.id === project)
      ?.default_source_language ?? "";

  // The deck by page, which the screen opens on when the server has it.
  const pages = useQuery(deckPagesRead(client, scope, locale, { collection, sample }));
  const refetchPages = pages.refetch;
  useFocusEffect(
    useCallback(() => {
      void refetchPages();
    }, [refetchPages]),
  );
  const [chosenView, setView] = useState<"pages" | "cards" | null>(null);
  const hasPages = opensOnPages(pages.data);
  const offersPages = hasPages || chosenView === "pages";
  // The deck opens on cards. The review plan's interface sample is a sample
  // of pages, so it opens on them.
  const mode = rule || pinned ? "cards" : (chosenView ?? (sample && hasPages ? "pages" : "cards"));
  const [reading, setReading] = useReading("both");
  // Who wrote the translations the deck deals: the server narrows it.
  const [coauthored, setCoAuthored] = useState<CoAuthored | undefined>(undefined);
  const pushPage = (p: DeckPage) =>
    router.push({
      pathname: "/[ws]/[project]/page",
      params: {
        ws,
        project,
        locale,
        block: p.firstBlockId,
        kind: p.kind,
        title: p.title,
        collection: p.collectionId,
      },
    });

  const deck = useInfiniteQuery(
    deckRead(client, scope, locale, { collection, rule, pinned, coauthored }),
  );

  // The decisions made on this device in this deck: the cards they keep out
  // of it, the progress of this visit, and the one Undo takes back.
  const log = useDecisionLog();
  const [since] = useState(Date.now);
  const inDeck = useCallback(
    (e: LoggedDecision) =>
      e.vars.scope.workspace === ws &&
      e.vars.scope.project === project &&
      e.vars.card.locale === locale &&
      (collection === undefined || e.vars.card.collectionId === collection),
    [ws, project, locale, collection],
  );
  const decided = useMemo(
    () => log.filter((e) => inDeck(e) && hidesCard(e)).map((e) => cardId(e.vars.card)),
    [log, inDeck],
  );
  const reviewed = useMemo(
    () => log.filter((e) => inDeck(e) && e.vars.madeAt >= since && hidesCard(e)),
    [log, inDeck, since],
  );
  const last = lastDecision(log, inDeck);
  const canUndo = last !== null && canUndoIn(readOnly, planUndo(qc, last));
  // The decisions that stand here: an undone one leaves the count.
  const madeHere = log.filter(
    (e) =>
      e.phase !== "undone" &&
      e.phase !== "undoing" &&
      e.vars.scope.workspace === ws &&
      e.vars.scope.project === project &&
      e.vars.card.locale === locale,
  ).length;
  const queued = useMutationState({
    filters: { mutationKey: DECISION_KEY, status: "pending" },
    select: (m) => m.state.submittedAt,
  }).length;

  const [later, setLater] = useState<string[]>([]);
  // The sheet, and whether the card left the screen for it (a reject swipe).
  const [fixing, setFixing] = useState<{
    card: DeckCard;
    mode: "fix" | "reject";
    flown: boolean;
  } | null>(null);
  // A card brought back by Undo, and the side it slides in from.
  const [entering, setEntering] = useState<{ id: string; from: SwipeSide } | null>(null);
  const drag = useSharedValue(0);

  const read = useReadState(deck);
  const offline = useOfflineText();
  const cards = useMemo(
    () => mergePages((deck.data?.pages ?? []).map((p) => p.cards)),
    [deck.data],
  );
  const view = useMemo(() => deckView(cards, new Set(decided), later), [cards, decided, later]);
  const top = view.swipe[0];
  const behind = view.swipe.slice(1, 1 + STACK);
  const onlyCard = view.swipe.length === 1;
  const ordered = deck.data?.pages[0]?.ordered ?? true;
  const counts = deck.data?.pages[0]?.counts;
  // With every page read, the cards themselves are the count.
  const toCome = deck.hasNextPage ? cardsToCome(counts, cards) : 0;
  const total = reviewed.length + view.swipe.length + toCome;
  // The deck by co-authorship. The counts do not depend on the filter, so
  // the last ones read stay on the toggle while another filter's deck loads.
  const [coCounts, setCoCounts] = useState<{ all: number; agent: number; mine: number }>();
  useEffect(() => {
    if (counts?.agent === undefined) return;
    setCoCounts({
      all: (counts.agent ?? 0) + (counts.person ?? 0),
      agent: counts.agent ?? 0,
      mine: counts.mine ?? 0,
    });
  }, [counts?.agent, counts?.person, counts?.mine]);

  // Read the next page well before the deck runs out, so a session goes on
  // when the connection is lost.
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = deck;
  useEffect(() => {
    if (view.swipe.length < CARDS_AHEAD && hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [view.swipe.length, hasNextPage, isFetchingNextPage, fetchNextPage]);

  // Cards the server has not classified yet arrive on a later request: ask
  // again when the deck runs out while some remain.
  const unclassified = counts?.unclassified ?? 0;
  const { isFetching, refetch } = deck;
  useEffect(() => {
    if (view.swipe.length === 0 && !hasNextPage && unclassified > 0 && !isFetching) void refetch();
  }, [view.swipe.length, hasNextPage, unclassified, isFetching, refetch]);

  // The language's collections: where each card's text ships, and the next
  // collection when this one runs out.
  const collections = useQuery(collectionsRead(client, scope, locale));
  const whereOf = useCallback(
    (c: DeckCard) =>
      whereParts(collections.data?.collections.find((x) => x.collection_id === c.collectionId)),
    [collections.data],
  );
  const [details, setDetails] = useState<DeckCard | null>(null);
  // The blocks decided here, so the context page marks them.
  const decidedBlocks = useMemo(
    () =>
      new Set(
        log
          .filter(
            (e) =>
              e.vars.card.locale === locale &&
              e.vars.scope.workspace === ws &&
              e.vars.scope.project === project &&
              hidesCard(e),
          )
          .map((e) => e.vars.card.blockId),
      ),
    [log, locale, ws, project],
  );
  // Cards that are still on the server: the deck is not finished without them.
  const more = hasNextPage && !online;
  const finished = read === "ready" && !top && !more;
  const refetchCollections = collections.refetch;
  useEffect(() => {
    if (finished && collection !== undefined) void refetchCollections();
  }, [finished, collection, refetchCollections]);
  const next = finished ? nextCollection(collections.data?.collections, collection) : null;
  const openNext = (c: DeckCollection) => {
    const name = c.collection_id === "" ? t("Not in a collection") : c.name;
    router.replace({
      pathname: "/[ws]/[project]/[locale]",
      params: { ws, project, locale, collection: collectionParam(c.collection_id), name },
    });
  };

  const withdraw = useMutation<unknown, unknown, WithdrawVars>({ mutationKey: WITHDRAW_KEY });

  const record = useCallback(
    (
      card: DeckCard,
      kind: DecisionKind,
      extra: { runs?: Run[]; reasons?: FixReason[]; note?: string } = {},
    ) => {
      holdDecision(qc, {
        id: Crypto.randomUUID(),
        scope,
        card,
        kind,
        madeAt: Date.now(),
        ...extra,
      });
      if (kind === "approve")
        void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Success);
      else void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Medium);
    },
    [qc, scope],
  );

  const swipeRef = useRef<SwipeCardHandle>(null);

  const onAction = useCallback(
    (action: SwipeAction) => {
      if (!top) return;
      setEntering(null);
      if (action === "approve") record(top, "approve");
      else if (action === "context") setDetails(top);
      else if (action === "later") {
        setLater((l) => [...l.filter((k) => k !== top.key), top.key]);
        // The only card is the next one too, so it comes back.
        if (onlyCard) swipeRef.current?.restore("up");
      } else
        setFixing({
          card: top,
          mode: action === "reject" ? "reject" : "fix",
          flown: action === "reject",
        });
    },
    [top, record, onlyCard],
  );

  const onUndo = () => {
    if (!last) return;
    const card = undoDecision(qc, last.vars.id, (v) => withdraw.mutate(v));
    if (!card) return;
    setEntering({ id: cardId(card), from: last.vars.kind === "reject" ? "left" : "right" });
    void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Light);
  };

  const closeSheet = () => {
    if (fixing?.flown) swipeRef.current?.restore("left");
    setFixing(null);
  };

  const inContext: InContextActions = {
    loadContainer: (card, signal) =>
      client.with({ signal }).reviewContainer(scope, card.blockId, card.locale),
    onApprove: (card) => record(card, "approve"),
    // The fix sheet opens over the deck, so the context sheet steps aside.
    onFix: (card) => {
      setDetails(null);
      setFixing({ card, mode: "fix", flown: false });
    },
    decided: decidedBlocks,
    readOnly: readOnly !== undefined,
    loadIndex: (collectionId, signal) => client.with({ signal }).storyIndex(scope, collectionId),
    loadConcept: (conceptId, signal) => client.with({ signal }).concept(scope.workspace, conceptId),
  };

  // A wide window has two columns: the card's text in its document beside the
  // card, or a page beside the list of pages.
  const { width } = useWindowDimensions();
  const column = deckColumn(width);
  const wide = isWide(width);
  const document = wide && mode === "cards" && top ? top : null;
  // The page beside the list: the first one until a row is pressed. It is kept
  // when a decision changes the list, so a page never moves while it is read.
  // Each press counts, so the row of the page on view goes back to its start.
  const [opened, setOpened] = useState<{ page: DeckPage; press: number } | null>(null);
  const paged = wide && mode === "pages";
  const firstPage = pages.data?.pages[0];
  if (paged && !opened && firstPage) setOpened({ page: firstPage, press: 0 });
  const page = paged ? opened : null;
  const openPage = (p: DeckPage) =>
    wide ? setOpened((o) => ({ page: p, press: (o?.press ?? 0) + 1 })) : pushPage(p);
  // The first load has the same two columns, so the card has its final place.
  const split =
    document !== null || page !== null || (wide && mode === "cards" && read === "loading");
  // The documents of the next cards are read ahead, so a decision brings the
  // next one up at once.
  const ahead = document ? behind : NO_CARDS;
  useEffect(() => {
    for (const card of ahead) {
      void qc.prefetchQuery({
        queryKey: reviewContainerKey(scope, card.blockId, card.locale),
        queryFn: ({ signal }) =>
          client.with({ signal }).reviewContainer(scope, card.blockId, card.locale),
        staleTime: 60_000,
      });
    }
  }, [ahead, qc, scope, client]);

  return (
    <SafeAreaView className="bg-background flex-1" edges={["bottom", "left", "right"]}>
      {/* The header takes the page colour, so the deck reads as one surface in both themes. */}
      <Stack.Screen
        options={{
          ...(collectionName ? { title: collectionName } : {}),
          ...(rule && params.ruleName ? { title: params.ruleName } : {}),
          ...(pinned && params.pinnedName ? { title: params.pinnedName } : {}),
          headerRight: () =>
            madeHere > 0 ? (
              <Pressable
                testID="deck-reviewed"
                accessibilityRole="button"
                accessibilityHint="Lists your decisions in this language, each with Undo."
                hitSlop={8}
                onPress={() =>
                  router.push({
                    pathname: "/[ws]/[project]/reviewed",
                    params: { ws, project, locale },
                  })
                }
              >
                <Text className="text-primary text-base">
                  {t(
                    "{count, plural, one {Reviewed ({count})} other {Reviewed ({count, number})}}",
                    { count: madeHere },
                  )}
                </Text>
              </Pressable>
            ) : null,
          headerStyle: { backgroundColor: String(pageBackground) },
          headerTintColor: String(pageForeground),
          headerShadowVisible: false,
        }}
      />
      {/* The deck is the second column in both layouts, so the card, its place in
          a swipe and an open sheet stay as they are while the window is resized. */}
      <View className="flex-1 flex-row justify-center">
        {split ? (
          <View key="document" testID="deck-document" className="border-border flex-1 border-r">
            <Pane width={width - column}>
              {document ? (
                <InContextView
                  key={cardId(document)}
                  card={document}
                  scope={scope}
                  load={inContext.loadContainer}
                  onApprove={inContext.onApprove}
                  onFix={inContext.onFix}
                  readOnly={fixing !== null || readOnly !== undefined}
                  decided={inContext.decided}
                  loadIndex={inContext.loadIndex}
                  loadConcept={inContext.loadConcept}
                />
              ) : page ? (
                <PageSections
                  key={page.press}
                  page={page.page}
                  scope={scope}
                  locale={locale}
                  load={inContext.loadContainer}
                  onApprove={inContext.onApprove}
                  onFix={inContext.onFix}
                  readOnly={fixing !== null || readOnly !== undefined}
                  decided={inContext.decided}
                  loadIndex={inContext.loadIndex}
                  loadConcept={inContext.loadConcept}
                />
              ) : (
                <ReadNotice state="loading" shape="document" size="screen" />
              )}
            </Pane>
          </View>
        ) : null}
        <View
          key="deck"
          testID="deck-column"
          className={split ? "overflow-hidden" : "max-w-180 flex-1"}
          style={split ? { width: column } : undefined}
        >
          <Pane width={split ? column : Math.min(width, READABLE)}>
            <View className="flex-row flex-wrap items-center justify-between gap-2 px-5 pt-2">
              {!rule && !pinned && (offersPages || pages.isLoading) ? (
                <ViewSwitch value={mode} onChange={setView} loading={!offersPages} />
              ) : null}
              {mode === "cards" ? (
                <ReadingToggle value={reading} onChange={setReading} testIDPrefix="deck-reading" />
              ) : null}
              {mode === "cards" ? (
                <CoAuthoredToggle value={coauthored} onChange={setCoAuthored} counts={coCounts} />
              ) : null}
            </View>
            <DecisionNotices
              scope={scope}
              locale={locale}
              loadStanding={(v, signal) => readStanding(client.with({ signal }), v)}
              onSave={(card, runs, reasons) => record(card, "fix", { runs, reasons })}
            />
            {mode === "pages" && pages.data ? (
              <View className="flex-1 px-5 pt-3">
                {sample ? (
                  <Text
                    testID="deck-sample"
                    className="text-muted-foreground pb-3 text-sm leading-5"
                  >
                    A sample of the pages: one in ten from each channel, and every page with a
                    failing check.
                  </Text>
                ) : null}
                <PagesList pages={pages.data} onOpen={openPage} beside={page?.page} />
              </View>
            ) : null}
            <View className={mode === "pages" && pages.data ? "hidden" : "flex-1"}>
              <View className="gap-2 px-5 pt-2 pb-1">
                <View className="flex-row items-center justify-between gap-3">
                  <Text
                    testID="deck-remaining"
                    className="text-foreground text-sm font-semibold"
                    accessibilityLabel={
                      read === "loading"
                        ? undefined
                        : counts
                          ? t(
                              "{count, plural, one {1 card here, {total} waiting} other {{count, number} cards here, {total} waiting}}",
                              { count: view.swipe.length, total: counts.total },
                            )
                          : t("{count, plural, one {1 card} other {{count, number} cards}}", {
                              count: view.swipe.length,
                            })
                    }
                  >
                    {total > 0
                      ? t("{position} of {total}", {
                          position: Math.min(reviewed.length + 1, total),
                          total,
                        })
                      : ""}
                  </Text>
                  <Text
                    testID="deck-sync"
                    numberOfLines={1}
                    className="text-muted-foreground shrink text-sm"
                  >
                    {!online
                      ? offline
                      : queued > 0
                        ? t(
                            "{count, plural, one {Sending 1 decision} other {Sending {count, number} decisions}}",
                            { count: queued },
                          )
                        : ""}
                  </Text>
                </View>
                <View
                  className="bg-muted h-1 overflow-hidden rounded-full"
                  importantForAccessibility="no"
                >
                  <View
                    testID="deck-progress"
                    className="from-prism-1 via-prism-3 to-prism-5 h-1 rounded-full bg-linear-to-r"
                    style={{ width: `${total > 0 ? (reviewed.length / total) * 100 : 0}%` }}
                  />
                </View>
              </View>

              {unclassified > 0 ? (
                <Text
                  testID="deck-unclassified"
                  className="text-muted-foreground px-4 pb-2 text-xs"
                >
                  {t(
                    "{count, plural, one {1 more card is being sorted and joins the deck shortly.} other {{count, number} more cards are being sorted and join the deck shortly.}}",
                    { count: unclassified },
                  )}
                </Text>
              ) : null}

              {!ordered ? (
                <Text className="text-muted-foreground px-4 pb-2 text-xs">
                  This server does not order the deck. Cards come in queue order.
                </Text>
              ) : null}

              <View className="flex-1 px-5 pt-3 pb-6">
                {read !== "ready" ? (
                  <QueryState query={deck} shape="review-card" size="screen" />
                ) : top ? (
                  <View className="flex-1">
                    {behind
                      .map((c, i) => (
                        <StackedCard key={cardId(c)} depth={i + 1} progress={drag}>
                          <ReviewCard
                            card={c}
                            sourceLanguage={sourceLanguage}
                            where={whereOf(c)}
                            reading={reading}
                          />
                        </StackedCard>
                      ))
                      .reverse()}
                    <SwipeCard
                      key={cardId(top)}
                      ref={swipeRef}
                      canApprove={!top.ownWork && !readOnly}
                      canReject={!readOnly}
                      canFix={!readOnly}
                      onAction={onAction}
                      progress={drag}
                      enterFrom={entering?.id === cardId(top) ? entering.from : null}
                    >
                      <ReviewCard
                        card={top}
                        sourceLanguage={sourceLanguage}
                        where={whereOf(top)}
                        reading={reading}
                        besideDocument={document !== null}
                        onDetails={() => setDetails(top)}
                        onWhy={() =>
                          openWhy(
                            ws,
                            project,
                            top.contentKey ? { block: top.contentKey } : { path: top.item },
                          )
                        }
                      />
                    </SwipeCard>
                  </View>
                ) : more ? (
                  <ReadNotice
                    testID="deck-more-away"
                    state="away"
                    title={t("The next cards are not on this device")}
                    size="screen"
                  />
                ) : (
                  <EndState
                    scope={scope}
                    reviewed={reviewed.length}
                    desk={view.desk}
                    canUndo={canUndo}
                    onUndo={onUndo}
                    collectionName={collectionName}
                    coauthored={coauthored}
                    next={next}
                    onNext={openNext}
                  />
                )}
              </View>
            </View>

            {last?.phase === "held" ? (
              <UndoSnackbar entry={last} online={online} onUndo={onUndo} />
            ) : null}

            {readOnly && (page || (top && mode === "cards")) ? (
              <ReadOnlyNote readOnly={readOnly} />
            ) : null}

            {top && mode === "cards" ? (
              <ActionBar
                canApprove={!top.ownWork}
                readOnly={readOnly !== undefined}
                canUndo={canUndo}
                onUndo={onUndo}
                onAction={(a) => {
                  if (swipeRef.current) swipeRef.current.swipe(a);
                  else onAction(a);
                }}
              />
            ) : read === "loading" && mode === "cards" ? (
              <ActionBarSpace />
            ) : null}

            <FixSheet
              card={fixing?.card ?? null}
              mode={fixing?.mode}
              // Beside a document it covers the card or the list alone, so the document
              // stays readable.
              column={document !== null || page !== null}
              loadFixes={(card, reason, ai, signal) =>
                client.with({ signal }).fixCandidates(scope, card, { reason, ai })
              }
              onClose={closeSheet}
              onFix={(card, runs, reasons) => {
                record(card, "fix", { runs, reasons });
                setFixing(null);
              }}
              onReject={(card, reasons, note) => {
                record(card, "reject", { reasons, note: note || undefined });
                setFixing(null);
              }}
            />
          </Pane>
        </View>
      </View>

      <ContextSheet
        card={details}
        scope={scope}
        where={details ? whereOf(details) : []}
        load={(card, signal) =>
          client.with({ signal }).reviewContext(scope, card.blockId, card.locale)
        }
        onClose={() => setDetails(null)}
        // The document stands beside the card in a wide window.
        inContext={document ? undefined : inContext}
      />
    </SafeAreaView>
  );
}

/** Pages or Cards: how the language's deck is laid out. */
function ViewSwitch({
  value,
  onChange,
  loading,
}: {
  value: "pages" | "cards";
  onChange: (v: "pages" | "cards") => void;
  /**
   * While the pages load, the switch is not shown yet and its place is kept
   * free, so the card below stays where it is when the switch appears.
   */
  loading: boolean;
}) {
  const options = ["cards", "pages"] as const;
  return (
    <View
      testID="deck-view"
      accessibilityRole="tablist"
      accessibilityElementsHidden={loading}
      importantForAccessibility={loading ? "no-hide-descendants" : "auto"}
      pointerEvents={loading ? "none" : "auto"}
      className={`bg-muted flex-row self-start rounded-lg p-0.5 ${loading ? "opacity-0" : ""}`}
    >
      {options.map((o) => (
        <Pressable
          key={o}
          testID={`deck-view-${o}`}
          accessibilityRole="tab"
          accessibilityState={{ selected: value === o }}
          onPress={() => onChange(o)}
          className={`rounded-md px-3 py-1 ${value === o ? "bg-background" : ""}`}
        >
          <Text
            className={`text-sm ${value === o ? "text-foreground font-semibold" : "text-muted-foreground"}`}
          >
            {o === "pages" ? t("Pages") : t("Cards")}
          </Text>
        </Pressable>
      ))}
    </View>
  );
}

/** The deck after its last card: what was done here, then the desk cards. */
function EndState({
  scope,
  reviewed,
  desk,
  canUndo,
  onUndo,
  collectionName,
  coauthored,
  next,
  onNext,
}: {
  scope: ProjectScope;
  reviewed: number;
  desk: DeckCard[];
  canUndo: boolean;
  onUndo: () => void;
  /** The collection this deck holds, when it holds one. */
  collectionName?: string;
  /** Who wrote the translations the deck is narrowed to. */
  coauthored?: CoAuthored;
  /** The next collection with anything waiting. */
  next: DeckCollection | null;
  onNext: (c: DeckCollection) => void;
}) {
  let body: string;
  if (coauthored && reviewed === 0) {
    body =
      coauthored === "mine"
        ? t("No card waits from an agent you directed.")
        : t("No card an agent co-authored waits for review.");
  } else if (collectionName !== undefined) {
    body =
      reviewed > 0
        ? t(
            "{count, plural, one {You reviewed 1 card in {name}.} other {You reviewed {count, number} cards in {name}.}}",
            { count: reviewed, name: collectionName },
          )
        : t("Nothing in {name} is waiting for review.", { name: collectionName });
  } else {
    body =
      reviewed > 0
        ? t(
            "{count, plural, one {You reviewed 1 card in this language.} other {You reviewed {count, number} cards in this language.}}",
            { count: reviewed },
          )
        : t("Nothing in this language is waiting for review.");
  }
  const nextName = next ? next.name || t("Not in a collection") : "";
  const [approve] = useCSSVariable(["--color-approve"]);
  return (
    <ScrollView contentContainerClassName="grow gap-8 pb-6">
      <View testID="deck-done" className="grow items-center justify-center gap-4 py-10">
        <View className="from-prism-1 via-prism-3 to-prism-5 h-28 w-28 rounded-full bg-linear-to-br p-1">
          <View className="bg-background flex-1 items-center justify-center rounded-full">
            <Ionicons name="checkmark" size={56} color={String(approve)} />
          </View>
        </View>
        <Text
          accessibilityRole="header"
          className="text-foreground text-3xl font-semibold tracking-tight"
          style={{ fontFamily: displayFont }}
        >
          All caught up
        </Text>
        <Text className="text-muted-foreground px-6 text-center text-base">{body}</Text>
        {next ? (
          <Pressable
            testID="deck-next-collection"
            accessibilityRole="button"
            onPress={() => onNext(next)}
            className="bg-primary items-center gap-0.5 rounded-full px-6 py-3 active:opacity-80"
          >
            <Text className="text-primary-foreground text-base font-semibold" numberOfLines={1}>
              {t("Next: {name}", { name: nextName })}
            </Text>
            <Text className="text-primary-foreground/80 text-xs tabular-nums">
              {t("{count, plural, one {1 card waiting} other {{count, number} cards waiting}}", {
                count: next.waiting,
              })}
            </Text>
          </Pressable>
        ) : null}
        {collectionName !== undefined ? (
          <Pressable
            testID="deck-back-collections"
            accessibilityRole="button"
            onPress={() => router.back()}
            hitSlop={12}
          >
            <Text className="text-primary text-sm font-semibold">All collections</Text>
          </Pressable>
        ) : null}
        {canUndo ? (
          <Pressable
            testID="undo"
            accessibilityRole="button"
            accessibilityHint="Takes back the last decision."
            onPress={onUndo}
            hitSlop={12}
            className="border-border bg-card flex-row items-center gap-2 rounded-full border px-4 py-2 active:opacity-80"
          >
            <Ionicons name="arrow-undo" size={16} color={String(approve)} />
            <Text className="text-foreground text-sm font-semibold">Undo</Text>
          </Pressable>
        ) : null}
      </View>
      {desk.length > 0 ? <DeskList scope={scope} cards={desk} /> : null}
    </ScrollView>
  );
}
