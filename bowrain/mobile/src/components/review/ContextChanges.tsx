// The Suggestions part of the Review tab: the context changes waiting for the person,
// one project at a time. Each project shows its waiting changes as cards in
// a pager, one card a screen wide, swiped sideways, each decided in place
// with Drop, Edit or Keep. A decided card leaves the pager. A tap on a card
// opens the session (context.tsx) at that card, in full, and the project's
// header opens it at the server's first one. The server deals the cards in its
// order (GET …/context/deck) and records each decision (POST
// …/context/deck/decide).
//
// In a wide window the texts of one card are beside the list: the card on view
// in the project the person touched last. That card is marked. A tap on another
// card marks it, and a tap on the marked one opens the session.
import type {
  ContextCard,
  ContextInboxEntry,
  ProjectScope,
  WordingEdit,
} from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import * as Haptics from "expo-haptics";
import { memo, useCallback, useEffect, useMemo, useState } from "react";
import {
  Alert,
  FlatList,
  Pressable,
  Text,
  View,
  type NativeScrollEvent,
  type NativeSyntheticEvent,
} from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { contextCopy, contextRefusedText, decidedByText, stillWaitingText } from "../../lib/labels";
import { useCSSVariable } from "uniwind";

import { useAuth } from "../../lib/auth";
import {
  contextCardId,
  contextCopyKind,
  contextDecision,
  refusalCode,
  sendContextDecision,
} from "../../lib/contextDeck";
import { openContext } from "../../lib/reviewNav";
import { ContextChangeCard, PAGER_ROOM } from "./ContextChangeCard";
import { useReadOnly } from "../../lib/readOnly";
import { useReadState } from "../../lib/readState";
import { ownErrorText } from "../../lib/serverError";
import { useSuggestionChoice } from "../../lib/suggestionChoice";
import { useLargeText } from "../../lib/textScale";
import type { FormAnswer } from "../../lib/wordForms";
import { QueryState } from "../List";
import { useColumnWidth } from "../Pane";

/** How many cards a project's pager loads; the session works through the rest. */
export const PAGER_LIMIT = 20;

/**
 * The gutter either side of a card in a pager, and the gap to the next card. The
 * gap has both gutters, so a card at rest has no strip of its neighbour beside it.
 */
const GUTTER = PAGER_ROOM.side;
const GAP = GUTTER * 2;

export function contextChangesKey(ws: string, project: string) {
  return ["context-changes", ws, project] as const;
}

