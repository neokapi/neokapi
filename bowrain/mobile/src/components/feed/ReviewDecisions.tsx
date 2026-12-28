// The decisions a review entry of the feed counts, each beside the
// translation as it stands now, with Undo on the reader's own decisions that
// still hold. Undo withdraws the decision with a new one on the revision the
// server listed, through the same queue as the deck's decisions.
import type { FeedDecision } from "@neokapi/bowrain-client";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import * as Haptics from "expo-haptics";
import { useState } from "react";
import { Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { useAuth } from "../../lib/auth";
import {
  feedDecisionsKey,
  lastDecision,
  readLog,
  WITHDRAW_KEY,
  type WithdrawVars,
} from "../../lib/decisions";
import { openText } from "../../lib/documents";
import { ageLabel } from "../../lib/feed";
import { DecisionRow, type DecisionRowKind } from "../DecisionRow";
import { useReadState } from "../../lib/readState";
import { QueryState } from "../List";

const KINDS: Record<string, DecisionRowKind> = {
  approved: "approve",
  rejected: "reject",
  unreviewed: "withdraw",
};

export function ReviewDecisions({
  ws,
  project,
  entry,
}: {
  ws: string;
  project: string;
  entry: string;
}) {
  const { client } = useAuth();
  const qc = useQueryClient();
  const decisions = useQuery({
    queryKey: feedDecisionsKey(ws, project, entry),
    queryFn: ({ signal }) => client.with({ signal }).feedDecisions(ws, project, entry),
  });
  const withdraw = useMutation<unknown, unknown, WithdrawVars>({ mutationKey: WITHDRAW_KEY });
  const [undoing, setUndoing] = useState<string[]>([]);

  const read = useReadState(decisions);
  const undo = (d: FeedDecision) => {
    // The same decision in this device's log, when it was made here, so the
    // Reviewed list shows it taken back too.
    const mine = lastDecision(
      readLog(qc),
      (e) =>
        e.phase === "done" &&
        e.vars.card.blockId === d.card.blockId &&
        e.vars.card.locale === d.card.locale,
    );
    const id = mine?.vars.id ?? `feed:${entry}:${d.card.blockId}`;
    setUndoing((u) => [...u, d.card.blockId]);
    withdraw.mutate(
      {
        id,
        scope: { workspace: ws, project },
        card: d.card,
        revision: d.card.targetRevision,
      },
      { onSettled: () => setUndoing((u) => u.filter((b) => b !== d.card.blockId)) },
    );
    void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Light);
  };

  if (read !== "ready" || !decisions.data) {
    return (
      <View className="pt-4">
        <QueryState query={decisions} shape="text-cards" size="section" />
      </View>
    );
  }
  const { decisions: list, bulkApproved } = decisions.data;
  return (
    <View testID="feed-decisions" className="gap-3 px-4 pt-4">
      <Text accessibilityRole="header" className="text-foreground text-base font-semibold">
        {t("{count, plural, one {{count, number} decision} other {{count, number} decisions}}", {
          count: list.length,
        })}
      </Text>
      {list.map((d) => (
        <DecisionRow
          key={`${d.card.blockId}:${d.at}`}
          testID={`feed-decision-${d.card.blockId}`}
          kind={KINDS[d.decision] ?? "withdraw"}
          status={`${d.current ? "" : `${t("Changed since")} · `}${ageLabel(d.at, activeLocale())}`}
          target={d.card.target}
          source={d.card.source}
          onOpen={() => openText({ workspace: ws, project }, d.card)}
          dimmed={!d.current}
          reasons={d.reasons}
          note={d.note}
          canUndo={d.canUndo}
          undoing={undoing.includes(d.card.blockId)}
          onUndo={() => undo(d)}
        />
      ))}
      {bulkApproved > 0 ? (
        <Text className="text-muted-foreground text-sm">
          {t(
            "{count, plural, one {{count, number} more was approved in one pass and is not listed.} other {{count, number} more were approved in one pass and are not listed.}}",
            { count: bulkApproved },
          )}
        </Text>
      ) : null}
    </View>
  );
}
