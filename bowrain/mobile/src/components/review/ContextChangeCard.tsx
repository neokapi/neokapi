// One proposed context change as a card on the Review tab. It
// answers three questions in order: what changes (the rule, term, voice rule
// or note itself), where it applies (its point: the level and the
// coordinates), and its impact (the blocks it reaches and the approvals it
// would send back for review). Drop, Edit and Keep sit at its foot. The
// server deals the card, offers its actions and measures the impact; the
// card lays them out.
import type { ContextCard, ImpactAnswer, ProjectScope, WordingEdit } from "@neokapi/bowrain-client";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { useAuth } from "../../lib/auth";
import {
  contextCopyKind,
  keepRefusedReason,
  keepRefusedShown,
  proposedWording,
} from "../../lib/contextDeck";
import { proposedByNames } from "../../lib/feed";
import {
  contextCopy,
  contextKindLabel,
  contextStatusLabel,
  contextWhereLabels,
  keepRefusedText,
  keptBeforeText,
} from "../../lib/labels";
import { ContextBody } from "../ContextCard";
import { WordingFields } from "../WordingFields";
import { useReadState } from "../../lib/readState";
import { OnlineOnly } from "../OnlineOnly";
import { Skeleton } from "../Skeleton";

function Chip({ label, accent, testID }: { label: string; accent?: boolean; testID?: string }) {
  return (
    <View testID={testID} className={`rounded-full px-3 py-1 ${accent ? "bg-chip" : "bg-muted"}`}>
      <Text
        className={`text-xs font-semibold ${accent ? "text-chip-foreground" : "text-muted-foreground"}`}
      >
        {label}
      </Text>
    </View>
  );
}

function Section({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <View className="gap-1.5">
      <Text className="text-muted-foreground text-xs font-semibold tracking-wide uppercase">
        {label}
      </Text>
      {children}
    </View>
  );
}

/** The query key of a term rule change's impact. */
export function impactKey(scope: ProjectScope, card: ContextCard) {
  return ["context-impact", scope.workspace, scope.project, card.item.id, card.revision] as const;
}

/**
 * Whether the server can say what keeping the card would change: a
 * suggested term rule that replaces one word with another, which the impact
 * route measures.
 */
export function measuresImpact(card: ContextCard): boolean {
  return (
    card.kind === "term_rule" &&
    card.status === "suggested" &&
    !!card.term?.replacement &&
    !!card.term.term
  );
}

/** The impact line: what keeping the card reaches, as the server measured it. */
function Impact({ card, scope }: { card: ContextCard; scope: ProjectScope }) {
  const { client } = useAuth();
  const measured = measuresImpact(card);
  const impact = useQuery<ImpactAnswer>({
    queryKey: impactKey(scope, card),
    enabled: measured,
    staleTime: 5 * 60_000,
    queryFn: ({ signal }) =>
      client.with({ signal }).impactOfTermRule(scope, {
        term: card.term!.term,
        replacement: card.term!.replacement!,
        locale: card.language,
      }),
  });
  const read = useReadState(impact);
  if (card.reach) {
    return (
      <Text testID="change-impact" className="text-foreground text-sm">
        {t("{count, plural, one {Used in 1 block} other {Used in {count, number} blocks}}", {
          count: card.reach.blocks,
        })}
      </Text>
    );
  }
  if (!measured) {
    return (
      <Text testID="change-impact" className="text-muted-foreground text-sm">
        Changes no text by itself
      </Text>
    );
  }
  if (read === "loading") return <Skeleton shape="line" inset={false} />;
  const totals = impact.data?.totals;
  if (!impact.data?.evaluated || !totals) {
    return (
      <Text testID="change-impact" className="text-muted-foreground text-sm">
        Impact not measured
      </Text>
    );
  }
  return (
    <View testID="change-impact" className="flex-row flex-wrap gap-x-4 gap-y-1">
      <Text className="text-foreground text-sm font-semibold tabular-nums">
        {t("{count, plural, one {Reaches 1 block} other {Reaches {count, number} blocks}}", {
          count: totals.blocks,
        })}
      </Text>
      <Text
        testID="change-impact-stale"
        className={`text-sm tabular-nums ${totals.would_stale > 0 ? "text-corrective font-semibold" : "text-muted-foreground"}`}
      >
        {t(
          "{count, plural, one {{count, number} approval goes back for review} other {{count, number} approvals go back for review}}",
          { count: totals.would_stale },
        )}
      </Text>
    </View>
  );
}

/** The shadow of a card in the pager, which ends inside PAGER_ROOM. */
const PAGER_SHADOW = "0px 4px 12px rgba(15, 23, 42, 0.08), 0px 1px 3px rgba(15, 23, 42, 0.06)";

/** The room the pager leaves around a card: it cuts what is drawn past it. */
export const PAGER_ROOM = { side: 16, top: 8, bottom: 16 };

