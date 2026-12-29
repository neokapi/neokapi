// The texts a suggestion is about, beside its card in a wide window: the
// document, opened at the first text that has the words, and a step through the
// other places. The server searches the source and returns the places
// (lib/uses.ts). A voice rule is a pattern, for which it returns excerpts, and a
// note is about no words.
import type { ContextCard, FormOffer, ProjectScope } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useState, type ComponentProps } from "react";
import { Pressable, ScrollView, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { matchesText, usesText } from "../../lib/labels";
import { useRuleExamples, useUses, wordsOf } from "../../lib/uses";
import { readable } from "../../lib/wide";
import { DocumentView } from "../explore/DocumentView";
import { EmptyState } from "../home/parts";
import { QueryState } from "../List";
import { RuleExamples } from "../RuleExamples";

interface CardTextsProps {
  scope: ProjectScope;
  card: ContextCard;
  /** The other forms of its words that the reviewer left in. Without them, all that are offered. */
  left?: readonly FormOffer[];
}

/** Give it the card's id as its key, so a new card opens at its first place. */
export function CardTexts({ scope, card, left }: CardTextsProps) {
  if (card.pattern && card.item.profile) return <RuleTexts scope={scope} card={card} />;
  if (wordsOf(card).length > 0) return <WordTexts scope={scope} card={card} left={left} />;
  return (
    <NoTexts
      title={t("No words to look up")}
      body={t("This suggestion is about your content as a whole.")}
    />
  );
}

function NoTexts({ title, body }: { title: string; body?: string }) {
  return (
    <View testID="card-texts-none" className="bg-background flex-1 justify-center">
      <EmptyState icon="document-text-outline" title={title} body={body} />
    </View>
  );
}

function WordTexts({ scope, card, left }: CardTextsProps) {
  const uses = useUses(scope, card, { left });
  const [step, setStep] = useState(0);
  // The word of a term rule can be one of a translation.
  const sourceOnly = card.term ? t("Translations are not searched.") : undefined;
  if (!uses.data) return <QueryState query={uses} shape="document" size="screen" />;
  const { places, blocks } = uses.data;
  const at = Math.min(step, places.length - 1);
  const place = places[at];
  if (!place) return <NoTexts title={usesText(uses.data, !!card.term)} body={sourceOnly} />;
  const notes = [
    blocks > places.length
      ? t("The first {count, number} open here.", { count: places.length })
      : undefined,
    sourceOnly,
  ].filter(Boolean);
  return (
    <View testID="card-texts" className="bg-background flex-1">
      <View className="border-border min-h-14 flex-row items-center gap-3 border-b px-4 py-1.5">
        <View className="min-w-0 flex-1">
          <Text className="text-foreground text-sm font-semibold tabular-nums">
            {usesText(uses.data)}
          </Text>
          {notes.length > 0 ? (
            <Text className="text-muted-foreground text-xs">{notes.join(" ")}</Text>
          ) : null}
        </View>
        {places.length > 1 ? (
          <View className="flex-row items-center">
            <StepButton
              testID="card-texts-before"
              icon="chevron-back"
              label={t("Previous block")}
              disabled={at === 0}
              onPress={() => setStep(at - 1)}
            />
            <Text testID="card-texts-at" className="text-foreground text-sm tabular-nums">
              {t("{position, number} of {total, number}", {
                position: at + 1,
                total: places.length,
              })}
            </Text>
            <StepButton
              testID="card-texts-next"
              icon="chevron-forward"
              label={t("Next block")}
              disabled={at === places.length - 1}
              onPress={() => setStep(at + 1)}
            />
          </View>
        ) : null}
      </View>
      <DocumentView
        key={`${place.doc}\n${place.block}`}
        scope={scope}
        item={place.doc}
        unit={place.block}
        locales={[]}
      />
    </View>
  );
}

function StepButton({
  testID,
  icon,
  label,
  disabled,
  onPress,
}: {
  testID: string;
  icon: ComponentProps<typeof Ionicons>["name"];
  label: string;
  disabled: boolean;
  onPress: () => void;
}) {
  const primary = String(useCSSVariable("--color-primary"));
  return (
    <Pressable
      testID={testID}
      accessibilityRole="button"
      accessibilityLabel={label}
      accessibilityState={{ disabled }}
      disabled={disabled}
      onPress={onPress}
      className={`h-11 w-11 items-center justify-center ${disabled ? "opacity-30" : "active:opacity-70"}`}
    >
      <Ionicons name={icon} size={20} color={primary} />
    </Pressable>
  );
}

function RuleTexts({ scope, card }: CardTextsProps) {
  const found = useRuleExamples(scope, card);
  if (!found.data) return <QueryState query={found} shape="lines" size="screen" />;
  if (found.data.examples.length === 0) return <NoTexts title={matchesText(found.data)} />;
  return (
    <ScrollView
      testID="card-texts-examples"
      className="bg-background flex-1"
      contentInsetAdjustmentBehavior="automatic"
      contentContainerClassName={`px-5 pt-4 pb-8 ${readable}`}
    >
      <RuleExamples card={card} ws={scope.workspace} project={scope.project} />
    </ScrollView>
  );
}
