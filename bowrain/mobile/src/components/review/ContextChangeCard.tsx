// One proposed context change as a card on the Review tab's first path. It
// answers three questions in order: what changes (the rule, term, voice rule
// or note itself), where it applies (its point: the level and the
// coordinates), and its impact (the blocks it reaches and the approvals it
// would send back for review). Drop, Edit and Keep sit at its foot. The
// server deals the card, offers its actions and measures the impact; the
// card lays them out.
import type { ContextCard, ImpactAnswer, ProjectScope } from "@neokapi/bowrain-client";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { ActivityIndicator, Pressable, Text, TextInput, View } from "react-native";
import { useTranslation } from "react-i18next";

import { useAuth } from "../../lib/auth";
import { contextCopyPrefix, keepRefusedKey, keepRefusedShown } from "../../lib/contextDeck";
import { ContextBody } from "../ContextCard";
import { CARD_SHADOW } from "../ReviewCard";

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
 * suggested term rule with a replacement, which the impact route measures.
 */
export function measuresImpact(card: ContextCard): boolean {
  return card.kind === "term_rule" && card.status === "suggested" && !!card.term?.replacement;
}

/** The impact line: what keeping the card reaches, as the server measured it. */
function Impact({ card, scope }: { card: ContextCard; scope: ProjectScope }) {
  const { t } = useTranslation();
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
  if (card.reach) {
    return (
      <Text testID="change-impact" className="text-foreground text-sm">
        {t("context.candidate.reach", { count: card.reach.blocks })}
      </Text>
    );
  }
  if (!measured) {
    return (
      <Text testID="change-impact" className="text-muted-foreground text-sm">
        {t("changes.impact.none")}
      </Text>
    );
  }
  if (impact.isPending) {
    return (
      <View className="flex-row items-center gap-2">
        <ActivityIndicator size="small" />
        <Text className="text-muted-foreground text-sm">{t("changes.impact.measuring")}</Text>
      </View>
    );
  }
  const totals = impact.data?.totals;
  if (!impact.data?.evaluated || !totals) {
    return (
      <Text testID="change-impact" className="text-muted-foreground text-sm">
        {t("changes.impact.unknown")}
      </Text>
    );
  }
  return (
    <View testID="change-impact" className="flex-row flex-wrap gap-x-4 gap-y-1">
      <Text className="text-foreground text-sm font-semibold tabular-nums">
        {t("changes.impact.blocks", { count: totals.blocks })}
      </Text>
      <Text
        testID="change-impact-stale"
        className={`text-sm tabular-nums ${totals.would_stale > 0 ? "text-corrective font-semibold" : "text-muted-foreground"}`}
      >
        {t("changes.impact.stale", { count: totals.would_stale })}
      </Text>
    </View>
  );
}

