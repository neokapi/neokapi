// A context session over a project's context deck. The server deals up to
// ten cards and holds them for this person while the session runs. It opens
// with what changed since the team's last session, or at the card that was
// tapped on the Review tab. Right keeps a card, left retires it after a
// confirmation, up puts it at the end, and a proposed translation can be
// edited before it is kept. In a wide window the texts of the card are beside
// it (components/review/CardTexts.tsx). Once every card is decided or
// put off, the summary says what the session moved. Leaving the screen or
// backgrounding the app ends the session and releases its cards.
//
// A read-only workspace has no sessions. The screen then shows the deck's cards
// to read, one after the other, and the buttons that decide take no press.
import type {
  CoAuthored,
  ContextCard as Card,
  ContextDecision,
  ContextDeck,
  ContextSession,
  ContextSessionEnd,
  ContextTranslation,
  WordingEdit,
} from "@neokapi/bowrain-client";
import { onlineManager, useQueryClient, type QueryClient } from "@tanstack/react-query";
import Ionicons from "@expo/vector-icons/Ionicons";
import * as Haptics from "expo-haptics";
import { Stack, useLocalSearchParams, useRouter } from "expo-router";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Alert, AppState, Pressable, Text, useWindowDimensions, View } from "react-native";
import { useSharedValue } from "react-native-reanimated";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { ActionBar, ActionBarSpace } from "../../../components/ActionBar";
import { CoAuthoredToggle } from "../../../components/CoAuthoredToggle";
import { ContextCard } from "../../../components/ContextCard";
import { SinceCard, Summary } from "../../../components/ContextSession";
import { OriginSheet } from "../../../components/OriginSheet";
import { Pane } from "../../../components/Pane";
import { ReadOnlyNote } from "../../../components/ReadOnly";
import { CardTexts } from "../../../components/review/CardTexts";
import { contextChangesKey, PAGER_LIMIT } from "../../../components/review/ContextChanges";
import { SafeAreaView } from "../../../components/SafeArea";
import {
  StackedCard,
  SwipeCard,
  type SwipeAction,
  type SwipeCardHandle,
} from "../../../components/SwipeCard";
import { WordingFields } from "../../../components/WordingFields";
import { useAuth } from "../../../lib/auth";
import {
  contextCopy,
  contextRefusedText,
  decidedByText,
  keepRefusedText,
  stillWaitingText,
} from "../../../lib/labels";
import {
  contextCardId,
  contextCopyKind,
  contextDeckView,
  contextDecision,
  keepRefusedReason,
  keepRefusedShown,
  refusalCode,
  sendContextDecision,
  sessionThrough,
  sinceHasNews,
  widestReach,
} from "../../../lib/contextDeck";
import { ReadNotice } from "../../../components/List";
import { NO_WORDS } from "../../../components/Skeleton";
import { OnlineOnly } from "../../../components/OnlineOnly";
import { inboxKey } from "../../../lib/home";
import { useOnline } from "../../../lib/online";
import { useReadOnly, type ReadOnly } from "../../../lib/readOnly";
import { ownErrorText, readOnlyOf } from "../../../lib/serverError";
import { useUses } from "../../../lib/uses";
import { deckColumn, isWide, READABLE } from "../../../lib/wide";
import { useWordForms, type FormAnswer } from "../../../lib/wordForms";

const STACK = 2;

/** The cards on the screen: those of a session, or the deck's in a read-only workspace. */
type Dealt = Pick<ContextSession, "cards" | "bound" | "held_by_others" | "since">;

type Phase =
  | { kind: "starting" }
  | { kind: "session"; session: ContextSession }
  | { kind: "reading"; session: Dealt }
  | { kind: "ending"; session: ContextSession }
  | { kind: "summary"; end: ContextSessionEnd }
  | { kind: "failed"; error?: unknown };

