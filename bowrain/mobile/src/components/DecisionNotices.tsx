// What became of a decision that did not land as made, above the deck and
// above a page. A correction the server refused keeps the person's words:
// its notice opens them beside the text as it stands now (KeptCorrection),
// and it stays until the person saves them or keeps the current text.
import type { DeckCard, FixReason, ProjectScope } from "@neokapi/bowrain-client";
import type { Run } from "@neokapi/kapi-format";
import { t } from "@neokapi/i18n-react/runtime";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Pressable, Text, View } from "react-native";

import {
  dismissNotice,
  keepsWords,
  keepWords,
  NOTICES_KEY,
  readNotices,
  type DecisionNotice,
  type DecisionVars,
  type Standing,
} from "../lib/decisions";
import { openText } from "../lib/documents";
import { UnsavedDecisions } from "./DecisionStorage";
import { KeptCorrection } from "./KeptCorrection";

/** What a notice tells the reviewer about a decision that did not land as made. */
function noticeText(n: DecisionNotice): string {
  switch (n.kind) {
    case "stale":
      if (keepsWords(n)) {
        return t("The block changed before your correction was saved. Your words are kept.");
      }
      return n.originalMoved
        ? t(
            "The original changed, so your decision was not recorded. The block is back in the deck.",
          )
        : t("The translation changed after you read it. The new version is back in the deck.");
    case "partial":
      return t(
        "Your correction is recorded where the text matches it. Someone else changed the other copies first: check them in the deck.",
      );
    case "held":
      return t("Your correction is saved and waits for another reviewer.");
    case "self_reviewed":
      return t("Recorded as your self-review. Another member approves it next.");
    case "refused":
      return keepsWords(n)
        ? t("The server did not accept your correction. Your words are kept.")
        : t("The server did not accept a decision.");
  }
}

export interface DecisionNoticesProps {
  scope: ProjectScope;
  locale: string;
  /** Read the texts a correction was for as they stand now. */
  loadStanding: (v: DecisionVars, signal?: AbortSignal) => Promise<Standing>;
  /** Record the person's words again, as a correction of the text as it stands. */
  onSave: (card: DeckCard, runs: Run[], reasons: FixReason[]) => void;
}

export function DecisionNotices({ scope, locale, loadStanding, onSave }: DecisionNoticesProps) {
  const qc = useQueryClient();
  const all = useQuery<DecisionNotice[]>({
    queryKey: NOTICES_KEY,
    queryFn: () => readNotices(qc),
    initialData: [],
    staleTime: Infinity,
  }).data;
  const notices = all.filter(
    (n) =>
      n.card.locale === locale &&
      (!n.vars ||
        (n.vars.scope.workspace === scope.workspace && n.vars.scope.project === scope.project)),
  );
  const [openId, setOpenId] = useState<string | null>(null);
  const open = notices.find((n) => n.id === openId && keepsWords(n));
  return (
    <View className={notices.length > 0 ? "pt-2" : undefined}>
      <UnsavedDecisions />
      {notices.map((n) => (
        <View
          key={n.id}
          testID={`notice-${n.kind}`}
          className="bg-warning mx-4 mb-2 gap-1 rounded-xl px-3 py-2"
        >
          <Text className="text-warning-foreground text-sm">{noticeText(n)}</Text>
          {n.message && n.kind === "refused" ? (
            <Text className="text-warning-foreground text-xs">{n.message}</Text>
          ) : null}
          {n.vars?.note && (n.kind === "stale" || n.kind === "refused") ? (
            <Text selectable className="text-warning-foreground text-sm">
              {t("Your note: {note}", { note: n.vars.note })}
            </Text>
          ) : null}
          {keepsWords(n) ? (
            <Pressable
              testID="notice-open-words"
              accessibilityRole="button"
              hitSlop={8}
              onPress={() => setOpenId(n.id)}
            >
              <Text className="text-warning-foreground text-sm font-semibold">
                See your correction
              </Text>
            </Pressable>
          ) : (
            <Pressable accessibilityRole="button" onPress={() => dismissNotice(qc, n.id)}>
              <Text className="text-warning-foreground text-sm font-semibold">Dismiss</Text>
            </Pressable>
          )}
        </View>
      ))}
      <KeptCorrection
        notice={open ?? null}
        loadStanding={loadStanding}
        onEdit={(n, runs) => keepWords(qc, n.id, runs)}
        onSave={(n, card, runs) => {
          // The new correction is on the device before the old words leave it.
          onSave(card, runs, n.vars?.reasons ?? []);
          dismissNotice(qc, n.id);
          setOpenId(null);
        }}
        onDiscard={(n) => {
          dismissNotice(qc, n.id);
          setOpenId(null);
        }}
        onOpen={(scope, text) => {
          // A document opens under an open sheet, so the sheet closes first.
          setOpenId(null);
          openText(scope, text);
        }}
        onClose={() => setOpenId(null)}
      />
    </View>
  );
}