/** The wording an edit starts from: the rule's replacement or the proposed term. */
export function editableWording(card: ContextCard): string {
  return card.translation?.proposed ?? card.term?.replacement ?? "";
}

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
  onKeep: (text?: string) => void;
  onDrop: () => void;
}) {
  const { t, i18n } = useTranslation();
  const [editing, setEditing] = useState<string | null>(null);
  const prefix = contextCopyPrefix(card);
  const canKeep = card.actions.includes("keep");
  const canEdit = card.actions.includes("edit");
  const canDrop = card.actions.includes("reject");

  const date = (iso?: string) => (iso ? new Date(iso).toLocaleDateString(i18n.language) : "");
  const where = [
    t(`context.where.${card.where.level}`),
    ...Object.entries(card.where.coordinates ?? {}).map(([axis, value]) => `${axis}: ${value}`),
  ];
  if (card.where.valid_from)
    where.push(t("context.validFrom", { date: date(card.where.valid_from) }));
  if (card.where.valid_to) where.push(t("context.validTo", { date: date(card.where.valid_to) }));
  const author = card.author.name || t("context.unknownAuthor");
  const byline =
    card.author.agent_authored && card.author.on_behalf_of
      ? t("changes.byAgentFor", { name: author, member: card.author.on_behalf_of })
      : card.author.agent_authored
        ? t("changes.byAgent", { name: author })
        : t("changes.byPerson", { name: author });
  const refused = keepRefusedShown(card) ? keepRefusedKey(card) : undefined;

  return (
    <View
      testID="change-card"
      style={{ width, boxShadow: CARD_SHADOW }}
      className="bg-card border-border gap-4 rounded-[24px] border p-5"
    >
      <View className="flex-row flex-wrap items-center gap-2">
        <Chip
          label={card.proposed ? t("context.candidate.label") : t(`context.kind.${card.kind}`)}
          accent
          testID="change-kind"
        />
        {card.status && card.status !== "established" ? (
          <Chip label={t(`context.status.${card.status}`)} testID="change-status" />
        ) : null}
        {card.language ? <Chip label={card.language} /> : null}
      </View>

      <Section label={t("changes.what")}>
        <ContextBody card={card} scope={{ ws: scope.workspace, project: scope.project }} />
      </Section>

      <Section label={t("changes.where")}>
        <View testID="change-where" className="flex-row flex-wrap gap-2">
          {where.map((w) => (
            <Chip key={w} label={w} />
          ))}
        </View>
      </Section>

      <Section label={t("changes.impact.label")}>
        <Impact card={card} scope={scope} />
      </Section>

      <Text className="text-muted-foreground text-[11px]" numberOfLines={1}>
        {byline}
      </Text>
      {refused ? (
        <View testID="change-keep-refused" className="bg-warning rounded-xl px-3 py-2">
          <Text className="text-warning-foreground text-sm">{t(refused)}</Text>
        </View>
      ) : null}

      {editing !== null ? (
        <View className="gap-2">
          <Text className="text-muted-foreground text-xs font-semibold">
            {t("context.translation.editLabel")}
          </Text>
          <TextInput
            testID="change-edit-field"
            value={editing}
            onChangeText={setEditing}
            autoFocus
            autoCapitalize="none"
            accessibilityLabel={t("context.translation.editLabel")}
            className="border-border text-foreground min-h-12 rounded-xl border px-3 py-2.5 text-lg"
          />
          <View className="flex-row gap-2">
            <Pressable
              testID="change-edit-cancel"
              accessibilityRole="button"
              onPress={() => setEditing(null)}
              className="bg-muted min-h-11 flex-1 items-center justify-center rounded-xl active:opacity-70"
            >
              <Text className="text-foreground text-sm font-semibold">{t("common.cancel")}</Text>
            </Pressable>
            <Pressable
              testID="change-edit-save"
              accessibilityRole="button"
              disabled={busy || editing.trim() === ""}
              onPress={() => onKeep(editing.trim())}
              className={`bg-approve min-h-11 flex-1 items-center justify-center rounded-xl active:opacity-70 ${busy || editing.trim() === "" ? "opacity-50" : ""}`}
            >
              <Text className="text-approve-foreground text-sm font-semibold">
                {t("changes.saveEdit")}
              </Text>
            </Pressable>
          </View>
        </View>
      ) : (
        <View className="flex-row gap-2">
          {canDrop ? (
            <Pressable
              testID="change-drop"
              accessibilityRole="button"
              accessibilityHint={t(`${prefix}.retire`)}
              disabled={busy}
              onPress={onDrop}
              className="border-reject min-h-11 flex-1 items-center justify-center rounded-xl border active:opacity-70"
            >
              <Text className="text-reject text-sm font-semibold">{t("changes.drop")}</Text>
            </Pressable>
          ) : null}
          {canEdit ? (
            <Pressable
              testID="change-edit"
              accessibilityRole="button"
              accessibilityHint={t("context.translation.editHint")}
              disabled={busy}
              onPress={() => setEditing(editableWording(card))}
              className="bg-muted min-h-11 flex-1 items-center justify-center rounded-xl active:opacity-70"
            >
              <Text className="text-foreground text-sm font-semibold">
                {t("context.translation.edit")}
              </Text>
            </Pressable>
          ) : null}
          {canKeep ? (
            <Pressable
              testID="change-keep"
              accessibilityRole="button"
              accessibilityHint={t(`${prefix}.keep`)}
              disabled={busy}
              onPress={() => onKeep()}
              className="bg-approve min-h-11 flex-1 items-center justify-center rounded-xl active:opacity-70"
            >
              <Text className="text-approve-foreground text-sm font-semibold">
                {t("changes.keep")}
              </Text>
            </Pressable>
          ) : null}
        </View>
      )}
    </View>
  );
}