/**
 * The card a session opens at: as the session dealt it, else as the Review tab
 * shows it, for a card that is not among the first ones of the project.
 */
function askedCard(
  session: Dealt,
  qc: QueryClient,
  ws: string,
  project: string,
  isAsked: (card: Pick<Card, "item">) => boolean,
): ContextSession["cards"][number] | undefined {
  const dealt = session.cards.find(isAsked);
  if (dealt) return dealt;
  const shown = qc.getQueryData<ContextDeck>(contextChangesKey(ws, project))?.cards.find(isAsked);
  return shown && outsideSession(shown);
}

/** A card without what only a session has. */
function outsideSession(card: Card): Dealt["cards"][number] {
  return { ...card, channels: [], proposals: [] };
}

export default function ContextSessionScreen() {
  const router = useRouter();
  const { ws, project, kind, item, profile } = useLocalSearchParams<{
    ws: string;
    project: string;
    /** The card to open at, by its item. */
    kind?: string;
    item?: string;
    profile?: string;
  }>();
  const { client } = useAuth();
  const qc = useQueryClient();
  const [pageBackground, pageForeground] = useCSSVariable([
    "--color-background",
    "--color-foreground",
  ]);

  const [phase, setPhase] = useState<Phase>({ kind: "starting" });
  const [showSince, setShowSince] = useState(false);
  const [decided, setDecided] = useState<string[]>([]);
  const [later, setLater] = useState<string[]>([]);
  const [notice, setNotice] = useState<string | null>(null);
  const [originOf, setOriginOf] = useState<Card | null>(null);
  // Who wrote the cards a session deals: the server narrows the deal.
  const [coauthored, setCoAuthored] = useState<CoAuthored | undefined>(undefined);
  const coauthoredRef = useRef(coauthored);
  coauthoredRef.current = coauthored;
  // The inbox has the read-only workspaces. A rejected session or decision shows
  // it too, while the inbox is older than that.
  const known = useReadOnly(ws);
  const [rejected, setRejected] = useState<ReadOnly>();
  const readOnly = known ?? rejected;
  const closed = known !== undefined;
  const closedRef = useRef(closed);
  closedRef.current = closed;
  /** Whether an error is the server's rejection of a change in a read-only workspace. */
  const isRejected = useCallback(
    (error: unknown) => {
      const why = readOnlyOf(error);
      if (!why) return false;
      setRejected(why);
      void qc.invalidateQueries({ queryKey: inboxKey });
      return true;
    },
    [qc],
  );
  const drag = useSharedValue(0);
  const swipeRef = useRef<SwipeCardHandle>(null);

  // The session the server still holds cards for, and the decisions in
  // flight, which the session waits for before it ends.
  const live = useRef<string | null>(null);
  const inFlight = useRef(new Set<Promise<unknown>>());
  const sent = useRef(false);

  const endQuietly = useCallback(() => {
    const sid = live.current;
    if (!sid) return;
    live.current = null;
    void client.endContextSession(ws, project, sid).catch(() => {});
  }, [client, ws, project]);

  // The card tapped on the Review tab, until the person decides it or puts it off.
  const asked = useRef(kind && item ? { kind, id: item, profile } : undefined);
  const isAsked = useCallback(
    ({ item: i }: Pick<Card, "item">) =>
      i.kind === asked.current?.kind &&
      i.id === asked.current.id &&
      (i.profile ?? "") === (asked.current.profile ?? ""),
    [],
  );

  /** The deck's cards, to read. */
  const readDeck = useCallback(async (): Promise<Dealt> => {
    const deck = await client.contextDeck(ws, project, {
      limit: PAGER_LIMIT,
      coauthored: coauthoredRef.current,
    });
    return { cards: deck.cards.map(outsideSession), bound: true, held_by_others: 0 };
  }, [client, ws, project]);

  const start = useCallback(async () => {
    endQuietly();
    setPhase({ kind: "starting" });
    setRejected(undefined);
    setDecided([]);
    setLater([]);
    setNotice(null);
    // The server deals the cards, so a session starts online only.
    if (!onlineManager.isOnline()) {
      setPhase({ kind: "failed" });
      return;
    }
    /** The card that was tapped, then the others in their order. */
    const opened = <T extends Dealt>(dealt: T): T => {
      const first = asked.current && askedCard(dealt, qc, ws, project, isAsked);
      setShowSince(!first && sinceHasNews(dealt.since));
      return first
        ? { ...dealt, cards: [first, ...dealt.cards.filter((c) => !isAsked(c))] }
        : dealt;
    };
    try {
      if (closedRef.current) {
        setPhase({ kind: "reading", session: opened(await readDeck()) });
        return;
      }
      let session: ContextSession;
      try {
        session = await client.startContextSession(ws, project, {
          coauthored: coauthoredRef.current,
        });
      } catch (error) {
        if (!isRejected(error)) throw error;
        setPhase({ kind: "reading", session: opened(await readDeck()) });
        return;
      }
      if (session.cards.length > 0) live.current = session.session.id;
      else void client.endContextSession(ws, project, session.session.id).catch(() => {});
      setPhase({ kind: "session", session: opened(session) });
    } catch (error) {
      setPhase({ kind: "failed", error });
    }
  }, [client, ws, project, endQuietly, qc, isAsked, readDeck, isRejected]);

  // Start on open; end on leaving. Sending the app to the background ends the
  // session, and coming back starts a new one.
  const startRef = useRef(start);
  startRef.current = start;
  const endRef = useRef(endQuietly);
  endRef.current = endQuietly;
  useEffect(() => {
    void startRef.current();
    let resume = false;
    const sub = AppState.addEventListener("change", (state) => {
      if (state === "background" && live.current) {
        resume = true;
        endRef.current();
      } else if (state === "active" && resume) {
        resume = false;
        void startRef.current();
      }
    });
    return () => {
      sub.remove();
      endRef.current();
    };
  }, []);

  // A workspace that accepts changes again has sessions again.
  const wasClosed = useRef(closed);
  useEffect(() => {
    if (wasClosed.current && !closed) void startRef.current();
    wasClosed.current = closed;
  }, [closed]);

  // The Review tab shows the same cards, so it reads them again after a decision.
  useEffect(() => {
    const pending = inFlight.current;
    return () => {
      if (!sent.current) return;
      void Promise.allSettled(pending).then(() =>
        qc.invalidateQueries({ queryKey: contextChangesKey(ws, project) }),
      );
    };
  }, [qc, ws, project]);

  // A session that could not start offline starts once there is a connection.
  const online = useOnline();
  const waitsForConnection = useRef(false);
  useEffect(() => {
    if (phase.kind !== "failed") waitsForConnection.current = false;
    else if (!online) waitsForConnection.current = true;
    else if (waitsForConnection.current) void startRef.current();
  }, [online, phase.kind]);

  const session: Dealt | null =
    phase.kind === "session" || phase.kind === "ending" || phase.kind === "reading"
      ? phase.session
      : null;
  const cards = session?.cards ?? [];
  const view = useMemo(
    () => contextDeckView(cards, new Set(decided), later),
    [cards, decided, later],
  );
  const through =
    !readOnly &&
    session !== null &&
    cards.length > 0 &&
    sessionThrough(cards, new Set(decided), later);
  const top = through ? undefined : view[0];
  const behind = through ? [] : view.slice(1, 1 + STACK);
  const onlyCard = view.length === 1;
  const widest = useMemo(() => widestReach(cards), [cards]);
  const added = useMemo(
    () => new Set((session?.since?.added ?? []).map((a) => `${a.item.kind}:${a.item.id}`)),
    [session],
  );

  // Once every card is decided or put off, the session ends and the summary
  // takes its place.
  useEffect(() => {
    if (!through || phase.kind !== "session") return;
    const current = phase.session;
    setPhase({ kind: "ending", session: current });
    void (async () => {
      await Promise.allSettled(inFlight.current);
      live.current = null;
      try {
        const end = await client.endContextSession(ws, project, current.session.id);
        setPhase({ kind: "summary", end });
      } catch {
        setPhase({ kind: "failed" });
      }
      void qc.invalidateQueries({ queryKey: ["review-inbox"] });
    })();
  }, [through, phase, client, ws, project, qc]);

  const send = useCallback(
    (d: ContextDecision) => {
      sent.current = true;
      const p = sendContextDecision(client, ws, project, d)
        .then((result) => {
          if (result.outcome === "proposed") setNotice(t("Sent for review as a change set."));
          else if (result.outcome === "self_reviewed")
            setNotice(t("Self-reviewed. Another member decides it next."));
          else if (result.outcome === "waiting") setNotice(stillWaitingText(result.proposed_by));
          // The item no longer waits either way, so it stays out of the deck.
          else if (result.outcome === "decided_by")
            setNotice(decidedByText(result.action, result.name));
          else if (result.outcome === "gone") setNotice(t("Someone reviewed this item already."));
          void qc.invalidateQueries({ queryKey: ["review-inbox"] });
        })
        .catch((err: unknown) => {
          // The card counts as put off, with what the server said.
          isRejected(err);
          const id = contextCardId(d);
          setDecided((ids) => ids.filter((x) => x !== id));
          setLater((ids) => [...ids.filter((x) => x !== id), id]);
          setNotice(
            ownErrorText(err) ??
              contextRefusedText(refusalCode(err)) ??
              t("The decision was not saved. The item is back at the end of the deck."),
          );
        })
        .finally(() => inFlight.current.delete(p));
      inFlight.current.add(p);
    },
    [client, ws, project, qc, isRejected],
  );

  const record = useCallback(
    (card: Card, action: "keep" | "reject", edit?: WordingEdit, forms?: FormAnswer) => {
      if (isAsked(card)) asked.current = undefined;
      setDecided((ids) => [...ids, contextCardId(card)]);
      send(contextDecision(card, action, edit, forms));
      if (action === "keep")
        void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Success);
      else void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Medium);
    },
    [send, isAsked],
  );

  // A proposed term's actions say what they do to it: keep makes it a term
  // of the project, and retire records that it is not one. A proposed
  // translation's keep adds the term in its language.
  const copyKind = contextCopyKind(top);
  // The keep of the member who directed the work, in a team under a policy,
  // is a self-review: it moves the card to a peer, who decides it.
  const selfReview = top?.basis === "self_review";
  const suggests = top?.suggests;
  const copy = useMemo(() => {
    const words = contextCopy(copyKind, suggests);
    return selfReview
      ? {
          ...words,
          keepHint: t(
            "Records that you checked your agent's work. Another member then decides it. Same as swiping right.",
          ),
        }
      : words;
  }, [copyKind, selfReview, suggests]);

  // The reviewer's own wording for a proposed translation, while they edit it.
  // It is held against the card it was written for, so the next card opens
  // with none.
  const [edit, setEdit] = useState<{ id: string; wording: WordingEdit } | null>(null);
  const topId = top ? contextCardId(top) : "";
  const wording = edit && edit.id === topId ? edit.wording : null;
  const setWording = useCallback(
    (next: WordingEdit | null) => setEdit(next && { id: topId, wording: next }),
    [topId],
  );

  const wordForms = useWordForms(top, ws, project);
  const formsLeft = wordForms?.answer;

  const onAction = useCallback(
    (action: SwipeAction) => {
      if (!top) return;
      if (action === "approve") record(top, "keep", undefined, formsLeft);
      else if (action === "later") {
        const id = contextCardId(top);
        if (isAsked(top)) asked.current = undefined;
        setLater((ids) => [...ids.filter((x) => x !== id), id]);
        // The only card is the next one too, so it comes back.
        if (onlyCard) swipeRef.current?.restore("up");
      } else if (action === "reject") {
        Alert.alert(copy.retireTitle, copy.retireText, [
          {
            text: t("Cancel"),
            style: "cancel",
            onPress: () => swipeRef.current?.restore("left"),
          },
          { text: copy.retire, style: "destructive", onPress: () => record(top, "reject") },
        ]);
      }
    },
    [top, record, copy, isAsked, formsLeft, onlyCard],
  );

  const canKeep = top?.actions.includes("keep") ?? false;
  const canReject = top?.actions.includes("reject") ?? false;
  const decides = online && !readOnly;
  const total = cards.length;
  // While the cards are only read, they come round again, so the count is the
  // place of the card on view.
  const handled = readOnly
    ? top
      ? cards.findIndex((c) => contextCardId(c) === topId)
      : 0
    : new Set([...decided, ...later]).size;
  const starting = phase.kind === "starting";
  const sinceCard = showSince && session?.since && !through ? session.since : null;
  // A wide window has the texts of the card beside it, and the same two columns
  // while the session starts, so the card has its final place.
  const { width } = useWindowDimensions();
  const column = deckColumn(width);
  const split = isWide(width) && (starting || (top !== undefined && !sinceCard));
  const scope = useMemo(() => ({ workspace: ws, project }), [ws, project]);
  // The texts of the next card are looked up ahead.
  useUses(scope, behind[0], { on: split });
  const sessionCard = (c: (typeof cards)[number]) => ({
    widest,
    channels: c.channels,
    proposals: c.proposals,
    isNew: added.has(`${c.item.kind}:${c.item.id}`),
  });

  return (
    <SafeAreaView className="bg-background flex-1" edges={["bottom", "left", "right"]}>
      <Stack.Screen
        options={{
          headerStyle: { backgroundColor: String(pageBackground) },
          headerTintColor: String(pageForeground),
          headerShadowVisible: false,
        }}
      />
      {/* The card is the second column in both layouts, so its place in a swipe and an
          open edit stay as they are while the window is resized. */}
      <View className="flex-1 flex-row justify-center">
        {split ? (
          <View key="texts" testID="context-texts" className="border-border flex-1 border-r">
            <Pane width={width - column}>
              {top ? (
                <CardTexts
                  key={contextCardId(top)}
                  scope={scope}
                  card={top}
                  left={wordForms?.left}
                />
              ) : (
                <ReadNotice state="loading" shape="document" size="screen" />
              )}
            </Pane>
          </View>
        ) : null}
        <View
          key="card"
          testID="context-column"
          className={split ? "overflow-hidden" : "max-w-180 flex-1"}
          style={split ? { width: column } : undefined}
        >
          <Pane width={split ? column : Math.min(width, READABLE)}>
            {phase.kind === "session" || phase.kind === "reading" || starting ? (
              <View className="px-5 pt-2">
                <CoAuthoredToggle
                  value={coauthored}
                  onChange={(next) => {
                    void Haptics.selectionAsync();
                    setCoAuthored(next);
                    coauthoredRef.current = next;
                    void start();
                  }}
                />
              </View>
            ) : null}

            {starting || total > 0 ? (
              <View
                accessibilityElementsHidden={starting}
                importantForAccessibility={starting ? "no-hide-descendants" : "auto"}
                className="gap-2 px-5 pt-2 pb-1"
              >
                <Text testID="context-progress" className="text-foreground text-sm font-semibold">
                  {total > 0
                    ? t("{position} of {total}", { position: Math.min(handled + 1, total), total })
                    : NO_WORDS}
                </Text>
                <View
                  className="bg-muted h-1 overflow-hidden rounded-full"
                  importantForAccessibility="no"
                >
                  <View
                    className="from-prism-1 via-prism-3 to-prism-5 h-1 rounded-full bg-linear-to-r"
                    style={{ width: `${total > 0 ? (handled / total) * 100 : 0}%` }}
                  />
                </View>
              </View>
            ) : null}

            {session && !session.bound ? (
              <Text className="text-muted-foreground px-5 pb-2 text-xs">
                Push this project from kapi before you keep items.
              </Text>
            ) : null}

            {notice ? (
              <View
                testID="context-notice"
                className="bg-warning mx-4 mb-2 gap-1 rounded-xl px-3 py-2"
              >
                <Text className="text-warning-foreground text-sm">{notice}</Text>
                <Pressable accessibilityRole="button" onPress={() => setNotice(null)}>
                  <Text className="text-warning-foreground text-sm font-semibold">Dismiss</Text>
                </Pressable>
              </View>
            ) : null}

            <View className="flex-1 px-5 pt-3 pb-6">
              {starting ? (
                <ReadNotice state="loading" shape="review-card" size="screen" />
              ) : phase.kind === "ending" ? (
                <ReadNotice state="loading" shape="lines" size="inline" />
              ) : phase.kind === "failed" ? (
                <ReadNotice
                  state={online ? "failed" : "away"}
                  error={phase.error}
                  onRetry={() => void start()}
                  size="screen"
                />
              ) : phase.kind === "summary" ? (
                <Summary end={phase.end} onMore={() => void start()} onStop={() => router.back()} />
              ) : sinceCard ? (
                <SinceCard since={sinceCard} onStart={() => setShowSince(false)} />
              ) : top ? (
                <View className="flex-1">
                  {behind
                    .map((c, i) => (
                      <StackedCard key={contextCardId(c)} depth={i + 1} progress={drag}>
                        <ContextCard card={c} session={sessionCard(c)} />
                      </StackedCard>
                    ))
                    .reverse()}
                  <SwipeCard
                    key={contextCardId(top)}
                    ref={swipeRef}
                    canApprove={canKeep && decides}
                    canReject={canReject && decides}
                    canFix={false}
                    onApproveRefused={() => {
                      if (!decides) return;
                      // The card states its own reason; repeating it in a banner
                      // shows the same sentence twice.
                      if (keepRefusedShown(top)) {
                        void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Warning);
                        return;
                      }
                      const reason = keepRefusedReason(top);
                      if (reason) setNotice(keepRefusedText(reason, canReject));
                    }}
                    stamps={{ approve: copy.keep, reject: copy.retire }}
                    onAction={onAction}
                    progress={drag}
                  >
                    <ContextCard
                      card={top}
                      scope={{ ws, project }}
                      textsBeside={split}
                      wordForms={wordForms && { ...wordForms, fixed: readOnly !== undefined }}
                      session={sessionCard(top)}
                      onOpenOrigin={() => {
                        void Haptics.selectionAsync();
                        setOriginOf(top);
                      }}
                    />
                  </SwipeCard>
                </View>
              ) : (
                <Empty heldByOthers={session?.held_by_others ?? 0} coauthored={coauthored} />
              )}
            </View>

            <OriginSheet
              card={originOf}
              load={(op, cursor, signal) =>
                client.with({ signal }).contextOrigin(ws, project, op, { cursor, limit: 50 })
              }
              onClose={() => setOriginOf(null)}
            />

            {readOnly && top && !sinceCard ? <ReadOnlyNote readOnly={readOnly} /> : null}

            {top?.translation && canKeep && !sinceCard && online ? (
              <TranslationEdit
                readOnly={readOnly !== undefined}
                translation={top.translation}
                keep={suggests ? copy.keep : t("Keep your wording")}
                edit={wording}
                onEdit={setWording}
                onKeep={(edited) => record(top, "keep", edited)}
              />
            ) : null}

            {starting ? <ActionBarSpace /> : null}

            {top && !sinceCard ? (
              <OnlineOnly className="mx-5 min-h-18">
                <ActionBar
                  canApprove={canKeep}
                  canReject={canReject}
                  readOnly={readOnly !== undefined}
                  showFix={false}
                  canUndo={false}
                  onUndo={() => {}}
                  labels={{
                    approve: copy.keep,
                    approveHint: copy.keepHint,
                    approveDenied: keepRefusedText(keepRefusedReason(top) ?? "own_work", canReject),
                    reject: copy.retire,
                    rejectHint: copy.retireHint,
                  }}
                  onAction={(a) => {
                    if (swipeRef.current) swipeRef.current.swipe(a);
                    else onAction(a);
                  }}
                />
              </OnlineOnly>
            ) : null}
          </Pane>
        </View>
      </View>
    </SafeAreaView>
  );
}