/** A project's changes: a header, then its cards in a sideways pager. */
export const ProjectChanges = memo(function ProjectChanges({
  entry,
  where,
  onDecided,
  marked,
  onTouched,
}: {
  entry: ContextInboxEntry;
  /** The project's name, with its workspace when the list spans several. */
  where: string;
  /** A decision landed; the inbox counts have moved. */
  onDecided: () => void;
  /** Beside a detail: whether it has the texts of this project's card. Undefined on a phone. */
  marked?: boolean;
  /** The person used a card of this project. Undefined on a phone. */
  onTouched?: (entry: ContextInboxEntry) => void;
}) {
  const { client } = useAuth();
  const qc = useQueryClient();
  const column = useColumnWidth();
  const muted = useCSSVariable("--color-muted-foreground");
  const scope: ProjectScope = useMemo(
    () => ({ workspace: entry.workspace, project: entry.project }),
    [entry.workspace, entry.project],
  );
  const deck = useQuery({
    queryKey: contextChangesKey(entry.workspace, entry.project),
    queryFn: ({ signal }) =>
      client.with({ signal }).contextDeck(entry.workspace, entry.project, { limit: PAGER_LIMIT }),
  });
  const read = useReadState(deck);
  const readOnly = useReadOnly(entry.workspace);
  const [decided, setDecided] = useState<ReadonlySet<string>>(new Set());
  const [busy, setBusy] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [page, setPage] = useState(0);

  const cards = useMemo(
    () => (deck.data?.cards ?? []).filter((c) => !decided.has(contextCardId(c))),
    [deck.data, decided],
  );
  const cardWidth = column - GUTTER * 2;
  const touch = useCallback(() => onTouched?.(entry), [onTouched, entry]);
  const { large, lines } = useLargeText();
  const onView = cards[Math.min(page, cards.length - 1)];
  const { choose } = useSuggestionChoice();
  useEffect(() => {
    if (marked) choose(read === "loading" ? undefined : { scope, card: onView });
  }, [marked, choose, read, scope, onView]);

  const decide = useCallback(
    async (
      card: ContextCard,
      action: "keep" | "reject",
      edit?: WordingEdit,
      forms?: FormAnswer,
    ) => {
      const id = contextCardId(card);
      setBusy(id);
      setNotice(null);
      touch();
      try {
        const result = await sendContextDecision(
          client,
          entry.workspace,
          entry.project,
          contextDecision(card, action, edit, forms),
        );
        setDecided((s) => new Set([...s, id]));
        if (result.outcome === "proposed") setNotice(t("Sent for review as a change set."));
        else if (result.outcome === "suggested")
          setNotice(t("Saved as your suggestion. Another member decides it."));
        else if (result.outcome === "waiting") setNotice(stillWaitingText(result.proposed_by));
        else if (result.outcome === "decided_by")
          setNotice(decidedByText(result.action, result.name));
        else if (result.outcome === "gone") setNotice(t("Someone reviewed this item already."));
        if (action === "keep")
          void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Success);
        else void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Medium);
        onDecided();
        void qc.invalidateQueries({ queryKey: ["context-impact", entry.workspace, entry.project] });
      } catch (err) {
        const code = refusalCode(err);
        // A card that changed comes back as it reads now.
        if (code === "stale" || code === "not_pending") void deck.refetch();
        // The pager's own wording where the deck's would mislead (a stale
        // card here shows again as it reads, rather than at the end), then
        // the deck's, then a plain failure.
        setNotice(
          ownErrorText(err) ??
            pagerRefusedText(code) ??
            contextRefusedText(code) ??
            t("The decision was not saved. Try again."),
        );
      } finally {
        setBusy(null);
      }
    },
    [client, entry.workspace, entry.project, onDecided, touch, qc, deck],
  );

  const onScroll = useCallback(
    (e: NativeSyntheticEvent<NativeScrollEvent>) => {
      const x = e.nativeEvent.contentOffset.x;
      setPage(Math.max(0, Math.round(x / (cardWidth + GAP))));
    },
    [cardWidth],
  );

  const position = Math.min(page + 1, cards.length);
  // The deck counts every card it deals, including those only put off or
  // dropped (a contested side); the pager holds its first page of them.
  const waiting = Math.max(cards.length, (deck.data?.counts.total ?? 0) - decided.size);

  return (
    <View testID={`changes-${entry.project}`} className="gap-3 pb-6">
      <Pressable
        testID={`changes-session-${entry.project}`}
        accessibilityRole="button"
        accessibilityHint="Opens every change in this project as a deck to swipe through."
        onPress={() => openContext(entry)}
        className={`gap-2 px-4 active:opacity-70 ${large ? "" : "flex-row items-center"}`}
      >
        <View className={large ? "" : "min-w-0 flex-1"}>
          <Text
            className="text-foreground text-base font-semibold"
            numberOfLines={large ? lines : 1}
          >
            {where}
          </Text>
          <Text className="text-muted-foreground text-[11px] tabular-nums">
            {cards.length > 0
              ? t("{position, number} of {count, number} waiting", { position, count: waiting })
              : t(
                  "{count, plural, one {{count, number} change waiting} other {{count, number} changes waiting}}",
                  { count: entry.waiting },
                )}
          </Text>
        </View>
        <View className="flex-row items-center gap-2">
          <Text className="text-primary text-sm font-semibold">Session</Text>
          <Ionicons name="chevron-forward" size={16} color={String(muted)} />
        </View>
      </Pressable>

      {notice ? (
        <Pressable
          testID="changes-notice"
          accessibilityRole="button"
          accessibilityHint="Dismiss"
          onPress={() => setNotice(null)}
          className="bg-warning mx-4 rounded-xl px-3 py-2"
        >
          <Text className="text-warning-foreground text-sm">{notice}</Text>
        </Pressable>
      ) : null}

      {read !== "ready" ? (
        <QueryState query={deck} shape="review-card" size="section" />
      ) : cards.length === 0 ? (
        <Text testID="changes-done" className="text-muted-foreground px-4 text-sm">
          You have decided every change shown here. Pull to refresh for more.
        </Text>
      ) : (
        <FlatList
          testID={`changes-pager-${entry.project}`}
          horizontal
          data={cards}
          keyExtractor={contextCardId}
          showsHorizontalScrollIndicator={false}
          keyboardShouldPersistTaps="handled"
          decelerationRate="fast"
          snapToInterval={cardWidth + GAP}
          snapToAlignment="start"
          disableIntervalMomentum
          contentContainerStyle={{
            paddingHorizontal: GUTTER,
            paddingTop: PAGER_ROOM.top,
            paddingBottom: PAGER_ROOM.bottom,
            gap: GAP,
            // Each card ends below its own buttons.
            alignItems: "flex-start",
          }}
          // The room above a card is part of the gap to the project's name.
          style={{ marginTop: -PAGER_ROOM.top }}
          onScrollBeginDrag={touch}
          onScroll={onScroll}
          scrollEventThrottle={32}
          extraData={page}
          renderItem={({ item, index }) => (
            <ContextChangeCard
              card={item}
              scope={scope}
              width={cardWidth}
              busy={busy === contextCardId(item)}
              readOnly={readOnly !== undefined}
              near={Math.abs(index - page) <= 1}
              beside={
                marked === undefined
                  ? undefined
                  : { marked: marked && item === onView, onMark: touch }
              }
              onOpen={() => openContext(entry, item.item)}
              onKeep={(edit, forms) => void decide(item, "keep", edit, forms)}
              onDrop={() => {
                const copy = contextCopy(contextCopyKind(item));
                Alert.alert(copy.retireTitle, copy.retireText, [
                  { text: t("Cancel"), style: "cancel" },
                  {
                    text: t("Drop"),
                    style: "destructive",
                    onPress: () => void decide(item, "reject"),
                  },
                ]);
              }}
            />
          )}
        />
      )}
    </View>
  );
});

/** The pager's own wording for a refusal, where the deck's would mislead. */
function pagerRefusedText(code: string): string | undefined {
  switch (code) {
    case "stale":
      return t("This change was edited after you opened it. The card has the current text.");
    case "failed":
      return t("The decision was not saved. Try again.");
    default:
      return undefined;
  }
}