export function ContextChangeCard({
  card,
  scope,
  width,
  busy,
  onKeep,
  onDrop,
}: {
  card: ContextCard;
  scope: ProjectScope;
  width: number;
  /** A decision about the card is on its way. */
  busy?: boolean;
  /** Keep the card, with the reviewer's own wording when they edited it. */
  onKeep: (edit?: WordingEdit) => void;
  onDrop: () => void;
}) {
  const [editing, setEditing] = useState<WordingEdit | null>(null);
  const wording = proposedWording(card);
  const copy = contextCopy(contextCopyKind(card), card.suggests);
  const canKeep = card.actions.includes("keep");
  const canEdit = card.actions.includes("edit");
  const canDrop = card.actions.includes("reject");

  const where = contextWhereLabels(card.where);
  const author = card.author.name || t("Unknown author");
  const byline =
    card.author.agent_authored && card.author.on_behalf_of
      ? t("Written by {member} · Co-authored by {name}", {
          name: author,
          member: card.author.on_behalf_of,
        })
      : card.author.agent_authored
        ? t("Suggested by {name}, an agent", { name: author })
        : t("Written by {name}", { name: author });
  const proposed = proposedByNames(card.approval?.proposed_by, activeLocale());
  const refused = keepRefusedShown(card) ? keepRefusedReason(card) : undefined;
  const before = keptBeforeText(card.lapsed);

  return (
    <View
      testID="change-card"
      style={{ width, boxShadow: PAGER_SHADOW }}
      className="bg-card border-border gap-4 rounded-[24px] border p-5"
    >
      <View className="flex-row flex-wrap items-center gap-2">
        <Chip
          label={card.proposed ? t("Proposed term") : contextKindLabel(card.kind)}
          accent
          testID="change-kind"
        />
        {card.status && card.status !== "established" ? (
          <Chip label={contextStatusLabel(card.status)} testID="change-status" />
        ) : null}
        {card.language ? <Chip label={card.language} /> : null}
      </View>

      <Section label="What changes">
        <ContextBody card={card} scope={{ ws: scope.workspace, project: scope.project }} />
      </Section>

      <Section label="Where it applies">
        <View testID="change-where" className="flex-row flex-wrap gap-2">
          {where.map((w) => (
            <Chip key={w} label={w} />
          ))}
        </View>
      </Section>

      <Section label="Impact">
        <Impact card={card} scope={scope} />
      </Section>

      <View className="gap-0.5">
        <Text className="text-muted-foreground text-[11px]" numberOfLines={1}>
          {byline}
        </Text>
        {proposed ? (
          <Text
            testID="change-proposed"
            className="text-muted-foreground text-[11px]"
            numberOfLines={1}
          >
            {proposed}
          </Text>
        ) : null}
      </View>
      {before ? (
        <View testID="change-kept-before" className="bg-muted rounded-xl px-3 py-2">
          <Text className="text-foreground text-sm">{before}</Text>
        </View>
      ) : null}
      {refused ? (
        <View testID="change-keep-refused" className="bg-warning rounded-xl px-3 py-2">
          <Text className="text-warning-foreground text-sm">{keepRefusedText(refused)}</Text>
        </View>
      ) : null}

      {editing !== null ? (
        <View className="gap-2">
          <Text className="text-muted-foreground text-xs font-semibold">Your wording</Text>
          <WordingFields
            testID="change-edit-field"
            wording={wording}
            withForms={!!card.translation}
            edit={editing}
            onEdit={setEditing}
          />
          <OnlineOnly>
            <View className="flex-row gap-2">
              <Pressable
                testID="change-edit-cancel"
                accessibilityRole="button"
                onPress={() => setEditing(null)}
                className="bg-muted min-h-11 flex-1 items-center justify-center rounded-xl active:opacity-70"
              >
                <Text className="text-foreground text-sm font-semibold">Cancel</Text>
              </Pressable>
              <Pressable
                testID="change-edit-save"
                accessibilityRole="button"
                disabled={busy || editing.text.trim() === ""}
                onPress={() => onKeep(editing)}
                className={`bg-approve min-h-11 flex-1 items-center justify-center rounded-xl active:opacity-70 ${busy || editing.text.trim() === "" ? "opacity-50" : ""}`}
              >
                <Text className="text-approve-foreground text-sm font-semibold">
                  {card.suggests ? copy.keep : t("Keep your wording")}
                </Text>
              </Pressable>
            </View>
          </OnlineOnly>
        </View>
      ) : (
        <OnlineOnly>
          <View className="flex-row gap-2">
            {canDrop ? (
              <Pressable
                testID="change-drop"
                accessibilityRole="button"
                accessibilityHint={copy.retire}
                disabled={busy}
                onPress={onDrop}
                className="border-reject min-h-11 flex-1 items-center justify-center rounded-xl border active:opacity-70"
              >
                <Text className="text-reject text-sm font-semibold">Drop</Text>
              </Pressable>
            ) : null}
            {canEdit ? (
              <Pressable
                testID="change-edit"
                accessibilityRole="button"
                accessibilityHint="Change the wording before you keep it."
                disabled={busy}
                onPress={() => setEditing({ text: wording.proposed })}
                className="bg-muted min-h-11 flex-1 items-center justify-center rounded-xl active:opacity-70"
              >
                <Text className="text-foreground text-sm font-semibold">Edit</Text>
              </Pressable>
            ) : null}
            {canKeep ? (
              <Pressable
                testID="change-keep"
                accessibilityRole="button"
                accessibilityHint={copy.keep}
                disabled={busy}
                onPress={() => onKeep()}
                className="bg-approve min-h-11 flex-1 items-center justify-center rounded-xl active:opacity-70"
              >
                <Text className="text-approve-foreground text-sm font-semibold">
                  {card.suggests ? copy.keep : t("Keep")}
                </Text>
              </Pressable>
            ) : null}
          </View>
        </OnlineOnly>
      )}
    </View>
  );
}
