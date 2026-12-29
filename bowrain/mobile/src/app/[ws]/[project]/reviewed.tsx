// The decisions made on this device in a project that still stand, newest
// first, with where each one is and Undo on every one that can still be taken
// back. Opened from the deck, it lists that language. A held or queued
// decision is dropped, a sent one is withdrawn with a new decision, and an
// undone decision leaves the list.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import * as Haptics from "expo-haptics";
import { useLocalSearchParams } from "expo-router";
import { FlatList, Text } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { DecisionRow } from "../../../components/DecisionRow";
import { SafeAreaView } from "../../../components/SafeArea";
import {
  planUndo,
  undoDecision,
  useDecisionLog,
  WITHDRAW_KEY,
  type LoggedDecision,
  type WithdrawVars,
} from "../../../lib/decisions";
import { openText } from "../../../lib/documents";
import { ageLabel, languageLabel } from "../../../lib/feed";
import { useOnline } from "../../../lib/online";
import { canUndoIn, useReadOnly } from "../../../lib/readOnly";
import { readable } from "../../../lib/wide";

/** Where a decision is, in the reader's words. */
export function statusText(e: LoggedDecision, online: boolean): string {
  switch (e.phase) {
    case "held":
      return t("Not sent yet");
    case "queued":
      return online ? t("Sending") : t("Waits for a connection");
    case "undoing":
      return t("Undoing");
    case "undone":
      return t("Undone");
    case "done":
      switch (e.result?.outcome) {
        case "held":
          return t("Waits for a second reviewer");
        case "self_reviewed":
          return t("Self-reviewed. Waits for another member");
        case "stale":
          return t("The block changed first");
        case "partial":
          return t("Recorded where the text matches");
        case "refused":
          return t("Not accepted");
        default:
          return e.vars.kind === "fix" ? t("Sent. Edit the block again to change it") : t("Sent");
      }
  }
}

/** False for a decision the server returned: the text changed first, or it was not accepted. */
function wasRecorded({ phase, result }: LoggedDecision): boolean {
  return phase !== "done" || (result?.outcome !== "refused" && result?.outcome !== "stale");
}

export default function ReviewedScreen() {
  const { ws, project, locale } = useLocalSearchParams<{
    ws: string;
    project: string;
    locale?: string;
  }>();
  const qc = useQueryClient();
  const online = useOnline();
  const readOnly = useReadOnly(ws);
  const log = useDecisionLog();
  const withdraw = useMutation<unknown, unknown, WithdrawVars>({ mutationKey: WITHDRAW_KEY });
  // An undone decision leaves the list; one being withdrawn stays, marked,
  // until the server confirms.
  const entries = log
    .filter(
      (e) =>
        e.phase !== "undone" &&
        e.vars.scope.workspace === ws &&
        e.vars.scope.project === project &&
        (!locale || e.vars.card.locale === locale),
    )
    .slice()
    .reverse();

  const undo = (id: string) => {
    if (undoDecision(qc, id, (v) => withdraw.mutate(v))) {
      void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Light);
    }
  };

  return (
    <SafeAreaView className="bg-background flex-1" edges={["bottom", "left", "right"]}>
      <FlatList
        data={entries}
        keyExtractor={(e) => e.vars.id}
        contentContainerClassName={`gap-3 px-4 py-4 ${readable}`}
        contentInsetAdjustmentBehavior="automatic"
        ListHeaderComponent={
          locale ? (
            <Text className="text-muted-foreground pb-1 text-sm">
              {t("Your decisions in {language} on this device, newest first.", {
                language: languageLabel(locale, activeLocale()),
              })}
            </Text>
          ) : undefined
        }
        ListEmptyComponent={
          <Text testID="reviewed-empty" className="text-muted-foreground py-10 text-center">
            No decisions on this device yet.
          </Text>
        }
        renderItem={({ item }) => (
          <DecisionRow
            testID={`reviewed-${item.vars.id}`}
            kind={item.vars.kind}
            status={`${statusText(item, online)} · ${ageLabel(new Date(item.vars.madeAt).toISOString(), activeLocale())}`}
            target={
              item.vars.kind === "fix" && item.vars.runs ? item.vars.runs : item.vars.card.target
            }
            source={item.vars.card.source}
            onOpen={() => openText(item.vars.scope, item.vars.card)}
            reasons={item.vars.reasons}
            note={item.vars.note}
            notRecorded={!wasRecorded(item)}
            canUndo={canUndoIn(readOnly, planUndo(qc, item))}
            onUndo={() => undo(item.vars.id)}
          />
        )}
      />
    </SafeAreaView>
  );
}