/**
 * Edit, then keep: the reviewer writes the term and its forms in their own
 * words and keeps those instead of the proposal.
 */
function TranslationEdit({
  readOnly,
  translation,
  keep,
  edit,
  onEdit,
  onKeep,
}: {
  /** The workspace accepts no changes: Edit is shown and takes no press. */
  readOnly: boolean;
  translation: ContextTranslation;
  /** What the button that keeps the edit says. */
  keep: string;
  edit: WordingEdit | null;
  onEdit: (edit: WordingEdit | null) => void;
  onKeep: (edit: WordingEdit) => void;
}) {
  if (edit === null) {
    return (
      <Pressable
        testID="context-translation-edit"
        accessibilityRole="button"
        accessibilityHint="Change the wording before you keep it."
        disabled={readOnly}
        onPress={() => onEdit({ text: translation.proposed })}
        hitSlop={8}
        className={`self-center px-4 pb-2 ${readOnly ? "opacity-35" : "active:opacity-70"}`}
      >
        <Text className="text-primary text-sm font-medium">Edit</Text>
      </Pressable>
    );
  }
  const cannotSave = readOnly || edit.text.trim() === "";
  return (
    <View className="gap-2 px-5 pb-2">
      <WordingFields
        testID="context-translation-input"
        wording={translation}
        withForms
        edit={edit}
        onEdit={onEdit}
      />
      <View className="flex-row justify-end gap-4">
        <Pressable accessibilityRole="button" onPress={() => onEdit(null)} hitSlop={8}>
          <Text className="text-muted-foreground text-sm font-medium">Cancel</Text>
        </Pressable>
        <Pressable
          testID="context-translation-save"
          accessibilityRole="button"
          disabled={cannotSave}
          onPress={() => onKeep(edit)}
          hitSlop={8}
          className={cannotSave ? "opacity-50" : "active:opacity-70"}
        >
          <Text className="text-primary text-sm font-semibold">{keep}</Text>
        </Pressable>
      </View>
    </View>
  );
}

/** A session that dealt nothing: no card waits, or other people's sessions hold them. */
function Empty({
  heldByOthers,
  coauthored,
}: {
  heldByOthers: number;
  coauthored: CoAuthored | undefined;
}) {
  const [approve] = useCSSVariable(["--color-approve"]);
  return (
    <View testID="context-done" className="flex-1 items-center justify-center gap-4">
      <Ionicons name="checkmark-circle" size={64} color={String(approve)} />
      <Text accessibilityRole="header" className="text-foreground text-2xl font-semibold">
        Context reviewed
      </Text>
      <Text className="text-muted-foreground text-center text-base">
        {heldByOthers > 0
          ? t(
              "{count, plural, one {{count, number} item is in someone else's session now.} other {{count, number} items are in other people's sessions now.}}",
              { count: heldByOthers },
            )
          : coauthored === "agent"
            ? t("No card an agent co-authored waits for review.")
            : coauthored === "mine"
              ? t("No card waits from an agent you directed.")
              : t("Nothing waits for review.")}
      </Text>
    </View>
  );
}
