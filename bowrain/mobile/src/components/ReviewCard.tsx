// One block's translation as a card in the deck: the group and the
// pre-review score as chips, a self-review as a chip beside the translation's
// language (the details sheet names who), the
// product and surface the text ships on, the source above the translation
// (or either side alone, as the person reads), each with its language and
// with codes as chips, why the card needs a closer look, and what
// the server says about it. The footer names the file and key, and opens the
// details sheet.
import type { DeckCard } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { Pressable, ScrollView, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { ReviewRuns } from "./ReviewRuns";
import { entryOf } from "../lib/labels";
import type { Reading } from "../lib/reading";
import { fileName, placeName } from "../lib/where";

/** The reason codes a card's reason line words; another code shows nothing. */
const REASONS: Record<string, () => string> = {
  stale_source: () => t("The source changed after this translation was approved."),
  original_changed: () => t("The original changed after this translation was made."),
  redraft: () => t("A new draft after an earlier rejection."),
  long_source: () => t("A long source text, so read it in full."),
  no_pre_review: () => t("No pre-review yet, so nothing has checked the meaning."),
};

/**
 * Why the card is not a quick one, worded in the reader's language. Findings
 * and the pre-review score already show as notes and chips, so only the
 * reasons nothing else on the card says are worded.
 */
export function reasonText(card: DeckCard): string | null {
  if (card.group !== "closer" && card.group !== "desk") return null;
  return (card.reasonCode && entryOf(REASONS, card.reasonCode)?.()) || null;
}

/** The card's lift off the page; the border carries the edge in dark mode. */
export const CARD_SHADOW =
  "0px 14px 32px rgba(15, 23, 42, 0.14), 0px 2px 6px rgba(15, 23, 42, 0.08)";

function Tag({
  label,
  testID,
  accent,
  compact,
}: {
  label: string;
  testID?: string;
  accent?: boolean;
  /** Sized to sit on a label line beside a language chip. */
  compact?: boolean;
}) {
  return (
    <View
      testID={testID}
      className={`rounded-full ${compact ? "px-2 py-0.5" : "px-3 py-1"} ${accent ? "bg-chip" : "bg-muted"}`}
    >
      <Text
        className={`${compact ? "text-[11px]" : "text-xs"} font-semibold ${accent ? "text-chip-foreground" : "text-muted-foreground"}`}
      >
        {label}
      </Text>
    </View>
  );
}

export function ReviewCard({
  card,
  sourceLanguage,
  where,
  onDetails,
  onWhy,
  reading = "both",
  besideDocument = false,
}: {
  card: DeckCard;
  sourceLanguage: string;
  /** Which side to show: the source above the translation by default. */
  reading?: Reading;
  /** The product and surface the text ships on, such as ["Neokapi", "Desktop"]. */
  where?: string[];
  /** Opens the details sheet; without it the footer is plain text. */
  onDetails?: () => void;
  /** The document is drawn beside the card, so the sheet holds the details alone. */
  besideDocument?: boolean;
  /** Opens the "Why this?" sheet: what governs the card's text. */
  onWhy?: () => void;
}) {
  const muted = useCSSVariable("--color-muted-foreground") as string | undefined;
  const why = reasonText(card);
  const file = fileName(card.item);
  const place = placeName(card.place);
  // As in git, the member is the author and the agent a co-author.
  const byline = !card.coAuthored
    ? null
    : card.writtenBy && card.coAuthor
      ? t("Written by {member} · Co-authored by {name}", {
          member: card.writtenBy,
          name: card.coAuthor,
        })
      : card.writtenBy
        ? t("Written by {member} · Co-authored by an agent", {
            member: card.writtenBy,
          })
        : card.coAuthor
          ? t("Co-authored by {name}", { name: card.coAuthor })
          : t("Co-authored by an agent");
  const footer = (
    <>
      <View className="min-w-0 flex-1 flex-row items-baseline gap-2">
        <Text className="text-muted-foreground shrink-0 text-xs" numberOfLines={1}>
          {file}
        </Text>
        {place ? (
          <Text
            testID="review-card-place"
            className={`text-muted-foreground shrink text-xs ${place.key ? "font-mono" : ""}`}
            numberOfLines={1}
            translate="no"
          >
            {place.text}
          </Text>
        ) : null}
      </View>
      {onDetails ? (
        <View className="flex-row items-center gap-1">
          <Text className="text-primary text-sm font-semibold">
            {besideDocument ? t("Details") : t("In context")}
          </Text>
          <Ionicons name="chevron-forward" size={14} color={muted} />
        </View>
      ) : null}
    </>
  );
  const group = card.group === "fast" || card.group === "closer" ? card.group : null;
  return (
    <View
      testID="review-card"
      className="bg-card border-border flex-1 rounded-[28px] border"
      style={{ boxShadow: CARD_SHADOW }}
    >
      {/* The group, the score, where the text ships and "Why this?" share one
          row, so the text below keeps the room a short screen has. The body
          scrolls under the hairline, never into the row. */}
      <View
        testID="card-header"
        className="border-border flex-row items-center gap-2 border-b px-5 pt-4 pb-2.5"
      >
        <View className="min-w-0 flex-1 flex-row flex-wrap items-center gap-2">
          {group ? (
            <Tag label={group === "fast" ? t("Quick") : t("Look closer")} testID="card-group" />
          ) : null}
          {card.preReview ? (
            <Tag
              label={t("Pre-review score {score}", {
                score: card.preReview.score,
              })}
            />
          ) : null}
          {where && where.length > 0 ? (
            <Text
              testID="card-where"
              className="text-muted-foreground shrink text-sm font-medium"
              numberOfLines={1}
            >
              {where.join(" · ")}
            </Text>
          ) : null}
        </View>
        {onWhy ? (
          <Pressable
            testID="card-why-this"
            accessibilityRole="button"
            onPress={onWhy}
            // The slop keeps a 44-point target without making the row taller.
            hitSlop={12}
            className="flex-row items-center active:opacity-60"
          >
            <Text className="text-primary text-sm font-semibold">Why this?</Text>
          </Pressable>
        ) : null}
      </View>

      <ScrollView contentContainerClassName="gap-5 px-5 py-4">
        {reading !== "translation" ? (
          <ReviewRuns
            runs={card.source}
            side="source"
            locale={sourceLanguage || undefined}
            size={reading === "source" ? "xl" : "lg"}
            testID="card-source"
          />
        ) : null}

        {reading === "both" ? <View className="bg-border h-px" /> : null}

        {reading !== "source" ? (
          <ReviewRuns
            runs={card.target}
            side="translation"
            locale={card.locale}
            size="xl"
            testID="card-target"
            badge={
              card.selfReview ? (
                <Tag label={t("Self-reviewed")} testID="card-self-review" compact />
              ) : null
            }
          />
        ) : null}

        <View className="gap-2">
          {why ? (
            <Text testID="card-why" className="text-muted-foreground text-sm">
              {why}
            </Text>
          ) : null}
          {byline ? (
            <Text testID="card-author" className="text-muted-foreground text-sm">
              {byline}
            </Text>
          ) : null}
          {card.copies && card.copies.length > 0 ? (
            <Text testID="card-copies" className="text-foreground text-sm">
              {t(
                "{count, plural, one {The same translation is waiting in 1 other place. Your decision applies there too.} other {The same translation is waiting in {count, number} other places. Your decision applies to all of them.}}",
                { count: card.copies.length },
              )}
            </Text>
          ) : null}
          {card.failingFindingsCount > 0 ? (
            <Text className="text-corrective text-sm">
              {t("{count, plural, one {1 failing check} other {{count, number} failing checks}}", {
                count: card.failingFindingsCount,
              })}
            </Text>
          ) : null}
          {card.notes.map((n, i) => (
            <View key={i} className="bg-muted rounded-xl px-3 py-2">
              <Text className="text-foreground text-sm">{n.text}</Text>
            </View>
          ))}
          {card.ownWork ? (
            <View className="bg-warning rounded-xl px-3 py-2">
              <Text className="text-warning-foreground text-sm">
                You wrote this translation, so another reviewer approves it. You can still fix or
                reject it.
              </Text>
            </View>
          ) : null}
        </View>
      </ScrollView>

      {onDetails ? (
        <Pressable
          testID="card-details"
          accessibilityRole="button"
          accessibilityLabel={
            besideDocument
              ? t("Details of this block, in {file}", { file })
              : t("This block in context, in {file}", { file })
          }
          onPress={onDetails}
          className="border-border flex-row items-center gap-3 border-t px-5 py-3 active:opacity-60"
        >
          {footer}
        </Pressable>
      ) : (
        <View className="border-border flex-row items-center gap-3 border-t px-5 py-3">
          {footer}
        </View>
      )}
    </View>
  );
}
